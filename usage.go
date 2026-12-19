package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"
)

type aiUsageReading struct {
	Balance            float64   `json:"balance"`
	TotalUsed          float64   `json:"totalUsed"`
	HasTokenPass       bool      `json:"hasTokenPass"`
	TokenPassRemaining *float64  `json:"tokenPassRemaining,omitempty"`
	TokenPassResetsAt  time.Time `json:"tokenPassResetsAt,omitempty"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

type aiUsageCache struct {
	Token   string         `json:"token"`
	Reading aiUsageReading `json:"reading"`
}

type aiUsageSnapshot struct {
	Reading aiUsageReading `json:"reading"`
	Status  string         `json:"status"`
}

type aiUsageService struct {
	client      *http.Client
	path        string
	creditsURL  string
	networkMu   sync.Mutex
	mu          sync.Mutex
	token       string
	reading     aiUsageReading
	lastAttempt time.Time
	lastError   string
	retryAfter  time.Time
}

func newAIUsageService(path string) *aiUsageService {
	s := &aiUsageService{client: integrationHTTPClient(), path: path + ".ai-usage.json", creditsURL: "https://ai-gateway.vercel.sh/v1/credits"}
	if data, err := os.ReadFile(s.path); err == nil && len(data) <= 64*1024 {
		var cached aiUsageCache
		if json.Unmarshal(data, &cached) == nil && !cached.Reading.UpdatedAt.IsZero() && cached.Reading.Balance >= 0 && cached.Reading.TotalUsed >= 0 {
			if token, err := integrationCredential(cached.Token); err == nil {
				s.token, s.reading, s.lastAttempt = token, cached.Reading, cached.Reading.UpdatedAt
				s.lastError = "cache only"
			}
		}
	}
	return s
}

func (s *aiUsageService) configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token != ""
}

func (s *aiUsageService) snapshot() aiUsageSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := staleIntegrationStatus(s.reading.UpdatedAt, s.lastAttempt, s.lastError, !s.reading.UpdatedAt.IsZero(), 30*time.Minute)
	if s.token == "" {
		status = "disconnected"
	}
	return aiUsageSnapshot{Reading: s.reading, Status: status}
}

func writeAIUsageCache(path string, cached aiUsageCache) error {
	data, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	return atomicFile(path, append(data, '\n'))
}

func (s *aiUsageService) connect(ctx context.Context, rawToken string) error {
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
	if err := writeAIUsageCache(s.path, aiUsageCache{Token: token, Reading: reading}); err != nil {
		return err
	}
	s.mu.Lock()
	s.token, s.reading = token, reading
	s.lastAttempt, s.lastError = reading.UpdatedAt, ""
	s.retryAfter = reading.UpdatedAt.Add(5 * time.Minute)
	s.mu.Unlock()
	return nil
}

func (s *aiUsageService) disconnect() error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.mu.Lock()
	s.token, s.reading = "", aiUsageReading{}
	s.lastAttempt, s.lastError, s.retryAfter = time.Time{}, "", time.Time{}
	s.mu.Unlock()
	return nil
}

func (s *aiUsageService) run(ctx context.Context, configPath string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if layout, err := loadLayout(configPath); err == nil {
			for _, widget := range layout.Widgets {
				if widget.Type == "spending" {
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

func (s *aiUsageService) refresh(ctx context.Context) {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	if s.token == "" || time.Now().Before(s.retryAfter) {
		s.mu.Unlock()
		return
	}
	token := s.token
	s.retryAfter = time.Now().Add(5 * time.Minute)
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
		s.retryAfter = now.Add(5 * time.Minute)
		s.mu.Unlock()
		return
	}
	reading.UpdatedAt = now
	if err := writeAIUsageCache(s.path, aiUsageCache{Token: token, Reading: reading}); err != nil {
		s.mu.Lock()
		s.lastAttempt, s.lastError = now, "cache failed"
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.reading, s.lastAttempt, s.lastError = reading, now, ""
	s.retryAfter = now.Add(5 * time.Minute)
	s.mu.Unlock()
}

func (s *aiUsageService) fetch(ctx context.Context, token string) (aiUsageReading, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.creditsURL, nil)
	if err != nil {
		return aiUsageReading{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "DashboardOS")
	resp, err := s.client.Do(req)
	if err != nil {
		return aiUsageReading{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return aiUsageReading{}, integrationAPIError{resp.StatusCode}
	}
	var payload struct {
		Balance   string `json:"balance"`
		TotalUsed string `json:"total_used"`
		TokenPass *struct {
			Remaining *string `json:"remaining"`
			ResetsAt  string  `json:"resets_at"`
		} `json:"token_pass"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&payload); err != nil {
		return aiUsageReading{}, err
	}
	balance, err := usageAmount(payload.Balance)
	if err != nil {
		return aiUsageReading{}, err
	}
	totalUsed, err := usageAmount(payload.TotalUsed)
	if err != nil {
		return aiUsageReading{}, err
	}
	reading := aiUsageReading{Balance: balance, TotalUsed: totalUsed}
	if payload.TokenPass != nil {
		reading.HasTokenPass = true
		if payload.TokenPass.Remaining != nil {
			remaining, err := usageAmount(*payload.TokenPass.Remaining)
			if err != nil {
				return aiUsageReading{}, err
			}
			reading.TokenPassRemaining = &remaining
		}
		if payload.TokenPass.ResetsAt != "" {
			resetsAt, err := time.Parse(time.RFC3339, payload.TokenPass.ResetsAt)
			if err != nil {
				return aiUsageReading{}, errors.New("invalid Token Pass reset time")
			}
			reading.TokenPassResetsAt = resetsAt
		}
	}
	return reading, nil
}

func usageAmount(raw string) (float64, error) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1e9 {
		return 0, errors.New("invalid AI Gateway amount")
	}
	return value, nil
}
