package main

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestLinkedEditor(t *testing.T) {
	tv, public := newMCPTestEditor(t), newOAuthTestEditor(t)
	dir := t.TempDir()
	listener, err := net.Listen("unix", filepath.Join(dir, "tv.sock"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: tv}
	go server.Serve(listener)
	defer server.Close()
	public.link = newTVLink(dir)
	defer public.link.transport.CloseIdleConnections()
	login := loginTestRequest(t, public, "POST", "/api/login", map[string]string{"username": "christian", "password": "correct horse battery"}, nil)
	cookie := login.Result().Cookies()[0]
	if got := loginTestRequest(t, public, "GET", "/api/layout", nil, cookie); got.Code != 503 {
		t.Fatal("fell back to local layout")
	}
	token, err := tv.createSession()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(public.link.session, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	if got := loginTestRequest(t, public, "GET", "/api/layout", nil, nil); got.Code != 401 {
		t.Fatal("missing login gate")
	}
	if got := oauthMCPRequest(t, public, ""); got.Code != 401 {
		t.Fatal("missing OAuth gate")
	}
	if got := loginTestRequest(t, public, "PUT", "/api/codex", map[string]string{}, cookie); got.Code != 404 {
		t.Fatal("exposed loopback writes")
	}
	l, rev, err := tv.layoutSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	l.Widgets[3].Title = "On TV"
	body := map[string]any{"layout": l, "revision": rev}
	for _, want := range []int{200, 409} {
		got := loginTestRequest(t, public, "PUT", "/api/layout", body, cookie)
		if got.Code != want || len(got.Result().Cookies()) != 0 {
			t.Fatalf("save: %d, want %d", got.Code, want)
		}
	}
	after, _, err := tv.layoutSnapshot()
	if err != nil || after.Widgets[3].Title != "On TV" {
		t.Fatal("save did not reach TV")
	}
	local, _, err := public.layoutSnapshot()
	if err != nil || local.Widgets[3].Title == "On TV" {
		t.Fatal("changed local copy")
	}
}
