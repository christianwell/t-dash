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
	"sort"
	"strings"
	"sync"
	"time"
)

type CalendarEvent struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Location string    `json:"location,omitempty"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	AllDay   bool      `json:"allDay"`
}

type calendarCache struct {
	URL       string          `json:"url"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Events    []CalendarEvent `json:"events"`
}

type calendarService struct {
	client      *http.Client
	path        string
	networkMu   sync.Mutex
	mu          sync.Mutex
	cache       calendarCache
	lastAttempt time.Time
	lastError   string
}

func newCalendarService(path string) *calendarService {
	s := &calendarService{
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		path: path + ".calendar.json",
	}
	if data, err := os.ReadFile(s.path); err == nil {
		var cached calendarCache
		if json.Unmarshal(data, &cached) == nil && validateCalendarURL(cached.URL) == nil && !cached.UpdatedAt.IsZero() && len(cached.Events) <= 1000 {
			s.cache = cached
		}
	}
	return s
}

func validateCalendarURL(raw string) error {
	_, err := calendarURL(raw)
	return err
}

func calendarURL(raw string) (string, error) {
	if len(raw) > 2048 {
		return "", errors.New("calendar URL is too long")
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "calendar.google.com") || u.Port() != "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("calendar URL must use Google Calendar HTTPS")
	}
	if !strings.HasPrefix(u.Path, "/calendar/ical/") || !strings.HasSuffix(u.Path, "/basic.ics") {
		return "", errors.New("not a Google Calendar secret iCal address")
	}
	return u.String(), nil
}

func (s *calendarService) snapshot(now time.Time) ([]CalendarEvent, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache.URL == "" {
		return nil, "disconnected"
	}
	status := "live"
	if s.lastError != "" {
		status = "stale"
		if len(s.cache.Events) == 0 {
			status = "offline"
		}
	} else if s.cache.UpdatedAt.IsZero() {
		status = "loading"
	} else if time.Since(s.cache.UpdatedAt) > 15*time.Minute {
		status = "stale"
	}
	events := make([]CalendarEvent, 0, 2)
	for _, event := range s.cache.Events {
		if event.End.After(now) {
			event.Start, event.End = event.Start.In(now.Location()), event.End.In(now.Location())
			events = append(events, event)
			if len(events) == 2 {
				break
			}
		}
	}
	return events, status
}

func (s *calendarService) connect(ctx context.Context, raw string) error {
	normalized, err := calendarURL(raw)
	if err != nil {
		return err
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	now := time.Now().UTC()
	events, err := s.fetch(ctx, normalized, now)
	if err != nil {
		return err
	}
	return s.store(normalized, now, events)
}

func (s *calendarService) store(feedURL string, now time.Time, events []CalendarEvent) error {
	cache := calendarCache{URL: feedURL, UpdatedAt: now, Events: events}
	data, err := json.Marshal(cache)
	if err != nil {
		return err
	}
	if err := atomicFile(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache, s.lastAttempt, s.lastError = cache, now, ""
	s.mu.Unlock()
	return nil
}

func (s *calendarService) disconnect() error {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	s.mu.Lock()
	s.cache, s.lastAttempt, s.lastError = calendarCache{}, time.Time{}, ""
	s.mu.Unlock()
	return nil
}

func (s *calendarService) run(ctx context.Context, configPath string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if layout, err := loadLayout(configPath); err == nil {
			for _, widget := range layout.Widgets {
				if widget.Type == "agenda" {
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

func (s *calendarService) refresh(ctx context.Context) {
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	feedURL := s.cache.URL
	if feedURL == "" || time.Since(s.lastAttempt) < 5*time.Minute {
		s.mu.Unlock()
		return
	}
	s.lastAttempt = time.Now()
	s.mu.Unlock()
	now := time.Now().UTC()
	events, err := s.fetch(ctx, feedURL, now)
	if err != nil {
		s.mu.Lock()
		s.lastError = err.Error()
		s.mu.Unlock()
		return
	}
	if err := s.store(feedURL, now, events); err != nil {
		s.mu.Lock()
		s.lastError = err.Error()
		s.mu.Unlock()
	}
}

func (s *calendarService) fetch(ctx context.Context, feedURL string, now time.Time) ([]CalendarEvent, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("calendar returned %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024+1))
	if err != nil || len(data) > 4*1024*1024 {
		return nil, errors.New("calendar response is too large or unreadable")
	}
	events, err := parseICalendar(data, now)
	if err != nil {
		return nil, err
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].Start.Equal(events[j].Start) {
			return events[i].Title < events[j].Title
		}
		return events[i].Start.Before(events[j].Start)
	})
	if len(events) > 1000 {
		events = events[:1000]
	}
	return events, nil
}
