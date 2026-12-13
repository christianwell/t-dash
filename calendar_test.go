package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type calendarRoundTripFunc func(*http.Request) (*http.Response, error)

func (f calendarRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func calendarTestTransport(target *httptest.Server) http.RoundTripper {
	return calendarRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		clone := r.Clone(r.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(target.URL, "http://")
		clone.Host = clone.URL.Host
		return http.DefaultTransport.RoundTrip(clone)
	})
}

func calendarFixture() string {
	return strings.Join([]string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"X-WR-TIMEZONE:Europe/Copenhagen",
		"BEGIN:VEVENT",
		"UID:focus",
		"DTSTART;TZID=Europe/Copenhagen:20261213T153000",
		"DTEND;TZID=Europe/Copenhagen:20261213T160000",
		"SUMMARY:Dialogmøde\\, ",
		" del 1",
		"LOCATION:Hjemme",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:holiday",
		"DTSTART;VALUE=DATE:20261214",
		"DTEND;VALUE=DATE:20261216",
		"SUMMARY:Juleafslutning",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:utc",
		"DTSTART:20261213T144500Z",
		"DTEND:20261213T151500Z",
		"SUMMARY:UTC-møde",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:weekly",
		"DTSTART;TZID=Europe/Copenhagen:20261201T090000",
		"DTEND;TZID=Europe/Copenhagen:20261201T100000",
		"RRULE:FREQ=WEEKLY;BYDAY=TU",
		"EXDATE;TZID=Europe/Copenhagen:20270105T090000",
		"SUMMARY:Planlægning",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:weekly",
		"RECURRENCE-ID:20261215T080000Z",
		"DTSTART;TZID=Europe/Copenhagen:20261216T100000",
		"DTEND;TZID=Europe/Copenhagen:20261216T110000",
		"SUMMARY:Flyttet planlægning",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:weekly",
		"RECURRENCE-ID:20261222T080000Z",
		"STATUS:CANCELLED",
		"END:VEVENT",
		"END:VCALENDAR",
		"",
	}, "\r\n")
}

func TestCalendarFetchRecurrenceCacheAndOutage(t *testing.T) {
	requests := 0
	fail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/calendar/ical/christian/private/basic.ics" {
			t.Errorf("wrong calendar path: %s", r.URL.Path)
		}
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		fmt.Fprint(w, calendarFixture())
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newCalendarService(path)
	s.client.Transport = calendarTestTransport(server)
	const feedURL = "https://calendar.google.com/calendar/ical/christian/private/basic.ics"
	location, _ := time.LoadLocation("Europe/Copenhagen")
	now := time.Date(2026, 12, 13, 14, 33, 0, 0, location)
	events, err := s.fetch(context.Background(), feedURL, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store(feedURL, time.Now().UTC(), events); err != nil {
		t.Fatal(err)
	}
	upcoming, status := s.snapshot(now)
	if status != "live" || len(upcoming) != 2 || upcoming[0].Title != "Dialogmøde, del 1" || upcoming[0].Location != "Hjemme" || upcoming[1].Title != "UTC-møde" {
		t.Fatalf("upcoming events: %#v %s", upcoming, status)
	}
	var utcEvent, moved, allDay bool
	for _, event := range events {
		if event.Title == "Juleafslutning" {
			allDay = event.AllDay && event.Start.Day() == 14 && event.End.Day() == 16
		}
		if event.Title == "UTC-møde" {
			utcEvent = event.Start.In(location).Hour() == 15 && event.Start.In(location).Minute() == 45
		}
		if event.Title == "Flyttet planlægning" {
			moved = event.Start.Day() == 16 && event.Start.Hour() == 10
		}
		if event.Title == "Planlægning" && (event.Start.Day() == 15 || event.Start.Day() == 22 && event.Start.Month() == 12 || event.Start.Month() == 1 && event.Start.Day() == 5) {
			t.Errorf("cancelled, moved or excluded occurrence remained: %v", event.Start)
		}
	}
	if !utcEvent || !moved || !allDay {
		t.Fatalf("UTC conversion, moved occurrence or all-day event failed: %v %v %v", utcEvent, moved, allDay)
	}
	info, err := os.Stat(path + ".calendar.json")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private calendar cache: %v %v", info, err)
	}
	restored := newCalendarService(path)
	if cached, status := restored.snapshot(now); status != "live" || len(cached) != 2 || requests != 1 {
		t.Fatalf("calendar cache did not survive restart: %v %s requests=%d", cached, status, requests)
	}
	s.mu.Lock()
	s.lastAttempts[feedURL] = time.Now().Add(-6 * time.Minute)
	s.mu.Unlock()
	fail = true
	s.refresh(context.Background())
	if cached, status := s.snapshot(now); status != "stale" || len(cached) != 2 || requests != 2 {
		t.Fatalf("outage did not retain stale events: %v %s requests=%d", cached, status, requests)
	}
	if err := s.disconnect(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".calendar.json"); !os.IsNotExist(err) {
		t.Fatal("disconnect left private calendar data")
	}
}

func TestCalendarMergesFeedsAndMigratesCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layout.json")
	now := time.Now().UTC().Truncate(time.Second)
	const googleURL = "https://calendar.google.com/calendar/ical/christian/private/basic.ics"
	legacy := calendarFeed{URL: googleURL, UpdatedAt: now, Events: []CalendarEvent{{ID: "personal", Title: "Personlig", Start: now.Add(3 * time.Hour), End: now.Add(4 * time.Hour)}}}
	data, _ := json.Marshal(legacy)
	if err := atomicFile(path+".calendar.json", data); err != nil {
		t.Fatal(err)
	}
	s := newCalendarService(path)
	if s.feedCount() != 1 {
		t.Fatal("existing single-calendar cache was not migrated")
	}
	first := CalendarEvent{ID: "school", Title: "Skole", Start: now.Add(time.Hour), End: now.Add(2 * time.Hour)}
	second := CalendarEvent{ID: "sport", Title: "Idræt", Start: now.Add(2 * time.Hour), End: now.Add(3 * time.Hour)}
	if err := s.store("https://www.aula.dk/calendar/week.ics", now, []CalendarEvent{first, second}); err != nil {
		t.Fatal(err)
	}
	if err := s.store("https://www.aula.dk/calendar/year.ics", now, []CalendarEvent{first}); err != nil {
		t.Fatal(err)
	}
	if s.feedCount() != 3 {
		t.Fatalf("feeds were replaced instead of merged: %d", s.feedCount())
	}
	events, status := s.snapshot(now)
	if status != "live" || len(events) != 2 || events[0].Title != "Skole" || events[1].Title != "Idræt" || events[0].Source != "AULA" || events[1].Source != "AULA" {
		t.Fatalf("merged events are wrong or duplicated: %#v %s", events, status)
	}
	if restored := newCalendarService(path); restored.feedCount() != 3 {
		t.Fatal("merged feeds did not survive restart")
	}
}

func TestCalendarURLValidationAndRedirectRejection(t *testing.T) {
	invalid := []string{
		"http://calendar.google.com/calendar/ical/a/b/basic.ics",
		"https://example.com/calendar/ical/a/b/basic.ics",
		"https://calendar.google.com.evil.example/calendar/ical/a/b/basic.ics",
		"https://www.aula.dk.evil.example/calendar/week.ics",
		"https://calendar.google.com/calendar/ical/a/b/basic.ics@evil.example",
		"https://user@calendar.google.com/calendar/ical/a/b/basic.ics",
	}
	for _, raw := range invalid {
		if err := validateCalendarURL(raw); err == nil {
			t.Errorf("unsafe calendar URL accepted: %s", raw)
		}
	}
	for _, raw := range []string{"https://www.aula.dk/calendar/week.ics", "https://school.aula.dk/calendar/year.ics"} {
		if err := validateCalendarURL(raw); err != nil {
			t.Errorf("valid AULA URL rejected: %s: %v", raw, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://127.0.0.1/private")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	s := newCalendarService(filepath.Join(t.TempDir(), "layout.json"))
	if _, err := s.fetch(context.Background(), server.URL, time.Now()); err == nil {
		t.Fatal("calendar redirect was followed")
	}
}

func TestCalendarRecurringEventKeepsLocalTimeAcrossDST(t *testing.T) {
	location, _ := time.LoadLocation("Europe/Copenhagen")
	now := time.Date(2027, 3, 27, 12, 0, 0, 0, location)
	feed := strings.Join([]string{
		"BEGIN:VCALENDAR", "BEGIN:VEVENT", "UID:dst",
		"DTSTART;TZID=Europe/Copenhagen:20270302T090000",
		"DTEND;TZID=Europe/Copenhagen:20270302T100000",
		"RRULE:FREQ=WEEKLY;BYDAY=TU;COUNT=5", "SUMMARY:Morgenmøde",
		"END:VEVENT", "END:VCALENDAR",
	}, "\r\n")
	events, err := parseICalendar([]byte(feed), now)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Start.Month() == 3 && event.Start.Day() == 30 {
			_, offset := event.Start.Zone()
			found = event.Start.Hour() == 9 && offset == 2*60*60 && event.End.Hour() == 10
		}
	}
	if !found {
		t.Fatalf("recurrence changed local time across DST: %#v", events)
	}
}

func TestCalendarEditorAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n")
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	if err := initializeConfig(path); err != nil {
		t.Fatal(err)
	}
	calendar := newCalendarService(path)
	calendar.client.Transport = calendarTestTransport(server)
	location, _ := time.LoadLocation("Europe/Copenhagen")
	e, err := newEditor(path, location, newWeatherService(path), newSpotifyService(path, ""), calendar, newSystemService(), newUpdater(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	call := func(method, route string, payload any, cookie *http.Cookie) *httptest.ResponseRecorder {
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, "http://dashboard.local"+route, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://dashboard.local")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	if got := call("PUT", "/api/calendar", map[string]string{}, nil).Code; got != 401 {
		t.Fatalf("unpaired calendar write: %d", got)
	}
	paired := call("POST", "/api/pair", map[string]string{"code": e.code}, nil)
	cookie := paired.Result().Cookies()[0]
	if got := call("PUT", "/api/calendar", map[string]string{"url": "https://example.com/basic.ics"}, cookie).Code; got != 400 {
		t.Fatalf("unsafe calendar URL accepted by API: %d", got)
	}
	connected := call("PUT", "/api/calendar", map[string]string{"url": "https://calendar.google.com/calendar/ical/christian/private/basic.ics"}, cookie)
	if connected.Code != 200 {
		t.Fatalf("calendar connection: %d %s", connected.Code, connected.Body.String())
	}
	if got := call("POST", "/api/calendar", map[string]string{"url": "https://calendar.google.com/calendar/ical/christian/other/basic.ics"}, cookie).Code; got != 200 {
		t.Fatalf("second calendar connection: %d", got)
	}
	if got := call("GET", "/api/calendar", nil, cookie); got.Code != 200 || !strings.Contains(got.Body.String(), `"status":"live"`) || !strings.Contains(got.Body.String(), `"feedCount":2`) {
		t.Fatalf("calendar status: %d %s", got.Code, got.Body.String())
	}
	if got := call("DELETE", "/api/calendar", nil, cookie).Code; got != 200 {
		t.Fatalf("calendar disconnect: %d", got)
	}
}
