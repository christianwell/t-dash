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
	Source   string    `json:"source,omitempty"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	AllDay   bool      `json:"allDay"`
}

type calendarFeed struct {
	URL       string          `json:"url"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Events    []CalendarEvent `json:"events"`
}

type calendarCache struct {
	Feeds []calendarFeed `json:"feeds"`
}

type calendarService struct {
	client       *http.Client
	path         string
	networkMu    sync.Mutex
	mu           sync.Mutex
	cache        calendarCache
	lastAttempts map[string]time.Time
	lastErrors   map[string]string
}

func newCalendarService(path string) *calendarService {
	s := &calendarService{
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		path:         path + ".calendar.json",
		lastAttempts: map[string]time.Time{},
		lastErrors:   map[string]string{},
	}
	if data, err := os.ReadFile(s.path); err == nil {
		var stored struct {
			Feeds     []calendarFeed  `json:"feeds"`
			URL       string          `json:"url"`
			UpdatedAt time.Time       `json:"updatedAt"`
			Events    []CalendarEvent `json:"events"`
		}
		if json.Unmarshal(data, &stored) == nil {
			if len(stored.Feeds) == 0 && stored.URL != "" {
				stored.Feeds = []calendarFeed{{URL: stored.URL, UpdatedAt: stored.UpdatedAt, Events: stored.Events}}
			}
			for _, feed := range stored.Feeds {
				if validateCalendarURL(feed.URL) == nil && !feed.UpdatedAt.IsZero() && len(feed.Events) <= 1000 && len(s.cache.Feeds) < 8 {
					s.cache.Feeds = append(s.cache.Feeds, feed)
					s.lastAttempts[feed.URL] = feed.UpdatedAt
				}
			}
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
	if err != nil || u.Scheme != "https" || u.Port() != "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("calendar URL must use HTTPS")
	}
	host := strings.ToLower(u.Hostname())
	google := host == "calendar.google.com"
	aula := host == "aula.dk" || strings.HasSuffix(host, ".aula.dk")
	if !google && !aula {
		return "", errors.New("calendar URL must use Google Calendar or AULA")
	}
	if google && (!strings.HasPrefix(u.Path, "/calendar/ical/") || !strings.HasSuffix(u.Path, "/basic.ics")) {
		return "", errors.New("not a Google Calendar secret iCal address")
	}
	return u.String(), nil
}

func (s *calendarService) snapshot(now time.Time) ([]CalendarEvent, string) {
	return s.upcoming(now, false)
}

func (s *calendarService) upcoming(now time.Time, timedOnly bool) ([]CalendarEvent, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache.Feeds) == 0 {
		return nil, "disconnected"
	}
	status := "live"
	hasCachedEvents, hasError := false, false
	var all []CalendarEvent
	for _, feed := range s.cache.Feeds {
		if len(feed.Events) > 0 {
			hasCachedEvents = true
		}
		if s.lastErrors[feed.URL] != "" {
			hasError = true
			status = "stale"
		} else if feed.UpdatedAt.IsZero() && status == "live" {
			status = "loading"
		} else if time.Since(feed.UpdatedAt) > 15*time.Minute {
			status = "stale"
		}
		all = append(all, feed.Events...)
	}
	if hasError && !hasCachedEvents {
		status = "offline"
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Start.Before(all[j].Start) })
	events := make([]CalendarEvent, 0, 2)
	seen := map[string]bool{}
	for _, event := range all {
		if timedOnly && (event.AllDay || !event.Start.After(now)) {
			continue
		}
		key := event.ID + "@" + event.Start.UTC().Format(time.RFC3339Nano)
		if event.ID == "" {
			key = event.Title + key
		}
		if seen[key] || !event.End.After(now) {
			continue
		}
		seen[key] = true
		event.Start, event.End = event.Start.In(now.Location()), event.End.In(now.Location())
		events = append(events, event)
		if len(events) == 2 {
			break
		}
	}
	return events, status
}

func (s *calendarService) feedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.cache.Feeds)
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
	events = append([]CalendarEvent(nil), events...)
	if parsed, _ := url.Parse(feedURL); parsed != nil {
		host := strings.ToLower(parsed.Hostname())
		if host == "aula.dk" || strings.HasSuffix(host, ".aula.dk") {
			for index := range events {
				events[index].Source = "AULA"
			}
		}
	}
	s.mu.Lock()
	feeds := append([]calendarFeed(nil), s.cache.Feeds...)
	found := false
	for index := range feeds {
		if feeds[index].URL == feedURL {
			feeds[index] = calendarFeed{URL: feedURL, UpdatedAt: now, Events: events}
			found = true
			break
		}
	}
	if !found {
		if len(feeds) >= 8 {
			s.mu.Unlock()
			return errors.New("calendar feed limit reached")
		}
		feeds = append(feeds, calendarFeed{URL: feedURL, UpdatedAt: now, Events: events})
	}
	s.mu.Unlock()
	data, err := json.Marshal(calendarCache{Feeds: feeds})
	if err != nil {
		return err
	}
	if err := atomicFile(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.mu.Lock()
	s.cache.Feeds = feeds
	s.lastAttempts[feedURL] = now
	delete(s.lastErrors, feedURL)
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
	s.cache = calendarCache{}
	s.lastAttempts = map[string]time.Time{}
	s.lastErrors = map[string]string{}
	s.mu.Unlock()
	return nil
}

func (s *calendarService) run(ctx context.Context, configPath string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if layout, err := loadLayout(configPath); err == nil {
			for _, widget := range layout.Widgets {
				if widget.Type == "agenda" || widget.Type == "nextevent" {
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
	urls := make([]string, 0, len(s.cache.Feeds))
	for _, feed := range s.cache.Feeds {
		urls = append(urls, feed.URL)
	}
	s.mu.Unlock()
	for _, feedURL := range urls {
		s.mu.Lock()
		if time.Since(s.lastAttempts[feedURL]) < 5*time.Minute {
			s.mu.Unlock()
			continue
		}
		s.lastAttempts[feedURL] = time.Now()
		s.mu.Unlock()
		now := time.Now().UTC()
		events, err := s.fetch(ctx, feedURL, now)
		if err != nil {
			s.mu.Lock()
			s.lastErrors[feedURL] = err.Error()
			s.mu.Unlock()
			continue
		}
		if err := s.store(feedURL, now, events); err != nil {
			s.mu.Lock()
			s.lastErrors[feedURL] = err.Error()
			s.mu.Unlock()
		}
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
