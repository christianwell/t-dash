package main

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type loginService struct {
	username     string
	hash         []byte
	mu           sync.Mutex
	failures     int
	blockedUntil time.Time
}

func loadLoginService(path string) (*loginService, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("loginfilen skal være en almindelig fil med tilladelserne 0600")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	username, hash, found := strings.Cut(strings.TrimSpace(string(data)), ":")
	if !found || username == "" || strings.ContainsAny(username, "\r\n\x00") || len(username) > 64 || len(hash) < 20 {
		return nil, errors.New("loginfilen skal indeholde brugernavn:bcrypt-hash")
	}
	if strings.HasPrefix(hash, "$2y$") || strings.HasPrefix(hash, "$2b$") {
		hash = "$2a$" + hash[4:]
	}
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return nil, errors.New("loginfilen har et ugyldigt bcrypt-hash")
	}
	return &loginService{username: username, hash: []byte(hash)}, nil
}

func (s *loginService) authenticate(username, password string) (bool, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wait := time.Until(s.blockedUntil); wait > 0 {
		return false, wait
	}
	usernameMatches := subtle.ConstantTimeCompare([]byte(username), []byte(s.username)) == 1
	passwordMatches := bcrypt.CompareHashAndPassword(s.hash, []byte(password)) == nil
	if usernameMatches && passwordMatches {
		s.failures = 0
		return true, 0
	}
	s.failures++
	if s.failures >= 5 {
		s.failures = 0
		s.blockedUntil = time.Now().Add(30 * time.Second)
		return false, 30 * time.Second
	}
	return false, 0
}

func oauthLoginNext(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Path != "/oauth/authorize" || parsed.RawQuery == "" || parsed.Fragment != "" {
		return ""
	}
	return raw
}

func (e *editor) createSession() (string, error) {
	session, err := randomCode()
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	e.sessions[session] = true
	e.mu.Unlock()
	return session, nil
}

func (e *editor) sessionCookie(r *http.Request, session string) *http.Cookie {
	return &http.Cookie{Name: "dashboard_session", Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: e.login != nil || r.TLS != nil}
}

func (e *editor) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeRequest(r, &input); err != nil {
		apiError(w, http.StatusBadRequest, "ugyldigt login")
		return
	}
	if len(input.Username) > 64 || len(input.Password) > 256 {
		apiError(w, http.StatusUnauthorized, "forkert brugernavn eller adgangskode")
		return
	}
	authenticated, retry := e.login.authenticate(input.Username, input.Password)
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retry.Seconds())+1)))
		apiError(w, http.StatusTooManyRequests, "for mange forsøg; prøv igen om lidt")
		return
	}
	if !authenticated {
		apiError(w, http.StatusUnauthorized, "forkert brugernavn eller adgangskode")
		return
	}
	session, err := e.createSession()
	if err != nil {
		apiError(w, http.StatusInternalServerError, "kunne ikke oprette session")
		return
	}
	http.SetCookie(w, e.sessionCookie(r, session))
	writeJSON(w, http.StatusOK, map[string]bool{"signedIn": true})
}

func (e *editor) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if cookie, err := r.Cookie("dashboard_session"); err == nil {
		e.mu.Lock()
		delete(e.sessions, cookie.Value)
		e.mu.Unlock()
	}
	cookie := e.sessionCookie(r, "")
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
	writeJSON(w, http.StatusOK, map[string]bool{"signedOut": true})
}
