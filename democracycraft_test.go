package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDCReadings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/maps/reveille/live/players.json":
			fmt.Fprint(w, `{"players":[{"name":"private"},{}]}`)
		case "/maps/hamilton/live/players.json":
			fmt.Fprint(w, `{"players":[]}`)
		case "/maps/wilderness/live/players.json":
			fmt.Fprint(w, `{"players":[{}]}`)
		case "/v1/activity":
			fmt.Fprint(w, `{"events":[{"eventTime":"2026-12-25T23:02:12Z","eventType":"RENT","worldGuardRegionId":"abc","price":0,"tenant":{"name":"private"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "test.json")
	s := newDCService(path)
	s.ctx = context.Background()
	s.client.Transport = calendarTestTransport(server)
	s.refresh("dcmap")
	s.refresh("dcrealty")
	if data, state := s.snapshot("dcmap", time.Now()); state != "LIVE" || data.Counts != [3]int{2, 0, 1} {
		t.Fatalf("%s %+v", state, data)
	}
	if data, state := s.snapshot("dcrealty", time.Now()); state != "LIVE" || len(data.Events) != 1 || data.Events[0].Price == nil || *data.Events[0].Price != 0 {
		t.Fatalf("%s %+v", state, data)
	}
	for _, key := range []string{"dcmap", "dcrealty"} {
		raw, err := os.ReadFile(path + ".dc-" + key + ".json")
		if err != nil || strings.Contains(string(raw), "private") {
			t.Fatalf("invalid cache for %s: %v", key, err)
		}
	}
	server.Close()
	s.refresh("dcmap")
	for _, svc := range []*dcService{s, newDCService(path)} {
		if data, state := svc.snapshot("dcmap", time.Now()); state != "FORÆLDET" || data.Counts != [3]int{2, 0, 1} {
			t.Fatalf("lost cached counts: %s %+v", state, data)
		}
	}
}
