package main

import (
	"testing"
	"time"
)

func TestForecastRain(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Copenhagen")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 28, 23, 0, 0, 0, zone)
	f, status := forecastState(Layout{}, nil, start)
	if status != "demo" || f == nil {
		t.Fatal("missing demo forecast")
	}
	hours := f.rainHours(start.Add(59 * time.Minute))
	if got := rainWindow(start, hours); got != "01:00–06:00" {
		t.Errorf("across midnight and DST: %s", got)
	}
	if got := rainWindow(start, hours[2:]); got != "Nu–04:00" {
		t.Errorf("ongoing: %s", got)
	}
	if got := rainWindow(start, hours[:4]); got != "01:00 →" {
		t.Errorf("unknown end: %s", got)
	}
	if got := rainWindow(start, hours[:2]); got != "Regnfrit · 2 t" {
		t.Errorf("dry: %s", got)
	}
	f.Hourly.Time[0] += 3600
	if len(f.rainHours(start)) != 0 {
		t.Fatal("gap treated as dry")
	}
}

func TestForecastDaylight(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f := demoForecast(now)
	rise, set, left := f.daylight(now)
	if left != 8*time.Hour+36*time.Minute {
		t.Fatal(left)
	}
	if _, _, left = f.daylight(rise.Add(-time.Hour)); left != set.Sub(rise) {
		t.Fatal("night counted before dawn")
	}
	if _, _, left = f.daylight(set.Add(time.Minute)); left != 0 {
		t.Fatal("daylight after sunset")
	}
	if a, _, _ := f.daylight(now.AddDate(0, 0, 1)); !a.IsZero() {
		t.Fatal("yesterday's times reused")
	}
	l := Layout{Widgets: []Widget{{Type: "weather", Weather: &WeatherLocation{Name: "Odense"}}}}
	if f, status := forecastState(l, nil, now); f != nil || status != "loading" {
		t.Fatal("configured preview showed demo")
	}
}
