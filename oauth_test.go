package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

const oauthTestOrigin = "https://dash-t.christianwell.xyz"
const oauthTestRedirect = "https://chatgpt.com/connector_platform_oauth_redirect"

func newOAuthTestEditor(t *testing.T) *editor {
	t.Helper()
	e, _ := newLoginTestEditor(t)
	var err error
	e.oauth, err = newOAuthService(e.path, oauthTestOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func oauthFormRequest(t *testing.T, e *editor, method, path string, values url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if values == nil {
		body = strings.NewReader("")
	} else {
		body = strings.NewReader(values.Encode())
	}
	req := httptest.NewRequest(method, oauthTestOrigin+path, body)
	req.RemoteAddr = "203.0.113.20:1234"
	req.Header.Set("Origin", oauthTestOrigin)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	return response
}

func oauthMCPRequest(t *testing.T, e *editor, token string) *httptest.ResponseRecorder {
	t.Helper()
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	req := httptest.NewRequest(http.MethodPost, oauthTestOrigin+"/mcp", bytes.NewReader(body))
	req.RemoteAddr = "203.0.113.20:1234"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	return response
}

func oauthAuthorizeValues(clientID, challenge string) url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {oauthTestRedirect},
		"state": {"test-state"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"resource": {oauthTestOrigin + "/mcp"}, "scope": {oauthScope},
	}
}

func approveOAuth(t *testing.T, e *editor, values url.Values, cookie *http.Cookie) string {
	t.Helper()
	values = cloneValues(values)
	values.Set("decision", "approve")
	response := oauthFormRequest(t, e, http.MethodPost, "/oauth/authorize", values, cookie)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("approve OAuth: %d %s", response.Code, response.Body.String())
	}
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil || location.Query().Get("state") != "test-state" || location.Query().Get("iss") != oauthTestOrigin || location.Query().Get("code") == "" {
		t.Fatalf("invalid authorization redirect: %s", response.Header().Get("Location"))
	}
	return location.Query().Get("code")
}

func cloneValues(values url.Values) url.Values {
	clone := url.Values{}
	for key, items := range values {
		clone[key] = append([]string(nil), items...)
	}
	return clone
}

func exchangeOAuthCode(t *testing.T, e *editor, code, clientID, verifier string) *httptest.ResponseRecorder {
	t.Helper()
	return oauthFormRequest(t, e, http.MethodPost, "/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID},
		"redirect_uri": {oauthTestRedirect}, "code_verifier": {verifier}, "resource": {oauthTestOrigin + "/mcp"},
	}, nil)
}

func TestOAuthChatGPTFlowProtectsPublicMCP(t *testing.T) {
	e := newOAuthTestEditor(t)
	metadata := loginTestRequest(t, e, http.MethodGet, "/.well-known/oauth-protected-resource/mcp", nil, nil)
	var resource struct {
		Resource    string   `json:"resource"`
		AuthServers []string `json:"authorization_servers"`
	}
	if err := json.Unmarshal(metadata.Body.Bytes(), &resource); err != nil || resource.Resource != oauthTestOrigin+"/mcp" || len(resource.AuthServers) != 1 || resource.AuthServers[0] != oauthTestOrigin {
		t.Fatalf("protected resource metadata: %d %s", metadata.Code, metadata.Body.String())
	}
	serverMetadata := loginTestRequest(t, e, http.MethodGet, "/.well-known/oauth-authorization-server", nil, nil)
	if serverMetadata.Code != http.StatusOK || !strings.Contains(serverMetadata.Body.String(), `"code_challenge_methods_supported":["S256"]`) {
		t.Fatalf("authorization metadata: %d %s", serverMetadata.Code, serverMetadata.Body.String())
	}
	challenge := oauthMCPRequest(t, e, "")
	if challenge.Code != http.StatusUnauthorized || !strings.Contains(challenge.Header().Get("WWW-Authenticate"), "resource_metadata="+`"`+oauthTestOrigin) {
		t.Fatalf("missing MCP challenge: %d %s", challenge.Code, challenge.Header().Get("WWW-Authenticate"))
	}
	invalid := loginTestRequest(t, e, http.MethodPost, "/oauth/register", map[string]any{"client_name": "Bad", "redirect_uris": []string{"https://attacker.example/callback"}, "token_endpoint_auth_method": "none"}, nil)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("attacker redirect accepted: %d", invalid.Code)
	}
	registered := loginTestRequest(t, e, http.MethodPost, "/oauth/register", map[string]any{
		"client_name": "ChatGPT", "redirect_uris": []string{oauthTestRedirect}, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	}, nil)
	if registered.Code != http.StatusCreated {
		t.Fatalf("DCR failed: %d %s", registered.Code, registered.Body.String())
	}
	var registration struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(registered.Body.Bytes(), &registration); err != nil || registration.ClientID == "" {
		t.Fatal("missing OAuth client ID")
	}
	if info, err := os.Stat(e.oauth.path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("client registration not private: %v %v", info, err)
	}
	reloaded, err := newOAuthService(e.path, oauthTestOrigin)
	if err != nil || reloaded.clients[registration.ClientID].Name != "ChatGPT" {
		t.Fatalf("client did not persist: %+v, %v", reloaded, err)
	}
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	sum := sha256.Sum256([]byte(verifier))
	challengeText := base64.RawURLEncoding.EncodeToString(sum[:])
	authorizeValues := oauthAuthorizeValues(registration.ClientID, challengeText)
	unauthenticated := oauthFormRequest(t, e, http.MethodGet, "/oauth/authorize?"+authorizeValues.Encode(), nil, nil)
	if unauthenticated.Code != http.StatusSeeOther || !strings.HasPrefix(unauthenticated.Header().Get("Location"), "/login?next=") {
		t.Fatalf("OAuth did not require HTML login: %d %s", unauthenticated.Code, unauthenticated.Header().Get("Location"))
	}
	login := loginTestRequest(t, e, http.MethodPost, "/api/login", map[string]string{"username": "christian", "password": "correct horse battery"}, nil)
	cookie := login.Result().Cookies()[0]
	consent := oauthFormRequest(t, e, http.MethodGet, "/oauth/authorize?"+authorizeValues.Encode(), nil, cookie)
	if consent.Code != http.StatusOK || !strings.Contains(consent.Body.String(), "Giv ChatGPT adgang?") {
		t.Fatalf("consent missing: %d %s", consent.Code, consent.Body.String())
	}
	denyValues := cloneValues(authorizeValues)
	denyValues.Set("decision", "deny")
	denied := oauthFormRequest(t, e, http.MethodPost, "/oauth/authorize", denyValues, cookie)
	if !strings.Contains(denied.Header().Get("Location"), "error=access_denied") {
		t.Fatalf("deny did not return access_denied: %s", denied.Header().Get("Location"))
	}
	code := approveOAuth(t, e, authorizeValues, cookie)
	if wrong := exchangeOAuthCode(t, e, code, registration.ClientID, strings.Repeat("x", 60)); wrong.Code != http.StatusBadRequest {
		t.Fatalf("wrong PKCE verifier accepted: %d", wrong.Code)
	}
	code = approveOAuth(t, e, authorizeValues, cookie)
	tokenResponse := exchangeOAuthCode(t, e, code, registration.ClientID, verifier)
	if tokenResponse.Code != http.StatusOK {
		t.Fatalf("token exchange failed: %d %s", tokenResponse.Code, tokenResponse.Body.String())
	}
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		Type         string `json:"token_type"`
		Resource     string `json:"resource"`
	}
	if err := json.Unmarshal(tokenResponse.Body.Bytes(), &token); err != nil || token.AccessToken == "" || token.RefreshToken == "" || token.Type != "Bearer" || token.Resource != oauthTestOrigin+"/mcp" {
		t.Fatal("invalid token response")
	}
	if replay := exchangeOAuthCode(t, e, code, registration.ClientID, verifier); replay.Code != http.StatusBadRequest {
		t.Fatalf("authorization code replay accepted: %d", replay.Code)
	}
	if response := oauthMCPRequest(t, e, token.AccessToken); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "dashboard_add_box") {
		t.Fatalf("valid OAuth token rejected: %d %s", response.Code, response.Body.String())
	}
	refreshValues := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token.RefreshToken}, "client_id": {registration.ClientID}, "resource": {oauthTestOrigin + "/mcp"}}
	refreshed := oauthFormRequest(t, e, http.MethodPost, "/oauth/token", refreshValues, nil)
	var refreshedToken struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(refreshed.Body.Bytes(), &refreshedToken); err != nil || refreshedToken.AccessToken == "" || refreshedToken.RefreshToken == "" {
		t.Fatalf("refresh failed: %d %s", refreshed.Code, refreshed.Body.String())
	}
	if replay := oauthFormRequest(t, e, http.MethodPost, "/oauth/token", refreshValues, nil); replay.Code != http.StatusBadRequest {
		t.Fatalf("refresh token replay accepted: %d", replay.Code)
	}
	if response := oauthMCPRequest(t, e, refreshedToken.AccessToken); response.Code != http.StatusOK {
		t.Fatalf("refreshed access token rejected: %d", response.Code)
	}
	token.AccessToken = refreshedToken.AccessToken
	e.oauth.mu.Lock()
	e.oauth.tokens["other-resource"] = oauthAccessToken{ClientID: registration.ClientID, Resource: "https://other.example/mcp", ExpiresAt: time.Now().Add(time.Hour)}
	e.oauth.mu.Unlock()
	if response := oauthMCPRequest(t, e, "other-resource"); response.Code != http.StatusUnauthorized {
		t.Fatalf("token for another resource accepted: %d", response.Code)
	}
	e.oauth.mu.Lock()
	entry := e.oauth.tokens[oauthTokenHash(token.AccessToken)]
	entry.ExpiresAt = time.Now().Add(-time.Hour)
	e.oauth.tokens[oauthTokenHash(token.AccessToken)] = entry
	e.oauth.mu.Unlock()
	if response := oauthMCPRequest(t, e, token.AccessToken); response.Code != http.StatusUnauthorized {
		t.Fatalf("expired token accepted: %d", response.Code)
	}
}

func TestOAuthLoginNextIsSameOrigin(t *testing.T) {
	if got := oauthLoginNext("https://attacker.example/oauth/authorize?x=1"); got != "" {
		t.Fatal("external login redirect accepted")
	}
	if got := oauthLoginNext("//attacker.example/oauth/authorize?x=1"); got != "" {
		t.Fatal("protocol-relative login redirect accepted")
	}
	if got := oauthLoginNext("/oauth/authorize?client_id=test"); got == "" {
		t.Fatal("valid OAuth continuation rejected")
	}
}
