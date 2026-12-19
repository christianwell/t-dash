package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
		if r.Header.Get("Authorization") != "Bearer hackatime-test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/today":
			fmt.Fprint(w, `{"data":{"grand_total":{"total_seconds":600}}}`)
		case "/latest":
			fmt.Fprint(w, `{"has_heartbeat":false}`)
		}
	}))
	defer server.Close()
	e := newMCPTestEditor(t)
	e.hackatime = newHackatimeService(filepath.Join(t.TempDir(), "layout.json"))
	e.hackatime.todayURL, e.hackatime.latestURL = server.URL+"/today", server.URL+"/latest"
	if got := loginTestRequest(t, e, "PUT", "/api/hackatime", map[string]string{"token": "hackatime-test-key"}, nil).Code; got != 401 {
		t.Fatalf("unpaired credential write: %d", got)
	}
	paired := loginTestRequest(t, e, "POST", "/api/pair", map[string]string{"code": e.code}, nil)
	cookie := paired.Result().Cookies()[0]
	connected := loginTestRequest(t, e, "PUT", "/api/hackatime", map[string]string{"token": "hackatime-test-key"}, cookie)
	if connected.Code != 200 || strings.Contains(connected.Body.String(), "hackatime-test-key") || !strings.Contains(connected.Body.String(), `"status":"live"`) {
		t.Fatalf("credential API response: %d %s", connected.Code, connected.Body.String())
	}
	status := loginTestRequest(t, e, "GET", "/api/hackatime", nil, cookie)
	if status.Code != 200 || strings.Contains(status.Body.String(), "hackatime-test-key") {
		t.Fatalf("credential status exposed a secret: %d %s", status.Code, status.Body.String())
	}
	if got := loginTestRequest(t, e, "DELETE", "/api/hackatime", nil, cookie); got.Code != 200 {
		t.Fatalf("credential disconnect: %d", got.Code)
	}
	if got := loginTestRequest(t, e, "GET", "/api/github", nil, cookie); got.Code != 404 {
		t.Fatalf("removed GitHub API still responds: %d", got.Code)
	}
}

func TestCodexPairedLoopbackSyncAndStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layout.json")
	e := newMCPTestEditor(t)
	e.codex = newCodexService(path)
	now := time.Now().UTC()
	reading := codexReading{UpdatedAt: now, Primary: &codexWindow{UsedPercent: 27, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour)}, Secondary: &codexWindow{UsedPercent: 61, WindowDurationMins: 10080, ResetsAt: now.Add(3 * 24 * time.Hour)}}
	call := func(method, url, remote string, cookie *http.Cookie, data codexReading) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(data)
		req := httptest.NewRequest(method, url, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remote
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		e.ServeHTTP(res, req)
		return res
	}
	url := "http://127.0.0.1:8080/api/codex"
	if got := call("PUT", url, "127.0.0.1:1357", nil, reading).Code; got != 401 {
		t.Fatalf("unpaired sync accepted: %d", got)
	}
	paired := loginTestRequest(t, e, "POST", "/api/pair", map[string]string{"code": e.code}, nil)
	cookie := paired.Result().Cookies()[0]
	for _, remote := range []string{"192.0.2.10:1357", "[::ffff:192.0.2.1]:1357"} {
		if got := call("PUT", url, remote, cookie, reading).Code; got != 404 {
			t.Fatalf("non-loopback sync accepted from %q: %d", remote, got)
		}
	}
	if got := call("PUT", "http://dashboard.local/api/codex", "127.0.0.1:1357", cookie, reading).Code; got != 404 {
		t.Fatalf("LAN host sync accepted: %d", got)
	}
	if got := call("PUT", url, "127.0.0.1:1357", cookie, reading).Code; got != 200 {
		t.Fatalf("paired loopback sync rejected: %d", got)
	}
	if got := e.codex.snapshot(); got.Status != "live" || got.Reading.Primary.UsedPercent != 27 || got.Reading.Secondary.UsedPercent != 61 {
		t.Fatalf("wrong quota data: %+v", got)
	}
	preview := loginTestRequest(t, e, "POST", "/api/preview", sample(t), cookie)
	if preview.Code != 200 {
		t.Fatalf("editor preview failed: %d", preview.Code)
	}
	img, err := png.Decode(bytes.NewReader(preview.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	// The short window has 73% left, the week 39%. Only the first
	// clockwise ring should reach the bottom of its track.
	for _, w := range sample(t).Widgets {
		if w.Type == "spending" {
			r := bounds(w)
			for i, x := range []int{r.Min.X + 78, r.Min.X + 78 + (r.Dx()-28)/2} {
				_, green, _, _ := img.At(x, r.Min.Y+150).RGBA()
				if (green > 0x9000) != (i == 0) {
					t.Errorf("Codex ring %d does not show remaining quota", i)
				}
			}
		}
	}
	e.codex = nil
	withoutCodex := loginTestRequest(t, e, "POST", "/api/preview", sample(t), cookie)
	e.codex = newCodexService(path)
	if withoutCodex.Code != 200 || bytes.Equal(preview.Body.Bytes(), withoutCodex.Body.Bytes()) {
		t.Fatal("editor preview did not render Codex usage")
	}
	if info, err := os.Stat(path + ".codex.json"); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("Codex cache permissions: %v %v", info, err)
	}
	reading.Primary.UsedPercent = 101
	if got := call("PUT", url, "127.0.0.1:1357", cookie, reading).Code; got != 400 {
		t.Fatalf("invalid quota accepted: %d", got)
	}
	if got := e.codex.snapshot().Reading.Primary.UsedPercent; got != 27 {
		t.Fatalf("invalid quota overwrote cache: %d", got)
	}
	reading.Primary.UsedPercent = 27
	reading.UpdatedAt = now.Add(-20 * time.Minute)
	if err := e.codex.update(reading); err == nil {
		t.Fatal("older reading replaced current snapshot")
	}
	stale := newCodexService(filepath.Join(t.TempDir(), "other.json"))
	encoded, _ := json.Marshal(reading)
	if err := atomicFile(stale.path, encoded); err != nil || stale.snapshot().Status != "stale" {
		t.Fatalf("stale snapshot not labelled: %v %+v", err, stale.snapshot())
	}
	if got := call("POST", "http://127.0.0.1:8080/api/pair/end", "127.0.0.1:1357", cookie, reading).Code; got != 200 {
		t.Fatalf("temporary pairing did not close: %d", got)
	}
	if got := call("PUT", url, "127.0.0.1:1357", cookie, reading).Code; got != 401 {
		t.Fatalf("closed pairing still accepted: %d", got)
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
