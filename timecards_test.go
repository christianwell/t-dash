package main

import (
	"strings"
	"testing"
	"time"
)

func TestTimeCardFocus(t *testing.T) {
	now := time.Unix(10000, 0)
	for _, tc := range []struct {
		timer        *FocusTimer
		value, state string
		progress     float64
	}{
		{nil, "25:00", "Klar", 0},
		{&FocusTimer{Minutes: 5}, "05:00", "Klar", 0},
		{&FocusTimer{Minutes: 5, Until: 10150}, "02:30", "I gang", 0.5},
		{&FocusTimer{Minutes: 5, Remaining: 75}, "01:15", "På pause", 0.75},
		{&FocusTimer{Minutes: 5, Until: 10000}, "00:00", "Færdig", 1},
	} {
		value, state, progress := focusState(tc.timer, now)
		if value != tc.value || state != tc.state || progress != tc.progress {
			t.Errorf("%+v: %s %s %v", tc.timer, value, state, progress)
		}
	}
}

func TestTimeCardWorld(t *testing.T) {
	// US daylight saving has started, but Europe is still on standard time.
	now := time.Date(2026, 3, 15, 1, 0, 0, 0, time.UTC)
	city, value, detail := worldClockText(Widget{}, now)
	if city != "New York" || value != "21:00" || !strings.Contains(detail, "14.03. · −5:00") {
		t.Fatal(city, value, detail)
	}
	city, value, detail = worldClockText(Widget{Lines: []string{"Asia/Kathmandu"}}, now)
	if city != "Kathmandu" || value != "06:45" || !strings.Contains(detail, "15.03. · +4:45") {
		t.Fatal(city, value, detail)
	}
}

func TestTimeCardNextEvent(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	s := &calendarService{}
	if status, _, _ := nextEventText(s, now); status != "DEMO" {
		t.Fatal(status)
	}
	end := now.Add(3 * time.Hour)
	s.cache.Feeds = []calendarFeed{{UpdatedAt: now, Events: []CalendarEvent{
		{Start: now.Add(-time.Hour), End: end},
		{Start: now.Add(time.Minute), End: end, AllDay: true},
		{Start: now.Add(90 * time.Minute), End: end, Title: "Senere"},
		{Start: now.Add(61 * time.Second), End: end, Title: "Møde"},
	}}}
	status, value, detail := nextEventText(s, now)
	if status != "LIVE" || value != "Om 2 min" || !strings.HasSuffix(detail, "Møde") {
		t.Fatal(status, value, detail)
	}
	s.lastErrors = map[string]string{"": "error"}
	status, value, detail = nextEventText(s, now.Add(61*time.Second))
	if status != "FORÆLDET" || value != "Om 1 t 29 min" || !strings.HasSuffix(detail, "Senere") {
		t.Fatal(status, value, detail)
	}
	s.cache.Feeds[0].Events = nil
	if status, value, _ := nextEventText(s, now); status != "OFFLINE" || value != "—" {
		t.Fatal(status, value)
	}
}
