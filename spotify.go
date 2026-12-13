package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	spotifyPollInterval       = 5 * time.Second
	spotifyErrorRetryInterval = 30 * time.Second
)

type spotifyToken struct {
	Access  string    `json:"access"`
	Refresh string    `json:"refresh"`
	Expires time.Time `json:"expires"`
}

type spotifyTrack struct {
	Title      string      `json:"title"`
	Artist     string      `json:"artist"`
	ProgressMs int64       `json:"progressMs"`
	DurationMs int64       `json:"durationMs"`
	ArtworkURL string      `json:"artworkUrl,omitempty"`
	Artwork    image.Image `json:"-"`
	progressAt time.Time
}

type spotifyAPIError int

func (e spotifyAPIError) Error() string {
	return fmt.Sprintf("Spotify token request returned %d", int(e))
}

type spotifyService struct {
	client                    *http.Client
	clientID, path            string
	clientPath                string
	clientIDLocked            bool
	accountsURL, apiURL       string
	networkMu                 sync.Mutex
	mu                        sync.Mutex
	token                     spotifyToken
	track                     *spotifyTrack
	artworkURL                string
	artwork                   image.Image
	artworkRetryAfter         time.Time
	status                    string
	retryAfter                time.Time
	state, verifier, redirect string
	stateExpires              time.Time
}

func newSpotifyService(path, clientID string) *spotifyService {
	configuredID := strings.TrimSpace(clientID)
	s := &spotifyService{client: &http.Client{Timeout: 8 * time.Second}, clientID: configuredID, clientPath: path + ".spotify-client", clientIDLocked: configuredID != "", path: path + ".spotify.json", accountsURL: "https://accounts.spotify.com", apiURL: "https://api.spotify.com/v1/me/player/currently-playing", status: "disconnected"}
	if s.clientID == "" {
		if data, err := os.ReadFile(s.clientPath); err == nil && len(data) <= 128 {
			s.clientID = strings.TrimSpace(string(data))
		}
	}
	if s.clientID == "" {
		return s
	}
	if data, err := os.ReadFile(s.path); err == nil {
		var token spotifyToken
		if json.Unmarshal(data, &token) == nil && token.Refresh != "" {
			s.token = token
			s.status = "loading"
		}
	}
	return s
}

func (s *spotifyService) currentClientID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clientID
}

func (s *spotifyService) setClientID(clientID string) error {
	clientID = strings.TrimSpace(clientID)
	if s.clientIDLocked {
		return errors.New("Spotify client ID is set by the service environment")
	}
	if len(clientID) != 32 {
		return errors.New("Spotify client ID must contain 32 letters or numbers")
	}
	for _, char := range clientID {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return errors.New("Spotify client ID must be hexadecimal")
		}
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	oldID := s.clientID
	s.mu.Unlock()
	if oldID == clientID {
		return nil
	}
	if err := atomicFile(s.clientPath, []byte(clientID+"\n")); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		_ = atomicFile(s.clientPath, []byte(oldID+"\n"))
		return err
	}
	s.mu.Lock()
	s.clientID, s.token, s.track, s.status = clientID, spotifyToken{}, nil, "disconnected"
	s.artworkURL, s.artwork = "", nil
	s.artworkRetryAfter = time.Time{}
	s.retryAfter = time.Time{}
	s.state, s.verifier, s.redirect = "", "", ""
	s.mu.Unlock()
	return nil
}

func (s *spotifyService) snapshot() (*spotifyTrack, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.track == nil {
		return nil, s.status
	}
	copy := *s.track
	if !copy.progressAt.IsZero() {
		if elapsed := time.Since(copy.progressAt).Milliseconds(); elapsed > 0 {
			copy.ProgressMs += elapsed
		}
	}
	if copy.ProgressMs < 0 {
		copy.ProgressMs = 0
	}
	if copy.DurationMs > 0 && copy.ProgressMs > copy.DurationMs {
		copy.ProgressMs = copy.DurationMs
	}
	return &copy, s.status
}

func (s *spotifyService) start(redirect string) (string, error) {
	state, err := randomCode()
	if err != nil {
		return "", err
	}
	verifier, err := randomCode()
	if err != nil {
		return "", err
	}
	challenge := sha256.Sum256([]byte(verifier))
	s.mu.Lock()
	s.state, s.verifier, s.redirect, s.stateExpires = state, verifier, redirect, time.Now().Add(5*time.Minute)
	s.mu.Unlock()
	u, _ := url.Parse(s.accountsURL + "/authorize")
	q := u.Query()
	q.Set("client_id", s.currentClientID())
	q.Set("response_type", "code")
	q.Set("redirect_uri", redirect)
	q.Set("scope", "user-read-currently-playing")
	q.Set("state", state)
	q.Set("code_challenge_method", "S256")
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *spotifyService) finish(ctx context.Context, state, code string) error {
	s.mu.Lock()
	if state == "" || state != s.state || time.Now().After(s.stateExpires) {
		s.mu.Unlock()
		return errors.New("expired or invalid Spotify authorization")
	}
	verifier, redirect := s.verifier, s.redirect
	s.state, s.verifier, s.redirect = "", "", ""
	s.mu.Unlock()
	if code == "" {
		return errors.New("Spotify access was not granted")
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	return s.exchange(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {verifier}}, "")
}

// exchange serializes token writes with refreshes and disconnects. The caller
// must hold networkMu so a completed request cannot resurrect a disconnected account.
func (s *spotifyService) exchange(ctx context.Context, form url.Values, oldRefresh string) error {
	form.Set("client_id", s.currentClientID())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.accountsURL+"/api/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return spotifyAPIError(resp.StatusCode)
	}
	var result struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Expires int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result); err != nil {
		return err
	}
	if result.Access == "" || result.Expires < 1 {
		return errors.New("invalid Spotify token")
	}
	if result.Refresh == "" {
		result.Refresh = oldRefresh
	}
	if result.Refresh == "" {
		return errors.New("missing Spotify refresh token")
	}
	token := spotifyToken{result.Access, result.Refresh, time.Now().Add(time.Duration(result.Expires) * time.Second)}
	data, _ := json.Marshal(token)
	if err := atomicFile(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.retryAfter = time.Time{}
	s.mu.Lock()
	s.token, s.status, s.track = token, "loading", nil
	s.mu.Unlock()
	return nil
}

func (s *spotifyService) disconnect() error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.token, s.track, s.status = spotifyToken{}, nil, "disconnected"
	s.artworkURL, s.artwork = "", nil
	s.artworkRetryAfter = time.Time{}
	s.retryAfter = time.Time{}
	s.state, s.verifier, s.redirect = "", "", ""
	return nil
}

func (s *spotifyService) fetchArtwork(ctx context.Context, artworkURL string) image.Image {
	if artworkURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artworkURL, nil)
	if err != nil {
		return nil
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	const maxArtworkBytes = 5 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArtworkBytes+1))
	if err != nil || len(data) > maxArtworkBytes {
		return nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 4*1024*1024 {
		return nil
	}
	artwork, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return artwork
}

func (s *spotifyService) run(ctx context.Context, configPath string) {
	ticker := time.NewTicker(spotifyPollInterval)
	defer ticker.Stop()
	for {
		if layout, err := loadLayout(configPath); err == nil {
			for _, w := range layout.Widgets {
				if w.Type == "music" {
					s.refresh(ctx)
					break
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *spotifyService) refresh(ctx context.Context) {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if time.Now().Before(s.retryAfter) {
		return
	}
	s.mu.Lock()
	token := s.token
	s.mu.Unlock()
	if token.Refresh == "" || s.currentClientID() == "" {
		return
	}
	if time.Now().After(token.Expires.Add(-time.Minute)) {
		if err := s.exchange(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token.Refresh}}, token.Refresh); err != nil {
			var apiErr spotifyAPIError
			s.mu.Lock()
			if errors.As(err, &apiErr) && (apiErr == 400 || apiErr == 401 || apiErr == 403) {
				s.status = "reauthorize"
			} else {
				s.status = "offline"
			}
			s.mu.Unlock()
			s.retryAfter = time.Now().Add(spotifyErrorRetryInterval)
			return
		}
		s.mu.Lock()
		token = s.token
		s.mu.Unlock()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token.Access)
	resp, err := s.client.Do(req)
	if err != nil {
		s.mu.Lock()
		s.status = "offline"
		s.mu.Unlock()
		s.retryAfter = time.Now().Add(spotifyErrorRetryInterval)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		s.retryAfter = time.Time{}
		s.mu.Lock()
		s.track, s.status = nil, "idle"
		s.mu.Unlock()
		return
	}
	if resp.StatusCode != 200 {
		retryDelay := spotifyErrorRetryInterval
		if resp.StatusCode == http.StatusTooManyRequests {
			if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
				retryDelay = time.Duration(seconds) * time.Second
			}
		}
		s.retryAfter = time.Now().Add(retryDelay)
		s.mu.Lock()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			s.status = "reauthorize"
		} else {
			s.status = "offline"
		}
		s.mu.Unlock()
		return
	}
	var result struct {
		Playing    bool  `json:"is_playing"`
		ProgressMs int64 `json:"progress_ms"`
		Item       struct {
			Name       string `json:"name"`
			DurationMs int64  `json:"duration_ms"`
			Artists    []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				Images []struct {
					URL    string `json:"url"`
					Width  int    `json:"width"`
					Height int    `json:"height"`
				} `json:"images"`
			} `json:"album"`
			Show struct {
				Name string `json:"name"`
			} `json:"show"`
		} `json:"item"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&result); err != nil {
		s.mu.Lock()
		s.status = "offline"
		s.mu.Unlock()
		s.retryAfter = time.Now().Add(spotifyErrorRetryInterval)
		return
	}
	if !result.Playing || result.Item.Name == "" {
		s.retryAfter = time.Time{}
		s.mu.Lock()
		s.track, s.status = nil, "idle"
		s.mu.Unlock()
		return
	}
	artist := result.Item.Show.Name
	if len(result.Item.Artists) > 0 {
		artist = result.Item.Artists[0].Name
	}
	artworkURL, artworkDistance := "", 0
	for _, candidate := range result.Item.Album.Images {
		if candidate.URL == "" {
			continue
		}
		size := candidate.Width
		if size == 0 {
			size = candidate.Height
		}
		distance := size - 300
		if distance < 0 {
			distance = -distance
		}
		if artworkURL == "" || distance < artworkDistance {
			artworkURL, artworkDistance = candidate.URL, distance
		}
	}
	progressAt := time.Now()
	if artworkURL != s.artworkURL || (artworkURL != "" && s.artwork == nil && !time.Now().Before(s.artworkRetryAfter)) {
		s.artwork = s.fetchArtwork(ctx, artworkURL)
		s.artworkURL = artworkURL
		s.artworkRetryAfter = time.Time{}
		if s.artwork == nil && artworkURL != "" {
			s.artworkRetryAfter = time.Now().Add(spotifyErrorRetryInterval)
		}
	}
	s.retryAfter = time.Time{}
	s.mu.Lock()
	s.track, s.status = &spotifyTrack{
		Title: result.Item.Name, Artist: artist,
		ProgressMs: max(result.ProgressMs, 0), DurationMs: max(result.Item.DurationMs, 0),
		ArtworkURL: artworkURL, Artwork: s.artwork, progressAt: progressAt,
	}, "live"
	s.mu.Unlock()
}
