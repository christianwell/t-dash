package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type gitHubMention struct {
	ID         string    `json:"id"`
	Repository string    `json:"repository"`
	Title      string    `json:"title"`
	Reason     string    `json:"reason"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type gitHubCache struct {
	Token        string          `json:"token"`
	Mentions     []gitHubMention `json:"mentions"`
	UpdatedAt    time.Time       `json:"updatedAt"`
	LastModified string          `json:"lastModified,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"`
}

type gitHubSnapshot struct {
	Mentions  []gitHubMention `json:"mentions"`
	Status    string          `json:"status"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Truncated bool            `json:"truncated,omitempty"`
}

type gitHubService struct {
	client       *http.Client
	path         string
	endpoint     string
	networkMu    sync.Mutex
	mu           sync.Mutex
	token        string
	mentions     []gitHubMention
	updatedAt    time.Time
	lastAttempt  time.Time
	lastError    string
	lastModified string
	truncated    bool
	pollInterval time.Duration
	retryAfter   time.Time
}

func newGitHubService(path string) *gitHubService {
	s := &gitHubService{
		client:       integrationHTTPClient(),
		path:         path + ".github.json",
		endpoint:     "https://api.github.com/notifications?participating=true&per_page=50",
		pollInterval: time.Minute,
	}
	if data, err := os.ReadFile(s.path); err == nil && len(data) <= 1024*1024 {
		var cached gitHubCache
		if json.Unmarshal(data, &cached) == nil && !cached.UpdatedAt.IsZero() && len(cached.Mentions) <= 200 {
			if token, err := integrationCredential(cached.Token); err == nil {
				s.token, s.mentions, s.updatedAt = token, cached.Mentions, cached.UpdatedAt
				s.lastAttempt, s.lastModified, s.truncated = cached.UpdatedAt, cached.LastModified, cached.Truncated
				s.lastError = "cache only"
			}
		}
	}
	return s
}

func (s *gitHubService) configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token != ""
}

func (s *gitHubService) snapshot() gitHubSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	mentions := append([]gitHubMention(nil), s.mentions...)
	status := staleIntegrationStatus(s.updatedAt, s.lastAttempt, s.lastError, !s.updatedAt.IsZero(), 15*time.Minute)
	if s.token == "" {
		status = "disconnected"
	}
	return gitHubSnapshot{Mentions: mentions, Status: status, UpdatedAt: s.updatedAt, Truncated: s.truncated}
}

func (s *gitHubService) cache() gitHubCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	return gitHubCache{Token: s.token, Mentions: s.mentions, UpdatedAt: s.updatedAt, LastModified: s.lastModified, Truncated: s.truncated}
}

func writeGitHubCache(path string, cached gitHubCache) error {
	data, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	return atomicFile(path, append(data, '\n'))
}

func (s *gitHubService) connect(ctx context.Context, rawToken string) error {
	token, err := integrationCredential(rawToken)
	if err != nil {
		return err
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	result, err := s.fetch(ctx, token, "")
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	cached := gitHubCache{Token: token, Mentions: result.mentions, UpdatedAt: now, LastModified: result.lastModified, Truncated: result.truncated}
	if err := writeGitHubCache(s.path, cached); err != nil {
		return err
	}
	s.mu.Lock()
	s.token, s.mentions, s.updatedAt = token, result.mentions, now
	s.lastAttempt, s.lastModified, s.lastError = now, result.lastModified, ""
	s.truncated = result.truncated
	s.pollInterval, s.retryAfter = result.pollInterval, now.Add(result.pollInterval)
	s.mu.Unlock()
	return nil
}

func (s *gitHubService) disconnect() error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.mu.Lock()
	s.token, s.mentions, s.updatedAt = "", nil, time.Time{}
	s.lastAttempt, s.lastError, s.lastModified = time.Time{}, "", ""
	s.truncated = false
	s.retryAfter, s.pollInterval = time.Time{}, time.Minute
	s.mu.Unlock()
	return nil
}

func (s *gitHubService) run(ctx context.Context, configPath string) {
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

func (s *gitHubService) refresh(ctx context.Context) {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	if s.token == "" || time.Now().Before(s.retryAfter) {
		s.mu.Unlock()
		return
	}
	token, lastModified := s.token, s.lastModified
	s.retryAfter = time.Now().Add(s.pollInterval)
	s.mu.Unlock()
	result, err := s.fetch(ctx, token, lastModified)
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
	cached := s.cache()
	cached.UpdatedAt = now
	if !result.notModified {
		cached.Mentions = result.mentions
		cached.LastModified = result.lastModified
		cached.Truncated = result.truncated
	}
	if err := writeGitHubCache(s.path, cached); err != nil {
		s.mu.Lock()
		s.lastAttempt, s.lastError = now, "cache failed"
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	s.mentions, s.updatedAt = cached.Mentions, now
	s.lastAttempt, s.lastModified, s.lastError = now, cached.LastModified, ""
	s.truncated = cached.Truncated
	s.pollInterval, s.retryAfter = result.pollInterval, now.Add(result.pollInterval)
	s.mu.Unlock()
}

type integrationAPIError struct{ status int }

func (e integrationAPIError) Error() string { return fmt.Sprintf("integration returned %d", e.status) }

type gitHubFetchResult struct {
	mentions     []gitHubMention
	lastModified string
	pollInterval time.Duration
	notModified  bool
	truncated    bool
}

type gitHubNotification struct {
	ID         string    `json:"id"`
	Reason     string    `json:"reason"`
	UpdatedAt  time.Time `json:"updated_at"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	Subject struct {
		Title string `json:"title"`
	} `json:"subject"`
}

type gitHubPage struct {
	notifications []gitHubNotification
	lastModified  string
	pollInterval  time.Duration
	notModified   bool
}

func (s *gitHubService) fetchPage(ctx context.Context, target, token, lastModified string) (gitHubPage, error) {
	var page gitHubPage
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return page, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "DashboardOS")
	if lastModified != "" {
		req.Header.Set("If-Modified-Since", lastModified)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return page, err
	}
	defer resp.Body.Close()
	if seconds, err := strconv.Atoi(resp.Header.Get("X-Poll-Interval")); err == nil && seconds >= 60 && seconds <= 86400 {
		page.pollInterval = time.Duration(seconds) * time.Second
	}
	if resp.StatusCode == http.StatusNotModified {
		page.notModified = true
		return page, nil
	}
	if resp.StatusCode != http.StatusOK {
		return page, integrationAPIError{resp.StatusCode}
	}
	page.lastModified = resp.Header.Get("Last-Modified")
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1024*1024)).Decode(&page.notifications); err != nil {
		return page, err
	}
	return page, nil
}

func appendGitHubMentions(result *gitHubFetchResult, notifications []gitHubNotification) {
	for _, item := range notifications {
		repository := integrationText(item.Repository.FullName, 100)
		if !strings.HasPrefix(strings.ToLower(repository), "hackclub/") || (item.Reason != "mention" && item.Reason != "team_mention") || item.UpdatedAt.IsZero() {
			continue
		}
		mention := gitHubMention{ID: integrationText(item.ID, 40), Repository: repository, Title: integrationText(item.Subject.Title, 160), Reason: item.Reason, UpdatedAt: item.UpdatedAt}
		if mention.Title == "" {
			mention.Title = "Uden titel"
		}
		result.mentions = append(result.mentions, mention)
	}
}

func (s *gitHubService) fetch(ctx context.Context, token, lastModified string) (gitHubFetchResult, error) {
	result := gitHubFetchResult{pollInterval: time.Minute, lastModified: lastModified}
	endpoint, err := url.Parse(s.endpoint)
	if err != nil {
		return result, err
	}
	const maxPages = 4
	for pageNumber := 1; pageNumber <= maxPages; pageNumber++ {
		pageURL := *endpoint
		query := pageURL.Query()
		query.Set("per_page", "50")
		query.Set("page", strconv.Itoa(pageNumber))
		pageURL.RawQuery = query.Encode()
		conditional := ""
		if pageNumber == 1 {
			conditional = lastModified
		}
		page, err := s.fetchPage(ctx, pageURL.String(), token, conditional)
		if err != nil {
			return result, err
		}
		if page.pollInterval > result.pollInterval {
			result.pollInterval = page.pollInterval
		}
		if page.notModified {
			if pageNumber == 1 {
				result.notModified = true
			}
			return result, nil
		}
		if pageNumber == 1 && page.lastModified != "" {
			result.lastModified = page.lastModified
		}
		appendGitHubMentions(&result, page.notifications)
		if len(page.notifications) < 50 {
			return result, nil
		}
		if pageNumber == maxPages {
			result.truncated = true
		}
	}
	return result, nil
}
