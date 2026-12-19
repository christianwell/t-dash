package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"sync"
	"time"
)

type hackatimeReading struct {
	TodaySeconds  int64     `json:"todaySeconds"`
	Project       string    `json:"project,omitempty"`
	Editor        string    `json:"editor,omitempty"`
	LastHeartbeat time.Time `json:"lastHeartbeat,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type hackatimeCache struct {
	Token   string           `json:"token"`
	Reading hackatimeReading `json:"reading"`
}

type hackatimeSnapshot struct {
	Reading hackatimeReading `json:"reading"`
	Status  string           `json:"status"`
	Active  bool             `json:"active"`
}

type hackatimeService struct {
	client      *http.Client
	path        string
	todayURL    string
	latestURL   string
	networkMu   sync.Mutex
	mu          sync.Mutex
	token       string
	reading     hackatimeReading
	lastAttempt time.Time
	lastError   string
	retryAfter  time.Time
}

func newHackatimeService(path string) *hackatimeService {
	s := &hackatimeService{
		client:    integrationHTTPClient(),
		path:      path + ".hackatime.json",
		todayURL:  "https://hackatime.hackclub.com/api/hackatime/v1/users/current/statusbar/today",
		latestURL: "https://hackatime.hackclub.com/api/v1/my/heartbeats/most_recent",
	}
	if data, err := os.ReadFile(s.path); err == nil && len(data) <= 64*1024 {
		var cached hackatimeCache
		if json.Unmarshal(data, &cached) == nil && !cached.Reading.UpdatedAt.IsZero() && cached.Reading.TodaySeconds >= 0 {
			if token, err := integrationCredential(cached.Token); err == nil {
				s.token, s.reading, s.lastAttempt = token, cached.Reading, cached.Reading.UpdatedAt
				s.lastError = "cache only"
			}
		}
	}
	return s
}

func (s *hackatimeService) configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token != ""
}

func (s *hackatimeService) snapshot() hackatimeSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := staleIntegrationStatus(s.reading.UpdatedAt, s.lastAttempt, s.lastError, !s.reading.UpdatedAt.IsZero(), 15*time.Minute)
	if s.token == "" {
		status = "disconnected"
	}
	active := !s.reading.LastHeartbeat.IsZero() && time.Since(s.reading.LastHeartbeat) >= -time.Minute && time.Since(s.reading.LastHeartbeat) <= 5*time.Minute
	return hackatimeSnapshot{Reading: s.reading, Status: status, Active: active}
}

func (s *hackatimeService) cached(token string, reading hackatimeReading) hackatimeCache {
	return hackatimeCache{Token: token, Reading: reading}
}

func writeHackatimeCache(path string, cached hackatimeCache) error {
	data, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	return atomicFile(path, append(data, '\n'))
}

func (s *hackatimeService) connect(ctx context.Context, rawToken string) error {
	token, err := integrationCredential(rawToken)
	if err != nil {
		return err
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	reading, err := s.fetch(ctx, token)
	if err != nil {
		return err
	}
	reading.UpdatedAt = time.Now().UTC()
	if err := writeHackatimeCache(s.path, s.cached(token, reading)); err != nil {
		return err
	}
	s.mu.Lock()
	s.token, s.reading = token, reading
	s.lastAttempt, s.lastError = reading.UpdatedAt, ""
	s.retryAfter = reading.UpdatedAt.Add(time.Minute)
	s.mu.Unlock()
	return nil
}

func (s *hackatimeService) disconnect() error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.mu.Lock()
	s.token, s.reading = "", hackatimeReading{}
	s.lastAttempt, s.lastError, s.retryAfter = time.Time{}, "", time.Time{}
	s.mu.Unlock()
	return nil
}

func (s *hackatimeService) run(ctx context.Context, configPath string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if layout, err := loadLayout(configPath); err == nil {
			for _, widget := range layout.Widgets {
				if widget.Type == "activity" {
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

func (s *hackatimeService) refresh(ctx context.Context) {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	if s.token == "" || time.Now().Before(s.retryAfter) {
		s.mu.Unlock()
		return
	}
	token := s.token
	s.retryAfter = time.Now().Add(time.Minute)
	s.mu.Unlock()
	reading, err := s.fetch(ctx, token)
	now := time.Now().UTC()
	if err != nil {
		s.mu.Lock()
		s.lastAttempt, s.lastError = now, "request failed"
		var apiErr integrationAPIError
		if errors.As(err, &apiErr) && (apiErr.status == 401 || apiErr.status == 403) {
			s.lastError = "reauthorize"
		}
		s.retryAfter = now.Add(2 * time.Minute)
		s.mu.Unlock()
		return
	}
	reading.UpdatedAt = now
	if err := writeHackatimeCache(s.path, s.cached(token, reading)); err != nil {
		s.mu.Lock()
		s.lastAttempt, s.lastError = now, "cache failed"
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.reading, s.lastAttempt, s.lastError = reading, now, ""
	s.retryAfter = now.Add(time.Minute)
	s.mu.Unlock()
}

func (s *hackatimeService) get(ctx context.Context, target, token string, output any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "DashboardOS")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return integrationAPIError{resp.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(output)
}

func (s *hackatimeService) fetch(ctx context.Context, token string) (hackatimeReading, error) {
	var today struct {
		Data struct {
			GrandTotal struct {
				TotalSeconds *float64 `json:"total_seconds"`
			} `json:"grand_total"`
		} `json:"data"`
	}
	if err := s.get(ctx, s.todayURL, token, &today); err != nil {
		return hackatimeReading{}, err
	}
	if today.Data.GrandTotal.TotalSeconds == nil {
		return hackatimeReading{}, errors.New("missing Hackatime total")
	}
	seconds := *today.Data.GrandTotal.TotalSeconds
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 7*24*3600 {
		return hackatimeReading{}, errors.New("invalid Hackatime total")
	}
	var latest struct {
		HasHeartbeat bool `json:"has_heartbeat"`
		Heartbeat    *struct {
			Project  string  `json:"project"`
			Category string  `json:"category"`
			Editor   string  `json:"editor"`
			Time     float64 `json:"time"`
		} `json:"heartbeat"`
		Editor string `json:"editor"`
	}
	if err := s.get(ctx, s.latestURL, token, &latest); err != nil {
		return hackatimeReading{}, err
	}
	reading := hackatimeReading{TodaySeconds: int64(math.Round(seconds)), Editor: integrationText(latest.Editor, 60)}
	if latest.HasHeartbeat && latest.Heartbeat != nil {
		heartbeat := latest.Heartbeat
		if math.IsNaN(heartbeat.Time) || math.IsInf(heartbeat.Time, 0) || heartbeat.Time < 0 || heartbeat.Time > float64(time.Now().Add(24*time.Hour).Unix()) {
			return hackatimeReading{}, errors.New("invalid Hackatime heartbeat")
		}
		reading.Project = integrationText(heartbeat.Project, 100)
		reading.LastHeartbeat = time.Unix(int64(heartbeat.Time), 0).UTC()
		if reading.Editor == "" {
			reading.Editor = integrationText(heartbeat.Editor, 60)
		}
	}
	return reading, nil
}
