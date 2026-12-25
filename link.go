package main

import (
	"context"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The public editor terminates login and OAuth. Only the TV owns dashboard data.
type tvLink struct {
	session   string
	transport *http.Transport
}

func newTVLink(dir string) *tvLink {
	return &tvLink{session: filepath.Join(dir, "session"), transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", filepath.Join(dir, "tv.sock"))
		},
		IdleConnTimeout: 30 * time.Second,
	}}
}

func (l *tvLink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := "dashboardos.local:8080"
	switch r.URL.Path {
	case "/mcp":
		host = "127.0.0.1:8080"
	case "/api/codex":
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
	case "/api/layout", "/api/preview", "/api/default", "/api/calendar", "/api/spotify", "/api/weather", "/api/weather/locations", "/api/hackatime", "/api/ai-usage", "/api/tv", "/api/updates":
	default:
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, "http://"+host+r.URL.Path, r.Body)
	if err != nil {
		http.Error(w, "Ugyldig anmodning", 400)
		return
	}
	req.URL.RawQuery = r.URL.RawQuery
	req.ContentLength = r.ContentLength
	for _, name := range []string{"Content-Type", "Accept", "MCP-Protocol-Version"} {
		if v := r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	const offline = "Ingen forbindelse til TV’et. Prøv igen om lidt."
	if r.URL.Path != "/mcp" {
		data, err := os.ReadFile(l.session)
		_, invalid := hex.DecodeString(string(data))
		if err != nil || invalid != nil || len(data) != 48 {
			apiError(w, 503, offline)
			return
		}
		req.AddCookie(&http.Cookie{Name: "dashboard_session", Value: string(data)})
	}
	res, err := l.transport.RoundTrip(req)
	if err != nil {
		apiError(w, 503, offline)
		return
	}
	defer res.Body.Close()
	if res.StatusCode == 401 {
		apiError(w, 503, offline)
		return
	}
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.WriteHeader(res.StatusCode)
	io.Copy(w, res.Body)
}
