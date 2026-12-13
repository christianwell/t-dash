package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func newLoginTestEditor(t *testing.T) (*editor, string) {
	t.Helper()
	e := newMCPTestEditor(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "login")
	if err := os.WriteFile(path, []byte("christian:"+string(hash)), 0600); err != nil {
		t.Fatal(err)
	}
	e.login, err = loadLoginService(path)
	if err != nil {
		t.Fatal(err)
	}
	return e, path
}

func loginTestRequest(t *testing.T, e *editor, method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, "https://dash-t.christianwell.xyz"+path, bytes.NewReader(data))
	req.Header.Set("Origin", "https://dash-t.christianwell.xyz")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	return response
}

func TestHTMLLoginProtectsEditorAndCreatesSecureSession(t *testing.T) {
	e, _ := newLoginTestEditor(t)
	root := loginTestRequest(t, e, http.MethodGet, "/", nil, nil)
	if root.Code != http.StatusSeeOther || root.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated editor: %d %s", root.Code, root.Header().Get("Location"))
	}
	page := loginTestRequest(t, e, http.MethodGet, "/login", nil, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Din skærm. Dit login.") {
		t.Fatalf("HTML login missing: %d %s", page.Code, page.Body.String())
	}
	if got := loginTestRequest(t, e, http.MethodPost, "/api/pair", map[string]string{"code": e.code}, nil).Code; got != http.StatusNotFound {
		t.Fatalf("pairing bypassed HTML login: %d", got)
	}
	wrong := loginTestRequest(t, e, http.MethodPost, "/api/login", map[string]string{"username": "christian", "password": "wrong"}, nil)
	if wrong.Code != http.StatusUnauthorized || len(wrong.Result().Cookies()) != 0 {
		t.Fatalf("wrong password accepted: %d", wrong.Code)
	}
	login := loginTestRequest(t, e, http.MethodPost, "/api/login", map[string]string{"username": "christian", "password": "correct horse battery"}, nil)
	if login.Code != http.StatusOK || len(login.Result().Cookies()) != 1 {
		t.Fatalf("login failed: %d %s", login.Code, login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie not protected: %+v", cookie)
	}
	if got := loginTestRequest(t, e, http.MethodGet, "/", nil, cookie).Code; got != http.StatusOK {
		t.Fatalf("authenticated editor: %d", got)
	}
	if got := loginTestRequest(t, e, http.MethodGet, "/api/layout", nil, cookie).Code; got != http.StatusOK {
		t.Fatalf("authenticated layout: %d", got)
	}
	logout := loginTestRequest(t, e, http.MethodPost, "/api/logout", map[string]any{}, cookie)
	if logout.Code != http.StatusOK || logout.Result().Cookies()[0].MaxAge != -1 {
		t.Fatalf("logout failed: %d", logout.Code)
	}
	if got := loginTestRequest(t, e, http.MethodGet, "/api/layout", nil, cookie).Code; got != http.StatusUnauthorized {
		t.Fatalf("logout retained session: %d", got)
	}
}

func TestHTMLLoginRateLimitAndFilePermissions(t *testing.T) {
	e, path := newLoginTestEditor(t)
	for attempt := 0; attempt < 5; attempt++ {
		loginTestRequest(t, e, http.MethodPost, "/api/login", map[string]string{"username": "christian", "password": "wrong"}, nil)
	}
	blocked := loginTestRequest(t, e, http.MethodPost, "/api/login", map[string]string{"username": "christian", "password": "correct horse battery"}, nil)
	if blocked.Code != http.StatusTooManyRequests || blocked.Header().Get("Retry-After") == "" {
		t.Fatalf("login attempts not throttled: %d", blocked.Code)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLoginService(path); err == nil {
		t.Fatal("world-readable login file was accepted")
	}
}
