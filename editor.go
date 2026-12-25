package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/* config/demo.json
var editorFiles embed.FS

type editor struct {
	path      string
	location  *time.Location
	dc        *dcService
	weather   *weatherService
	spotify   *spotifyService
	calendar  *calendarService
	system    *systemService
	hackatime *hackatimeService
	usage     *aiUsageService
	codex     *codexService
	tv        *tvService
	updates   *updater
	login     *loginService
	oauth     *oauthService
	link      *tvLink
	code      string
	mu        sync.Mutex
	sessions  map[string]bool
	previewMu sync.Mutex
	preview   *painter
}

func randomCode() (string, error) {
	data := make([]byte, 24)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}

func newEditor(path string, location *time.Location, weather *weatherService, spotify *spotifyService, calendar *calendarService, system *systemService, updates *updater) (*editor, error) {
	code, err := randomCode()
	if err != nil {
		return nil, err
	}
	preview, err := newPainter()
	if err != nil {
		return nil, err
	}
	return &editor{path: path, location: location, weather: weather, spotify: spotify, calendar: calendar, system: system, updates: updates, code: code, sessions: map[string]bool{}, preview: preview}, nil
}

func (e *editor) close() { e.preview.close() }

func revision(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

var errLayoutConflict = errors.New("layout er ændret et andet sted. Genindlæs før du gemmer.")

func (e *editor) layoutSnapshot() (Layout, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.layoutSnapshotLocked()
}

func (e *editor) layoutSnapshotLocked() (Layout, string, error) {
	data, err := os.ReadFile(e.path)
	if err != nil {
		return Layout{}, "", err
	}
	layout, err := decodeLayout(data)
	return layout, revision(data), err
}

func (e *editor) replaceLayout(layout Layout, expectedRevision string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.saveLayoutLocked(layout, expectedRevision)
}

func (e *editor) updateLayout(mutator func(*Layout) error) (Layout, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	layout, currentRevision, err := e.layoutSnapshotLocked()
	if err != nil {
		return Layout{}, "", err
	}
	if err := mutator(&layout); err != nil {
		return Layout{}, "", err
	}
	nextRevision, err := e.saveLayoutLocked(layout, currentRevision)
	return layout, nextRevision, err
}

func (e *editor) saveLayoutLocked(layout Layout, expectedRevision string) (string, error) {
	if err := layout.validate(); err != nil {
		return "", err
	}
	current, err := os.ReadFile(e.path)
	if err != nil {
		return "", err
	}
	if expectedRevision != revision(current) {
		return "", errLayoutConflict
	}
	next, err := json.MarshalIndent(layout, "", "  ")
	if err != nil {
		return "", err
	}
	next = append(next, '\n')
	if err := atomicFile(e.path+".bak", current); err != nil {
		return "", err
	}
	if err := atomicFile(e.path, next); err != nil {
		return "", err
	}
	return revision(next), nil
}

func atomicFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".dashboardos-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err := temp.Chmod(0600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func initializeConfig(path string) error {
	_, invalid := loadLayout(path)
	if invalid == nil {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		if _, backupErr := loadLayout(path + ".bak"); backupErr != nil {
			return fmt.Errorf("invalid config and backup: %w", invalid)
		}
		data, readErr := os.ReadFile(path + ".bak")
		if readErr != nil {
			return readErr
		}
		return atomicFile(path, data)
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := loadLayout(path + ".bak"); err == nil {
		data, readErr := os.ReadFile(path + ".bak")
		if readErr != nil {
			return readErr
		}
		return atomicFile(path, data)
	}
	data, err := editorFiles.ReadFile("config/demo.json")
	if err != nil {
		return err
	}
	return atomicFile(path, data)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func apiError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeRequest(r *http.Request, value any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("forventede JSON")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil {
		return err
	}
	if len(data) > 65536 {
		return errors.New("for stor anmodning")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("ekstra JSON")
	}
	return nil
}

func (e *editor) authenticated(r *http.Request) bool {
	cookie, err := r.Cookie("dashboard_session")
	if err != nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessions[cookie.Value]
}

func spotifyRedirect(r *http.Request) (string, bool) {
	host, portText, err := net.SplitHostPort(r.Host)
	remote, _, remoteErr := net.SplitHostPort(r.RemoteAddr)
	port, portErr := strconv.Atoi(portText)
	if r.TLS != nil || err != nil || remoteErr != nil || portErr != nil || port < 1 || port > 65535 || !net.ParseIP(host).IsLoopback() || !net.ParseIP(remote).IsLoopback() {
		return "", false
	}
	return "http://" + r.Host + "/api/spotify/callback", true
}

type credentialIntegration interface {
	configured() bool
	connect(context.Context, string) error
	disconnect() error
}

func serveCredentialIntegration(w http.ResponseWriter, r *http.Request, service credentialIntegration, snapshot func() any, name string) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{"configured": service.configured(), "data": snapshot()})
	case http.MethodPut:
		var input struct {
			Token string `json:"token"`
		}
		if err := decodeRequest(r, &input); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if err := service.connect(r.Context(), input.Token); err != nil {
			apiError(w, 400, name+" kunne ikke forbindes. Kontrollér nøglen og prøv igen.")
			return
		}
		writeJSON(w, 200, map[string]any{"configured": true, "data": snapshot()})
	case http.MethodDelete:
		if err := service.disconnect(); err != nil {
			apiError(w, 500, name+" kunne ikke afbrydes")
			return
		}
		writeJSON(w, 200, map[string]bool{"disconnected": true})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (e *editor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if e.login != nil {
		w.Header().Set("X-DashboardOS-HTML-Login", "true")
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	if r.URL.Path == "/api/health" && r.Method == http.MethodGet {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			writeJSON(w, 200, map[string]string{"version": buildVersion})
			return
		}
		http.NotFound(w, r)
		return
	}
	if e.oauth != nil && r.URL.Path == "/.well-known/oauth-authorization-server" {
		e.oauth.serveMetadata(w, r, true)
		return
	}
	if e.oauth != nil && (r.URL.Path == "/.well-known/oauth-protected-resource" || r.URL.Path == "/.well-known/oauth-protected-resource/mcp") {
		e.oauth.serveMetadata(w, r, false)
		return
	}
	if r.URL.Path == "/mcp" {
		if e.oauth != nil && !e.oauth.authorizedMCP(r) {
			e.oauth.challenge(w)
			return
		}
		if e.link != nil {
			e.link.ServeHTTP(w, r)
			return
		}
		e.serveMCP(w, r)
		return
	}
	if e.link == nil && r.URL.Path == "/api/spotify/callback" && r.Method == http.MethodGet && e.spotify != nil {
		if _, local := spotifyRedirect(r); !local {
			http.NotFound(w, r)
			return
		}
		if err := e.spotify.finish(r.Context(), r.URL.Query().Get("state"), r.URL.Query().Get("code")); err != nil {
			http.Error(w, "Spotify kunne ikke forbindes. Prøv igen i editoren.", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodGet {
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			apiError(w, http.StatusForbidden, "forkert oprindelse")
			return
		}
	}
	if e.oauth != nil {
		switch r.URL.Path {
		case "/oauth/register":
			e.oauth.register(w, r)
			return
		case "/oauth/token":
			e.oauth.token(w, r)
			return
		case "/oauth/authorize":
			e.oauth.authorize(e, w, r)
			return
		}
	}
	if e.login != nil && r.URL.Path == "/api/login" {
		e.handleLogin(w, r)
		return
	}
	if r.URL.Path == "/login" {
		if e.login == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if e.authenticated(r) {
			next := oauthLoginNext(r.URL.Query().Get("next"))
			if next == "" {
				next = "/"
			}
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		data, _ := editorFiles.ReadFile("web/login.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(data)
		return
	}
	if r.URL.Path == "/login.js" {
		if e.login == nil {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, _ := editorFiles.ReadFile("web/login.js")
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(data)
		return
	}
	if r.URL.Path == "/" && e.login != nil && !e.authenticated(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/app.js" || r.URL.Path == "/style.css" {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/app.js" && e.login != nil && !e.authenticated(r) {
			apiError(w, http.StatusUnauthorized, "login kræves")
			return
		}
		path, contentType := "web/index.html", "text/html; charset=utf-8"
		if r.URL.Path == "/app.js" {
			path, contentType = "web/app.js", "text/javascript; charset=utf-8"
		}
		if r.URL.Path == "/style.css" {
			path, contentType = "web/style.css", "text/css; charset=utf-8"
		}
		data, _ := editorFiles.ReadFile(path)
		w.Header().Set("Content-Type", contentType)
		w.Write(data)
		return
	}
	if e.login != nil && r.URL.Path == "/api/pair" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/api/pair" && r.Method == http.MethodPost {
		var input struct {
			Code string `json:"code"`
		}
		if err := decodeRequest(r, &input); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if subtle.ConstantTimeCompare([]byte(input.Code), []byte(e.code)) != 1 {
			apiError(w, http.StatusUnauthorized, "forkert parringskode")
			return
		}
		session, err := e.createSession()
		if err != nil {
			apiError(w, 500, "kunne ikke oprette session")
			return
		}
		http.SetCookie(w, e.sessionCookie(r, session))
		writeJSON(w, 200, map[string]bool{"paired": true})
		return
	}
	if !e.authenticated(r) {
		if e.login != nil {
			apiError(w, http.StatusUnauthorized, "login kræves")
		} else {
			apiError(w, http.StatusUnauthorized, "parring kræves")
		}
		return
	}
	if e.link != nil && r.URL.Path != "/api/logout" {
		e.link.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/logout":
		if e.login == nil {
			http.NotFound(w, r)
			return
		}
		e.handleLogout(w, r)
	case "/api/pair/end":
		remote, _, remoteErr := net.SplitHostPort(r.RemoteAddr)
		if e.login != nil || r.Method != http.MethodPost || remoteErr != nil || net.ParseIP(remote) == nil || !net.ParseIP(remote).IsLoopback() {
			http.NotFound(w, r)
			return
		}
		e.handleLogout(w, r)
	case "/api/calendar":
		if e.calendar == nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			events, status := e.calendar.snapshot(time.Now().In(e.location))
			writeJSON(w, 200, map[string]any{"status": status, "events": events, "feedCount": e.calendar.feedCount()})
		case http.MethodPut, http.MethodPost:
			var input struct {
				URL string `json:"url"`
			}
			if err := decodeRequest(r, &input); err != nil {
				apiError(w, 400, err.Error())
				return
			}
			if err := e.calendar.connect(r.Context(), input.URL); err != nil {
				apiError(w, 400, "kalenderen kunne ikke hentes. Kontrollér den private iCal-adresse.")
				return
			}
			writeJSON(w, 200, map[string]string{"status": "live"})
		case http.MethodDelete:
			if err := e.calendar.disconnect(); err != nil {
				apiError(w, 500, "kunne ikke afbryde kalenderen")
				return
			}
			writeJSON(w, 200, map[string]bool{"disconnected": true})
		default:
			http.Error(w, "method not allowed", 405)
		}
	case "/api/spotify":
		if e.spotify == nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			track, status := e.spotify.snapshot()
			_, local := spotifyRedirect(r)
			writeJSON(w, 200, map[string]any{"configured": e.spotify.currentClientID() != "", "editable": !e.spotify.clientIDLocked, "status": status, "track": track, "local": local})
		case http.MethodPut:
			var input struct {
				ClientID string `json:"clientId"`
			}
			if err := decodeRequest(r, &input); err != nil {
				apiError(w, 400, err.Error())
				return
			}
			if err := e.spotify.setClientID(input.ClientID); err != nil {
				apiError(w, 400, "klient-ID’et kunne ikke gemmes. Kontrollér det og prøv igen.")
				return
			}
			writeJSON(w, 200, map[string]bool{"configured": true})
		case http.MethodPost:
			redirect, local := spotifyRedirect(r)
			if !local || e.spotify.currentClientID() == "" {
				apiError(w, 403, "Spotify kræver editoren på 127.0.0.1 og et klient-ID")
				return
			}
			link, err := e.spotify.start(redirect)
			if err != nil {
				apiError(w, 500, "kunne ikke starte Spotify")
				return
			}
			writeJSON(w, 200, map[string]string{"url": link})
		case http.MethodDelete:
			if err := e.spotify.disconnect(); err != nil {
				apiError(w, 500, "kunne ikke afbryde Spotify")
				return
			}
			writeJSON(w, 200, map[string]bool{"disconnected": true})
		default:
			http.Error(w, "method not allowed", 405)
		}
	case "/api/hackatime":
		if e.hackatime == nil {
			http.NotFound(w, r)
			return
		}
		serveCredentialIntegration(w, r, e.hackatime, func() any { return e.hackatime.snapshot() }, "Hackatime")
	case "/api/ai-usage":
		if e.usage == nil {
			http.NotFound(w, r)
			return
		}
		serveCredentialIntegration(w, r, e.usage, func() any { return e.usage.snapshot() }, "AI Gateway")
	case "/api/codex":
		if e.codex == nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, e.codex.snapshot())
		case http.MethodPut:
			remote, _, err := net.SplitHostPort(r.RemoteAddr)
			host, _, hostErr := net.SplitHostPort(r.Host)
			if err != nil || hostErr != nil || net.ParseIP(remote) == nil || !net.ParseIP(remote).IsLoopback() || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
				http.NotFound(w, r)
				return
			}
			var reading codexReading
			if err := decodeRequest(r, &reading); err != nil || e.codex.update(reading) != nil {
				apiError(w, 400, "ugyldige Codex-tal")
				return
			}
			writeJSON(w, 200, e.codex.snapshot())
		default:
			http.Error(w, "method not allowed", 405)
		}
	case "/api/tv":
		if e.tv == nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, e.tv.status(time.Now().In(e.location)))
		case http.MethodPut:
			var input struct {
				Enabled   bool   `json:"enabled"`
				OnTime    string `json:"onTime"`
				OffTime   string `json:"offTime"`
				KeepAwake bool   `json:"keepAwake"`
			}
			if err := decodeRequest(r, &input); err != nil {
				apiError(w, 400, err.Error())
				return
			}
			schedule := tvSchedule{Enabled: input.Enabled, OnTime: input.OnTime, OffTime: input.OffTime, KeepAwake: input.KeepAwake}
			if err := e.tv.updateSchedule(schedule); err != nil {
				apiError(w, 400, "TV-planen kunne ikke gemmes. Kontrollér tiderne og CEC-forbindelsen.")
				return
			}
			writeJSON(w, 200, e.tv.status(time.Now().In(e.location)))
		case http.MethodPost:
			var input struct {
				Action string `json:"action"`
			}
			if err := decodeRequest(r, &input); err != nil {
				apiError(w, 400, err.Error())
				return
			}
			var err error
			switch input.Action {
			case "on", "off":
				err = e.tv.manual(input.Action)
			case "pause":
				err = e.tv.pauseUntil(time.Now().In(e.location).Add(12 * time.Hour))
			case "resume":
				err = e.tv.pauseUntil(time.Time{})
			default:
				err = errors.New("unknown TV action")
			}
			if err != nil {
				apiError(w, 400, "TV-handlingen kunne ikke udføres. Kontrollér CEC-forbindelsen.")
				return
			}
			writeJSON(w, 200, e.tv.status(time.Now().In(e.location)))
		default:
			http.Error(w, "method not allowed", 405)
		}
	case "/api/updates":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, e.updates.status(r.Context(), runtime.GOARCH))
		case http.MethodPost:
			if !e.updates.managed || len(e.updates.key) == 0 {
				apiError(w, http.StatusForbidden, "opdateringer kræver en installeret og signeret Pi-udgave")
				return
			}
			tag, err := e.updates.stage(r.Context(), runtime.GOARCH)
			if err != nil {
				apiError(w, 400, "udgivelsen kunne ikke verificeres eller hentes")
				return
			}
			writeJSON(w, 200, map[string]string{"version": tag, "status": "staged"})
			if flush, ok := w.(http.Flusher); ok {
				flush.Flush()
			}
			time.AfterFunc(time.Second, func() {
				if err := e.updates.activate(tag); err != nil {
					log.Printf("could not activate staged update: %v", err)
				}
			})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "/api/weather/locations":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		locations, err := e.weather.search(r.Context(), r.URL.Query().Get("query"))
		if err != nil {
			apiError(w, 400, "kunne ikke finde steder. Prøv igen om lidt.")
			return
		}
		writeJSON(w, 200, locations)
	case "/api/weather":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		layout, err := loadLayout(e.path)
		if err != nil {
			apiError(w, 500, "kunne ikke læse layout")
			return
		}
		for _, widget := range layout.Widgets {
			if widget.Weather != nil {
				reading, status := e.weather.state(widget.Weather)
				writeJSON(w, 200, map[string]any{"status": status, "reading": reading})
				return
			}
		}
		writeJSON(w, 200, map[string]any{"status": "demo"})
	case "/api/layout":
		switch r.Method {
		case http.MethodGet:
			layout, currentRevision, err := e.layoutSnapshot()
			if err != nil {
				apiError(w, 500, "kunne ikke læse layout")
				return
			}
			writeJSON(w, 200, map[string]any{"layout": layout, "revision": currentRevision, "htmlLogin": e.login != nil, "registry": widgetTypes, "now": time.Now().Unix()})
		case http.MethodPut:
			var input struct {
				Layout   Layout `json:"layout"`
				Revision string `json:"revision"`
			}
			if err := decodeRequest(r, &input); err != nil {
				apiError(w, 400, err.Error())
				return
			}
			if err := input.Layout.validate(); err != nil {
				apiError(w, 400, err.Error())
				return
			}
			nextRevision, err := e.replaceLayout(input.Layout, input.Revision)
			if errors.Is(err, errLayoutConflict) {
				apiError(w, http.StatusConflict, errLayoutConflict.Error())
				return
			}
			if err != nil {
				apiError(w, 500, "kunne ikke gemme layout")
				return
			}
			writeJSON(w, 200, map[string]any{"layout": input.Layout, "revision": nextRevision})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	case "/api/default":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", 405)
			return
		}
		data, _ := editorFiles.ReadFile("config/demo.json")
		layout, _ := decodeLayout(data)
		writeJSON(w, 200, layout)
	case "/api/preview":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		var layout Layout
		if err := decodeRequest(r, &layout); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		if err := layout.validate(); err != nil {
			apiError(w, 400, err.Error())
			return
		}
		e.previewMu.Lock()
		defer e.previewMu.Unlock()
		e.preview.renderWithServices(layout, time.Now().In(e.location), renderServices{dc: e.dc, weather: e.weather, spotify: e.spotify, calendar: e.calendar, system: e.system, hackatime: e.hackatime, usage: e.usage, codex: e.codex})
		w.Header().Set("Content-Type", "image/png")
		if err := png.Encode(w, e.preview.img); err != nil {
			return
		}
	default:
		http.NotFound(w, r)
	}
}
