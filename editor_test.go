package main

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPairedEditorPersistenceAndRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layout.json")
	if err := initializeConfig(path); err != nil {
		t.Fatal(err)
	}
	location, _ := time.LoadLocation("Europe/Copenhagen")
	e, err := newEditor(path, location, newWeatherService(path), newSpotifyService(path, ""), newCalendarService(path), newSystemService(), newUpdater(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	call := func(method, route string, payload any, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		t.Helper()
		var data []byte
		if payload != nil {
			data, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, "http://dashboard.local"+route, bytes.NewReader(data))
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	if got := call("GET", "/api/layout", nil, nil, "").Code; got != 401 {
		t.Fatalf("unpaired GET: %d", got)
	}
	if got := call("PUT", "/api/layout", map[string]string{}, nil, "").Code; got != 401 {
		t.Fatalf("unpaired write: %d", got)
	}
	if got := call("POST", "/api/pair", map[string]string{"code": "wrong"}, nil, "").Code; got != 401 {
		t.Fatalf("bad code: %d", got)
	}
	paired := call("POST", "/api/pair", map[string]string{"code": e.code}, nil, "http://dashboard.local")
	if paired.Code != 200 || len(paired.Result().Cookies()) != 1 {
		t.Fatalf("pairing failed: %d", paired.Code)
	}
	cookie := paired.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie not protected")
	}
	if got := call("POST", "/api/preview", sample(t), cookie, "http://attacker.local").Code; got != 403 {
		t.Fatalf("cross-origin preview: %d", got)
	}
	if got := call("GET", "/api/updates", nil, nil, "").Code; got != 401 {
		t.Fatalf("unpaired update check: %d", got)
	}
	if got := call("POST", "/api/updates", nil, cookie, "http://attacker.local").Code; got != 403 {
		t.Fatalf("cross-origin update: %d", got)
	}
	if got := call("POST", "/api/updates", nil, cookie, "http://dashboard.local").Code; got != 403 {
		t.Fatalf("unmanaged update accepted: %d", got)
	}
	health := httptest.NewRequest("GET", "http://dashboard.local/api/health", nil)
	health.RemoteAddr = "127.0.0.1:1234"
	response := httptest.NewRecorder()
	e.ServeHTTP(response, health)
	if response.Code != 200 || !bytes.Contains(response.Body.Bytes(), []byte(`"version":"dev"`)) {
		t.Fatalf("local health: %d %s", response.Code, response.Body.String())
	}
	if got := call("GET", "/api/health", nil, nil, "").Code; got != 404 {
		t.Fatalf("remote health exposed: %d", got)
	}
	var before struct {
		Layout   Layout `json:"layout"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(call("GET", "/api/layout", nil, cookie, "").Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}
	initial, _ := os.ReadFile(path)
	invalid := before.Layout
	invalid.Widgets = append([]Widget(nil), before.Layout.Widgets...)
	invalid.Widgets[3].X = 0
	if got := call("PUT", "/api/layout", map[string]any{"layout": invalid, "revision": before.Revision}, cookie, "http://dashboard.local").Code; got != 400 {
		t.Fatalf("overlap accepted: %d", got)
	}
	untouched, _ := os.ReadFile(path)
	if !bytes.Equal(initial, untouched) {
		t.Fatal("invalid write changed saved layout")
	}
	next := before.Layout
	next.Widgets = append([]Widget(nil), before.Layout.Widgets...)
	next.Widgets[2].X, next.Widgets[3].X = 6, 0
	next.Widgets[2].Title = "Næste aftaler"
	next.Widgets[2].Lines = []string{"Økonomimøde", "Længere dansk tekst"}
	var saved struct {
		Revision string `json:"revision"`
	}
	result := call("PUT", "/api/layout", map[string]any{"layout": next, "revision": before.Revision}, cookie, "http://dashboard.local")
	if result.Code != 200 {
		t.Fatalf("valid save: %d: %s", result.Code, result.Body.String())
	}
	if err := json.Unmarshal(result.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Revision == before.Revision {
		t.Fatal("revision did not change")
	}
	if got := call("PUT", "/api/layout", map[string]any{"layout": next, "revision": before.Revision}, cookie, "http://dashboard.local").Code; got != 409 {
		t.Fatalf("stale editor overwritten changes: %d", got)
	}
	backup, _ := os.ReadFile(path + ".bak")
	if !bytes.Equal(backup, initial) {
		t.Fatal("last known good layout missing")
	}
	if _, err := loadLayout(path); err != nil {
		t.Fatal("saved layout did not survive readback:", err)
	}
	preview := call("POST", "/api/preview", next, cookie, "http://dashboard.local")
	if preview.Code != 200 {
		t.Fatalf("preview failed: %d: %s", preview.Code, preview.Body.String())
	}
	img, err := png.Decode(preview.Body)
	if err != nil || img.Bounds().Dx() != width {
		t.Fatal("preview is not a 1920px PNG:", err)
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initializeConfig(path); err != nil {
		t.Fatal(err)
	}
	recovered, _ := os.ReadFile(path)
	if !bytes.Equal(recovered, initial) {
		t.Fatal("startup did not restore last known good config")
	}
}
