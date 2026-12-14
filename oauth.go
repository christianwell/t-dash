package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const oauthScope = "dashboard"

type oauthClient struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	RedirectURIs []string `json:"redirectUris"`
}

type oauthAuthorizationCode struct {
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Resource      string
	ExpiresAt     time.Time
}

type oauthAccessToken struct {
	ClientID  string
	Resource  string
	ExpiresAt time.Time
}

type oauthService struct {
	origin        string
	resource      string
	path          string
	mu            sync.Mutex
	clients       map[string]oauthClient
	codes         map[string]oauthAuthorizationCode
	tokens        map[string]oauthAccessToken
	refreshTokens map[string]oauthAccessToken
}

func newOAuthService(layoutPath, origin string) (*oauthService, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("public-url skal være en HTTPS-adresse uden sti eller forespørgsel")
	}
	s := &oauthService{origin: origin, resource: origin + "/mcp", path: layoutPath + ".oauth-clients.json", clients: map[string]oauthClient{}, codes: map[string]oauthAuthorizationCode{}, tokens: map[string]oauthAccessToken{}, refreshTokens: map[string]oauthAccessToken{}}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var clients []oauthClient
	if err := json.Unmarshal(data, &clients); err != nil {
		return nil, fmt.Errorf("ugyldig OAuth-klientfil: %w", err)
	}
	for _, client := range clients {
		if client.ID == "" || len(client.RedirectURIs) == 0 {
			return nil, errors.New("ugyldig OAuth-klientfil")
		}
		s.clients[client.ID] = client
	}
	return s, nil
}

func (s *oauthService) saveClientsLocked() error {
	clients := make([]oauthClient, 0, len(s.clients))
	for _, client := range s.clients {
		clients = append(clients, client)
	}
	data, err := json.MarshalIndent(clients, "", "  ")
	if err != nil {
		return err
	}
	return atomicFile(s.path, append(data, '\n'))
}

func (s *oauthService) pruneLocked(now time.Time) {
	for code, grant := range s.codes {
		if now.After(grant.ExpiresAt) {
			delete(s.codes, code)
		}
	}
	for token, access := range s.tokens {
		if now.After(access.ExpiresAt) {
			delete(s.tokens, token)
		}
	}
	for token, refresh := range s.refreshTokens {
		if now.After(refresh.ExpiresAt) {
			delete(s.refreshTokens, token)
		}
	}
}

func oauthTokenHash(token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

func (s *oauthService) authorizedMCP(r *http.Request) bool {
	if localMCPRequest(r) {
		return true
	}
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || scheme != "Bearer" || token == "" || strings.Contains(token, " ") {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	access, found := s.tokens[oauthTokenHash(token)]
	if !found || access.Resource != s.resource || time.Now().After(access.ExpiresAt) {
		return false
	}
	return true
}

func (s *oauthService) challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.origin+`/.well-known/oauth-protected-resource/mcp", scope="`+oauthScope+`"`)
	apiError(w, http.StatusUnauthorized, "OAuth access token kræves")
}

func (s *oauthService) serveMetadata(w http.ResponseWriter, r *http.Request, authorizationServer bool) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !authorizationServer {
		writeJSON(w, http.StatusOK, map[string]any{
			"resource": s.resource, "authorization_servers": []string{s.origin},
			"scopes_supported": []string{oauthScope}, "bearer_methods_supported": []string{"header"},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer": s.origin, "authorization_endpoint": s.origin + "/oauth/authorize", "token_endpoint": s.origin + "/oauth/token",
		"registration_endpoint": s.origin + "/oauth/register", "authorization_response_iss_parameter_supported": true,
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported": []string{"none"}, "code_challenge_methods_supported": []string{"S256"},
		"scopes_supported": []string{oauthScope}, "client_id_metadata_document_supported": false,
	})
}

func validChatGPTRedirect(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host != "chatgpt.com" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	return parsed.Path == "/connector_platform_oauth_redirect" || strings.HasPrefix(parsed.Path, "/connector/oauth/") || strings.HasPrefix(parsed.Path, "/oauth/")
}

func decodeOAuthRegistration(r *http.Request, input any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("forventede JSON")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 16385))
	if err != nil || len(data) > 16384 {
		return errors.New("ugyldig klientregistrering")
	}
	return json.Unmarshal(data, input)
}

func oauthRegistrationError(w http.ResponseWriter, code, reason string) {
	log.Printf("OAuth client registration rejected: %s", reason)
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": code, "error_description": reason})
}

func (s *oauthService) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Name          string   `json:"client_name"`
		RedirectURIs  []string `json:"redirect_uris"`
		AuthMethod    string   `json:"token_endpoint_auth_method"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	if err := decodeOAuthRegistration(r, &input); err != nil {
		oauthRegistrationError(w, "invalid_client_metadata", "unsupported metadata")
		return
	}
	if input.AuthMethod != "" && input.AuthMethod != "none" || len(input.RedirectURIs) == 0 || len(input.RedirectURIs) > 4 {
		oauthRegistrationError(w, "invalid_client_metadata", "auth method or redirect count: "+input.AuthMethod)
		return
	}
	for _, grant := range input.GrantTypes {
		if grant != "authorization_code" && grant != "refresh_token" {
			oauthRegistrationError(w, "invalid_client_metadata", "unsupported grant: "+grant)
			return
		}
	}
	for _, response := range input.ResponseTypes {
		if response != "code" {
			oauthRegistrationError(w, "invalid_client_metadata", "unsupported metadata")
			return
		}
	}
	for _, redirect := range input.RedirectURIs {
		if !validChatGPTRedirect(redirect) {
			oauthRegistrationError(w, "invalid_redirect_uri", "redirect not allowed: "+redirect)
			return
		}
	}
	if input.Name == "" {
		input.Name = "ChatGPT"
	}
	if len(input.Name) > 100 || strings.ContainsAny(input.Name, "\r\n\x00") {
		oauthRegistrationError(w, "invalid_client_metadata", "unsupported metadata")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, client := range s.clients {
		if strings.Join(client.RedirectURIs, "\n") == strings.Join(input.RedirectURIs, "\n") {
			writeJSON(w, http.StatusOK, oauthRegistrationResponse(client))
			return
		}
	}
	if len(s.clients) >= 32 {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too_many_clients"})
		return
	}
	id, err := randomCode()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	client := oauthClient{ID: id, Name: input.Name, RedirectURIs: input.RedirectURIs}
	s.clients[id] = client
	if err := s.saveClientsLocked(); err != nil {
		delete(s.clients, id)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	log.Printf("OAuth client registered for ChatGPT")
	writeJSON(w, http.StatusCreated, oauthRegistrationResponse(client))
}

func oauthRegistrationResponse(client oauthClient) map[string]any {
	return map[string]any{
		"client_id": client.ID, "client_name": client.Name, "redirect_uris": client.RedirectURIs,
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none",
	}
}

type oauthAuthorizeInput struct {
	ClientID      string
	RedirectURI   string
	State         string
	CodeChallenge string
	Resource      string
}

func (s *oauthService) authorizeInput(values url.Values) (oauthAuthorizeInput, oauthClient, error) {
	input := oauthAuthorizeInput{ClientID: values.Get("client_id"), RedirectURI: values.Get("redirect_uri"), State: values.Get("state"), CodeChallenge: values.Get("code_challenge"), Resource: values.Get("resource")}
	s.mu.Lock()
	client, found := s.clients[input.ClientID]
	s.mu.Unlock()
	validRedirect := false
	for _, redirect := range client.RedirectURIs {
		if redirect == input.RedirectURI {
			validRedirect = true
		}
	}
	if !found || !validRedirect {
		return input, client, errors.New("invalid_client")
	}
	if values.Get("response_type") != "code" || input.State == "" || len(input.State) > 256 || values.Get("code_challenge_method") != "S256" || len(input.CodeChallenge) < 43 || len(input.CodeChallenge) > 128 || input.Resource != s.resource {
		return input, client, errors.New("invalid_request")
	}
	if scope := values.Get("scope"); scope != "" && scope != oauthScope {
		return input, client, errors.New("invalid_scope")
	}
	return input, client, nil
}

func (s *oauthService) authorize(e *editor, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		if err := r.ParseForm(); err != nil {
			apiError(w, http.StatusBadRequest, "ugyldig godkendelse")
			return
		}
	}
	values := r.URL.Query()
	if r.Method == http.MethodPost {
		values = r.PostForm
	}
	input, client, err := s.authorizeInput(values)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !e.authenticated(r) {
		next := s.origin + "/oauth/authorize?" + r.URL.Query().Encode()
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodPost && values.Get("decision") == "deny" {
		s.redirectAuthorization(w, r, input, url.Values{"error": {"access_denied"}, "state": {input.State}})
		return
	}
	if r.Method == http.MethodGet {
		fields := ""
		for _, name := range []string{"response_type", "client_id", "redirect_uri", "state", "code_challenge", "code_challenge_method", "resource", "scope"} {
			fields += oauthHidden(name, values.Get(name))
		}
		page, _ := editorFiles.ReadFile("web/oauth.html")
		page = []byte(strings.ReplaceAll(string(page), "__CLIENT_NAME__", html.EscapeString(client.Name)))
		page = []byte(strings.ReplaceAll(string(page), "__OAUTH_FIELDS__", fields))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
		return
	}
	code, err := randomCode()
	if err != nil {
		apiError(w, http.StatusInternalServerError, "kunne ikke oprette autorisationskode")
		return
	}
	s.mu.Lock()
	s.pruneLocked(time.Now())
	s.codes[code] = oauthAuthorizationCode{ClientID: input.ClientID, RedirectURI: input.RedirectURI, CodeChallenge: input.CodeChallenge, Resource: input.Resource, ExpiresAt: time.Now().Add(2 * time.Minute)}
	s.mu.Unlock()
	s.redirectAuthorization(w, r, input, url.Values{"code": {code}, "state": {input.State}})
}

func (s *oauthService) redirectAuthorization(w http.ResponseWriter, r *http.Request, input oauthAuthorizeInput, values url.Values) {
	values.Set("iss", s.origin)
	separator := "?"
	if strings.Contains(input.RedirectURI, "?") {
		separator = "&"
	}
	http.Redirect(w, r, input.RedirectURI+separator+values.Encode(), http.StatusSeeOther)
}

func (s *oauthService) writeTokenPair(w http.ResponseWriter, clientID, resource string) {
	access, err := randomCode()
	if err != nil {
		oauthTokenError(w, http.StatusInternalServerError, "server_error")
		return
	}
	refresh, err := randomCode()
	if err != nil {
		oauthTokenError(w, http.StatusInternalServerError, "server_error")
		return
	}
	now := time.Now()
	s.mu.Lock()
	s.pruneLocked(now)
	s.tokens[oauthTokenHash(access)] = oauthAccessToken{ClientID: clientID, Resource: resource, ExpiresAt: now.Add(8 * time.Hour)}
	s.refreshTokens[oauthTokenHash(refresh)] = oauthAccessToken{ClientID: clientID, Resource: resource, ExpiresAt: now.Add(30 * 24 * time.Hour)}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 28800, "scope": oauthScope, "resource": resource})
}

func (s *oauthService) refresh(w http.ResponseWriter, r *http.Request) {
	clientID, token, resource := r.PostForm.Get("client_id"), r.PostForm.Get("refresh_token"), r.PostForm.Get("resource")
	s.mu.Lock()
	grant, found := s.refreshTokens[oauthTokenHash(token)]
	if found {
		delete(s.refreshTokens, oauthTokenHash(token))
	}
	s.mu.Unlock()
	if !found || grant.ClientID != clientID || grant.Resource != resource || resource != s.resource || time.Now().After(grant.ExpiresAt) {
		oauthTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	s.writeTokenPair(w, clientID, resource)
}

func (s *oauthService) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		oauthTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16384)
	if err := r.ParseForm(); err != nil {
		oauthTokenError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if r.PostForm.Get("grant_type") == "refresh_token" {
		s.refresh(w, r)
		return
	}
	if r.PostForm.Get("grant_type") != "authorization_code" {
		oauthTokenError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	code, clientID, verifier, resource := r.PostForm.Get("code"), r.PostForm.Get("client_id"), r.PostForm.Get("code_verifier"), r.PostForm.Get("resource")
	if len(verifier) < 43 || len(verifier) > 128 {
		oauthTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	s.mu.Lock()
	grant, found := s.codes[code]
	delete(s.codes, code)
	s.mu.Unlock()
	challenge := base64.RawURLEncoding.EncodeToString(func() []byte { sum := sha256.Sum256([]byte(verifier)); return sum[:] }())
	if !found || grant.ClientID != clientID || grant.RedirectURI != r.PostForm.Get("redirect_uri") || grant.Resource != resource || resource != s.resource || grant.CodeChallenge != challenge || time.Now().After(grant.ExpiresAt) {
		oauthTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	s.writeTokenPair(w, clientID, resource)
}

func oauthTokenError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func oauthHidden(name, value string) string {
	return `<input type="hidden" name="` + html.EscapeString(name) + `" value="` + html.EscapeString(value) + `">`
}
