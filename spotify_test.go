package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSpotifyAuthorizationPlaybackAndRecovery(t *testing.T) {
	const clientID = "dashboard-client"
	var expectedChallenge, accessToken string
	tokenRequests := 0
	artworkRequests := 0
	playbackStatus := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			tokenRequests++
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("client_id") != clientID {
				t.Errorf("wrong client ID: %q", r.Form.Get("client_id"))
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code") != "temporary-code" || r.Form.Get("redirect_uri") != "http://127.0.0.1:18080/api/spotify/callback" {
					t.Errorf("wrong authorization exchange: %v", r.Form)
				}
				challenge := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
				if base64.RawURLEncoding.EncodeToString(challenge[:]) != expectedChallenge {
					t.Error("token exchange did not use the PKCE verifier")
				}
				accessToken = "first-access"
				fmt.Fprint(w, `{"access_token":"first-access","refresh_token":"private-refresh","expires_in":3600}`)
			case "refresh_token":
				if r.Form.Get("refresh_token") != "private-refresh" {
					t.Errorf("wrong refresh token: %q", r.Form.Get("refresh_token"))
				}
				if playbackStatus == http.StatusBadRequest {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				accessToken = "renewed-access"
				fmt.Fprint(w, `{"access_token":"renewed-access","expires_in":3600}`)
			default:
				t.Errorf("unexpected grant: %q", r.Form.Get("grant_type"))
			}
		case "/artwork.png":
			artworkRequests++
			artwork := image.NewRGBA(image.Rect(0, 0, 300, 300))
			draw.Draw(artwork, artwork.Bounds(), image.NewUniform(color.RGBA{R: 120, G: 75, B: 55, A: 255}), image.Point{}, draw.Src)
			if err := png.Encode(w, artwork); err != nil {
				t.Error(err)
			}
		case "/currently-playing":
			if r.Header.Get("Authorization") != "Bearer "+accessToken {
				t.Errorf("wrong access token: %q", r.Header.Get("Authorization"))
			}
			if playbackStatus == http.StatusNoContent {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			fmt.Fprintf(w, `{"is_playing":true,"progress_ms":12000,"item":{"name":"Kager og kaffe","duration_ms":142000,"artists":[{"name":"Demoartist"}],"album":{"images":[{"url":%q,"width":640,"height":640},{"url":%q,"width":300,"height":300}]}}}`, "http://"+r.Host+"/unused.png", "http://"+r.Host+"/artwork.png")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	path := filepath.Join(t.TempDir(), "layout.json")
	s := newSpotifyService(path, clientID)
	s.accountsURL, s.apiURL = server.URL, server.URL+"/currently-playing"
	link, err := s.start("http://127.0.0.1:18080/api/spotify/callback")
	if err != nil {
		t.Fatal(err)
	}
	authorization, _ := url.Parse(link)
	query := authorization.Query()
	expectedChallenge = query.Get("code_challenge")
	if query.Get("client_id") != clientID || query.Get("scope") != "user-read-currently-playing" || query.Get("code_challenge_method") != "S256" || expectedChallenge == "" || query.Get("code_verifier") != "" {
		t.Fatalf("unsafe authorization request: %s", link)
	}
	if err := s.finish(context.Background(), "wrong-state", "temporary-code"); err == nil || tokenRequests != 0 {
		t.Fatal("invalid OAuth state reached the token endpoint")
	}
	if err := s.finish(context.Background(), query.Get("state"), "temporary-code"); err != nil {
		t.Fatal(err)
	}
	s.refresh(context.Background())
	track, status := s.snapshot()
	if status != "live" || track == nil || track.Title != "Kager og kaffe" || track.Artist != "Demoartist" {
		t.Fatalf("live playback: %#v %s", track, status)
	}
	if track.DurationMs != 142000 || track.ProgressMs < 12000 || track.ProgressMs > 13000 || track.Artwork == nil || track.ArtworkURL != server.URL+"/artwork.png" {
		t.Fatalf("playback artwork or progress was not retained: %#v", track)
	}
	s.mu.Lock()
	s.track.progressAt = time.Now().Add(-2 * time.Second)
	s.mu.Unlock()
	if later, _ := s.snapshot(); later.ProgressMs < 14000 {
		t.Fatalf("playback progress did not advance between polls: %d", later.ProgressMs)
	}
	info, err := os.Stat(path + ".spotify.json")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private token file: %v %v", info, err)
	}
	if data, _ := json.Marshal(sample(t)); strings.Contains(string(data), "private-refresh") {
		t.Fatal("Spotify credential leaked into exported layout")
	}

	s.mu.Lock()
	s.token.Expires = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	s.refresh(context.Background())
	s.mu.Lock()
	refreshPreserved := s.token.Refresh == "private-refresh"
	s.mu.Unlock()
	if !refreshPreserved || accessToken != "renewed-access" {
		t.Fatal("token refresh lost the long-lived credential")
	}
	if artworkRequests != 1 {
		t.Fatalf("unchanged album artwork was downloaded %d times", artworkRequests)
	}
	restored := newSpotifyService(path, clientID)
	restored.accountsURL, restored.apiURL = server.URL, server.URL+"/currently-playing"
	restored.refresh(context.Background())
	if _, status := restored.snapshot(); status != "live" {
		t.Fatalf("saved connection did not survive restart: %s", status)
	}

	playbackStatus = http.StatusNoContent
	s.refresh(context.Background())
	if track, status := s.snapshot(); status != "idle" || track != nil {
		t.Fatalf("idle playback retained a track: %#v %s", track, status)
	}
	playbackStatus = http.StatusBadRequest
	s.mu.Lock()
	s.token.Expires = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	s.refresh(context.Background())
	if _, status := s.snapshot(); status != "reauthorize" {
		t.Fatalf("revoked authorization was not visible: %s", status)
	}
	if err := s.disconnect(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".spotify.json"); !os.IsNotExist(err) {
		t.Fatal("disconnect left Spotify credentials on disk")
	}
	if track, status := s.snapshot(); status != "disconnected" || track != nil {
		t.Fatalf("disconnect left account state: %#v %s", track, status)
	}
}

func TestSpotifyRateLimitBackoff(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"is_playing":false}`)
	}))
	defer server.Close()

	s := newSpotifyService(filepath.Join(t.TempDir(), "layout.json"), "dashboard-client")
	s.apiURL = server.URL
	s.token = spotifyToken{Access: "access", Refresh: "refresh", Expires: time.Now().Add(time.Hour)}
	s.refresh(context.Background())
	if requests != 1 {
		t.Fatalf("initial rate-limit request count: %d", requests)
	}
	if _, status := s.snapshot(); status != "offline" {
		t.Fatalf("rate-limited playback status: %s", status)
	}
	if remaining := time.Until(s.retryAfter); remaining < 45*time.Second {
		t.Fatalf("Retry-After header was not respected: %s", remaining)
	}
	s.refresh(context.Background())
	if requests != 1 {
		t.Fatal("Spotify was polled again during the Retry-After window")
	}

	s.networkMu.Lock()
	s.retryAfter = time.Now().Add(-time.Second)
	s.networkMu.Unlock()
	s.refresh(context.Background())
	if requests != 2 {
		t.Fatalf("playback did not resume after Retry-After: %d requests", requests)
	}
	if _, status := s.snapshot(); status != "idle" {
		t.Fatalf("playback status after retry: %s", status)
	}
}

func TestSpotifyArtworkRetryBackoff(t *testing.T) {
	artworkRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/artwork.png" {
			artworkRequests++
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"is_playing":true,"item":{"name":"Track","album":{"images":[{"url":%q,"width":300,"height":300}]}}}`, "http://"+r.Host+"/artwork.png")
	}))
	defer server.Close()

	s := newSpotifyService(filepath.Join(t.TempDir(), "layout.json"), "dashboard-client")
	s.apiURL = server.URL
	s.token = spotifyToken{Access: "access", Refresh: "refresh", Expires: time.Now().Add(time.Hour)}
	s.refresh(context.Background())
	s.refresh(context.Background())
	if artworkRequests != 1 {
		t.Fatalf("failed artwork was retried without backoff: %d requests", artworkRequests)
	}
	s.networkMu.Lock()
	s.artworkRetryAfter = time.Now().Add(-time.Second)
	s.networkMu.Unlock()
	s.refresh(context.Background())
	if artworkRequests != 2 {
		t.Fatalf("artwork did not retry after backoff: %d requests", artworkRequests)
	}
}

func TestSpotifyClientIDChangeClearsAuthorization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newSpotifyService(path, "")
	if err := s.setClientID("0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.token = spotifyToken{Refresh: "old-app-token"}
	s.track = &spotifyTrack{Title: "Old track"}
	s.status = "live"
	s.mu.Unlock()
	if err := atomicFile(s.path, []byte(`{"refresh":"old-app-token"}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.setClientID("fedcba9876543210fedcba9876543210"); err != nil {
		t.Fatal(err)
	}
	if s.currentClientID() != "fedcba9876543210fedcba9876543210" {
		t.Fatal("new client ID was not saved")
	}
	if track, status := s.snapshot(); status != "disconnected" || track != nil {
		t.Fatalf("client ID change retained old account state: %#v %s", track, status)
	}
	if _, err := os.Stat(s.path); !os.IsNotExist(err) {
		t.Fatal("client ID change retained old tokens")
	}
}

func TestSpotifyEditorAuthorizationIsPairedAndLoopbackOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layout.json")
	if err := initializeConfig(path); err != nil {
		t.Fatal(err)
	}
	location, _ := time.LoadLocation("Europe/Copenhagen")
	spotify := newSpotifyService(path, "")
	e, err := newEditor(path, location, newWeatherService(path), spotify, newCalendarService(path), newSystemService(), newUpdater(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	call := func(method, target string, body string, cookie *http.Cookie, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = remote
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://"+req.Host)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	if got := call("GET", "http://127.0.0.1:18080/api/spotify", "", nil, "127.0.0.1:1234").Code; got != 401 {
		t.Fatalf("unpaired Spotify status: %d", got)
	}
	paired := call("POST", "http://127.0.0.1:18080/api/pair", fmt.Sprintf(`{"code":%q}`, e.code), nil, "127.0.0.1:1234")
	if paired.Code != 200 {
		t.Fatalf("pair: %d", paired.Code)
	}
	cookie := paired.Result().Cookies()[0]
	if got := call("PUT", "http://dashboard.local/api/spotify", `{"clientId":"not-a-client-id"}`, cookie, "192.0.2.10:1234").Code; got != 400 {
		t.Fatalf("invalid Spotify client ID accepted: %d", got)
	}
	if got := call("PUT", "http://dashboard.local/api/spotify", `{"clientId":"0123456789abcdef0123456789abcdef"}`, cookie, "192.0.2.10:1234").Code; got != 200 {
		t.Fatalf("valid Spotify client ID rejected: %d", got)
	}
	if restored := newSpotifyService(path, ""); restored.currentClientID() != "0123456789abcdef0123456789abcdef" {
		t.Fatal("Spotify client ID did not survive restart")
	}
	if got := call("POST", "http://dashboard.local/api/spotify", `{}`, cookie, "192.0.2.10:1234").Code; got != 403 {
		t.Fatalf("LAN OAuth start accepted: %d", got)
	}
	started := call("POST", "http://127.0.0.1:18080/api/spotify", `{}`, cookie, "127.0.0.1:1234")
	if started.Code != 200 {
		t.Fatalf("local OAuth start: %d %s", started.Code, started.Body.String())
	}
	var response struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(started.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	link, _ := url.Parse(response.URL)
	if got := link.Query().Get("redirect_uri"); got != "http://127.0.0.1:18080/api/spotify/callback" {
		t.Fatalf("wrong loopback redirect: %q", got)
	}
	callback := "/api/spotify/callback?state=" + url.QueryEscape(link.Query().Get("state")) + "&code=denied"
	if got := call("GET", "http://dashboard.local"+callback, "", cookie, "192.0.2.10:1234").Code; got != 404 {
		t.Fatalf("remote OAuth callback accepted: %d", got)
	}
	if got := call("GET", "http://127.0.0.1:18080/api/spotify/callback?state=wrong&code=denied", "", nil, "127.0.0.1:1234").Code; got != 400 {
		t.Fatalf("invalid OAuth callback state accepted: %d", got)
	}
}
