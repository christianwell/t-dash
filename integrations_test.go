package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGitHubMentionsFilteringPollingAndRecovery(t *testing.T) {
	requests := 0
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer github-test-token" {
			t.Errorf("missing GitHub authorization: %q", r.Header.Get("Authorization"))
		}
		requests++
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if requests > 1 {
			if r.Header.Get("If-Modified-Since") != "yesterday" {
				t.Errorf("missing conditional poll: %q", r.Header.Get("If-Modified-Since"))
			}
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Last-Modified", "yesterday")
		w.Header().Set("X-Poll-Interval", "120")
		fmt.Fprint(w, `[
			{"id":"1","reason":"mention","updated_at":"2026-12-14T12:00:00Z","repository":{"full_name":"hackclub/hackatime"},"subject":{"title":"Mention in DashboardOS"}},
			{"id":"2","reason":"review_requested","updated_at":"2026-12-14T12:01:00Z","repository":{"full_name":"hackclub/hackatime"},"subject":{"title":"Not a mention"}},
			{"id":"3","reason":"mention","updated_at":"2026-12-14T12:02:00Z","repository":{"full_name":"christianwell/t-dash"},"subject":{"title":"Different owner"}}
		]`)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newGitHubService(path)
	s.endpoint = server.URL
	if err := s.connect(context.Background(), "github-test-token"); err != nil {
		t.Fatal(err)
	}
	snapshot := s.snapshot()
	if snapshot.Status != "live" || len(snapshot.Mentions) != 1 || snapshot.Mentions[0].Title != "Mention in DashboardOS" {
		t.Fatalf("filtered mentions: %#v", snapshot)
	}
	if data, _ := json.Marshal(snapshot); strings.Contains(string(data), "github-test-token") {
		t.Fatal("snapshot exposed the GitHub token")
	}
	info, err := os.Stat(path + ".github.json")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private GitHub cache: %v %v", info, err)
	}
	restored := newGitHubService(path)
	if !restored.configured() || len(restored.snapshot().Mentions) != 1 {
		t.Fatal("GitHub cache did not survive restart")
	}
	s.mu.Lock()
	s.retryAfter = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.refresh(context.Background())
	if got := s.snapshot(); got.Status != "live" || len(got.Mentions) != 1 || requests != 2 {
		t.Fatalf("conditional refresh: %#v requests=%d", got, requests)
	}
	fail = true
	s.mu.Lock()
	s.retryAfter = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.refresh(context.Background())
	if got := s.snapshot(); got.Status != "stale" || len(got.Mentions) != 1 {
		t.Fatalf("outage did not retain mentions: %#v", got)
	}
	if err := s.disconnect(); err != nil {
		t.Fatal(err)
	}
	if s.configured() || s.snapshot().Status != "disconnected" {
		t.Fatal("GitHub disconnect left configured state")
	}
	if _, err := os.Stat(path + ".github.json"); !os.IsNotExist(err) {
		t.Fatal("GitHub disconnect retained private data")
	}
}

func TestGitHubMentionOnSecondPage(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `[{"id":"page-2","reason":"mention","updated_at":"2026-12-14T12:00:00Z","repository":{"full_name":"hackclub/hackatime"},"subject":{"title":"Found on page two"}}]`)
			return
		}
		fmt.Fprint(w, `[`)
		for index := 0; index < 50; index++ {
			if index > 0 {
				fmt.Fprint(w, `,`)
			}
			fmt.Fprintf(w, `{"id":%q,"reason":"mention","updated_at":"2026-12-14T12:00:00Z","repository":{"full_name":"other/repo"},"subject":{"title":"Other repository"}}`, fmt.Sprint(index))
		}
		fmt.Fprint(w, `]`)
	}))
	defer server.Close()
	s := newGitHubService(filepath.Join(t.TempDir(), "layout.json"))
	s.endpoint = server.URL + "/notifications?participating=true"
	if err := s.connect(context.Background(), "github-test-token"); err != nil {
		t.Fatal(err)
	}
	snapshot := s.snapshot()
	if requests != 2 || len(snapshot.Mentions) != 1 || snapshot.Mentions[0].Title != "Found on page two" || snapshot.Truncated {
		t.Fatalf("second page was omitted: requests=%d snapshot=%#v", requests, snapshot)
	}
}

func TestHackatimeReadingAndOutage(t *testing.T) {
	fail := false
	heartbeatTime := float64(time.Now().Add(-time.Minute).Unix())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hackatime-test-key" {
			t.Errorf("missing Hackatime authorization")
		}
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/today":
			fmt.Fprint(w, `{"data":{"grand_total":{"total_seconds":7450.0,"text":"2 hrs 4 mins"}}}`)
		case "/latest":
			fmt.Fprintf(w, `{"has_heartbeat":true,"heartbeat":{"project":"DashboardOS","category":"coding","time":%.0f},"editor":"VS Code","time_ago":"1 minute ago"}`, heartbeatTime)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newHackatimeService(path)
	s.todayURL, s.latestURL = server.URL+"/today", server.URL+"/latest"
	if err := s.connect(context.Background(), "hackatime-test-key"); err != nil {
		t.Fatal(err)
	}
	snapshot := s.snapshot()
	if snapshot.Status != "live" || !snapshot.Active || snapshot.Reading.TodaySeconds != 7450 || snapshot.Reading.Project != "DashboardOS" || snapshot.Reading.Editor != "VS Code" {
		t.Fatalf("Hackatime reading: %#v", snapshot)
	}
	restored := newHackatimeService(path)
	if restored.snapshot().Reading.Project != "DashboardOS" {
		t.Fatal("Hackatime cache did not survive restart")
	}
	fail = true
	s.mu.Lock()
	s.retryAfter = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.refresh(context.Background())
	if got := s.snapshot(); got.Status != "stale" || got.Reading.TodaySeconds != 7450 {
		t.Fatalf("Hackatime outage: %#v", got)
	}
	if err := s.disconnect(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".hackatime.json"); !os.IsNotExist(err) {
		t.Fatal("Hackatime disconnect retained private data")
	}
}

func TestHackatimeRejectsMissingTotal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/today" {
			fmt.Fprint(w, `{"data":{"grand_total":{"total_seconds":null}}}`)
			return
		}
		fmt.Fprint(w, `{"has_heartbeat":false,"heartbeat":null,"editor":null,"time_ago":null}`)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newHackatimeService(path)
	s.todayURL, s.latestURL = server.URL+"/today", server.URL+"/latest"
	if err := s.connect(context.Background(), "hackatime-test-key"); err == nil {
		t.Fatal("missing Hackatime total became a live zero reading")
	}
	if s.configured() {
		t.Fatal("invalid response stored credentials")
	}
	if _, err := os.Stat(path + ".hackatime.json"); !os.IsNotExist(err) {
		t.Fatal("invalid response created a cache")
	}
}

func TestAIUsageTokenPassAndUnavailableBalance(t *testing.T) {
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gateway-test-key" {
			t.Errorf("missing AI Gateway authorization")
		}
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"balance":"95.50","token_pass":{"remaining":null,"resets_at":"2027-01-01T00:00:00Z"},"total_used":"4.50"}`)
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newAIUsageService(path)
	s.creditsURL = server.URL
	if err := s.connect(context.Background(), "gateway-test-key"); err != nil {
		t.Fatal(err)
	}
	snapshot := s.snapshot()
	if snapshot.Status != "live" || !snapshot.Reading.HasTokenPass || snapshot.Reading.TokenPassRemaining != nil || snapshot.Reading.Balance != 95.5 || snapshot.Reading.TotalUsed != 4.5 || snapshot.Reading.TokenPassResetsAt.IsZero() {
		t.Fatalf("AI usage reading: %#v", snapshot)
	}
	fail = true
	s.mu.Lock()
	s.retryAfter = time.Now().Add(-time.Second)
	s.mu.Unlock()
	s.refresh(context.Background())
	if got := s.snapshot(); got.Status != "stale" || got.Reading.Balance != 95.5 {
		t.Fatalf("AI usage outage: %#v", got)
	}
	if err := s.disconnect(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".ai-usage.json"); !os.IsNotExist(err) {
		t.Fatal("AI usage disconnect retained private data")
	}
}

func TestIntegrationOldCacheIsStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layout.json")
	reading := aiUsageReading{Balance: 10, TotalUsed: 5, UpdatedAt: time.Now().Add(-2 * time.Hour)}
	if err := writeAIUsageCache(path+".ai-usage.json", aiUsageCache{Token: "gateway-test-key", Reading: reading}); err != nil {
		t.Fatal(err)
	}
	s := newAIUsageService(path)
	if got := s.snapshot().Status; got != "stale" {
		t.Fatalf("restored cache was not stale before refresh: %s", got)
	}
	s.mu.Lock()
	s.lastError = ""
	s.mu.Unlock()
	if got := s.snapshot().Status; got != "stale" {
		t.Fatalf("old cache was labelled live: %s", got)
	}
}

func TestCredentialIntegrationAPIProtectsToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer github-test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `[]`)
	}))
	defer server.Close()
	e := newMCPTestEditor(t)
	e.github = newGitHubService(filepath.Join(t.TempDir(), "layout.json"))
	e.github.endpoint = server.URL
	if got := loginTestRequest(t, e, "PUT", "/api/github", map[string]string{"token": "github-test-token"}, nil).Code; got != 401 {
		t.Fatalf("unpaired credential write: %d", got)
	}
	paired := loginTestRequest(t, e, "POST", "/api/pair", map[string]string{"code": e.code}, nil)
	cookie := paired.Result().Cookies()[0]
	connected := loginTestRequest(t, e, "PUT", "/api/github", map[string]string{"token": "github-test-token"}, cookie)
	if connected.Code != 200 || strings.Contains(connected.Body.String(), "github-test-token") || !strings.Contains(connected.Body.String(), `"status":"live"`) {
		t.Fatalf("credential API response: %d %s", connected.Code, connected.Body.String())
	}
	status := loginTestRequest(t, e, "GET", "/api/github", nil, cookie)
	if status.Code != 200 || strings.Contains(status.Body.String(), "github-test-token") {
		t.Fatalf("credential status exposed a secret: %d %s", status.Code, status.Body.String())
	}
	if got := loginTestRequest(t, e, "DELETE", "/api/github", nil, cookie); got.Code != 200 {
		t.Fatalf("credential disconnect: %d", got.Code)
	}
}

func TestIntegrationClientRejectsRedirect(t *testing.T) {
	redirects := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirects++
		if r.Header.Get("Authorization") != "" {
			t.Error("credential followed redirect")
		}
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()
	req, _ := http.NewRequest(http.MethodGet, source.URL, nil)
	req.Header.Set("Authorization", "Bearer private-test-token")
	resp, err := integrationHTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || redirects != 0 {
		t.Fatalf("redirect was followed: status=%d targets=%d", resp.StatusCode, redirects)
	}
}

func TestIntegrationCredentialValidation(t *testing.T) {
	for _, value := range []string{"short", "contains space", "line\nbreak", ""} {
		if _, err := integrationCredential(value); err == nil {
			t.Fatalf("invalid credential accepted: %q", value)
		}
	}
	if got, err := integrationCredential("  valid-token-123  "); err != nil || got != "valid-token-123" {
		t.Fatalf("valid credential: %q %v", got, err)
	}
}
