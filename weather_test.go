package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWeatherFetchCacheAndFailure(t *testing.T) {
	responses := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			if r.URL.Query().Get("name") != "Brobyværk" {
				t.Errorf("search did not URL-encode place: %s", r.URL)
			}
			w.Write([]byte(`{"results":[{"name":"Brobyværk","country":"Danmark","latitude":55.23251,"longitude":10.26479}]}`))
			return
		}
		if r.URL.Query().Get("current") != "temperature_2m,weather_code" || r.URL.Query().Get("latitude") != "55.232510" {
			t.Errorf("wrong weather query: %s", r.URL)
		}
		responses++
		if responses > 1 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(`{"current":{"temperature_2m":-2.6,"weather_code":71}}`))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "layout.json")
	s := newWeatherService(path)
	s.forecastURL = server.URL + "/forecast"
	s.geocodeURL = server.URL + "/search"
	locations, err := s.search(context.Background(), "Brobyværk")
	if err != nil || len(locations) != 1 || locations[0].Name != "Brobyværk · Danmark" {
		t.Fatalf("location search: %v %v", locations, err)
	}
	location := locations[0]
	s.refresh(context.Background(), location)
	reading, status := s.state(&location)
	if status != "live" || reading == nil || reading.Temperature != -2.6 || weatherDescription(reading.Code) != "sne" {
		t.Fatalf("live weather: %v %v", reading, status)
	}
	s.refresh(context.Background(), location)
	if responses != 1 {
		t.Fatal("weather refreshed more often than 15 minutes")
	}
	restored := newWeatherService(path)
	if r, status := restored.state(&location); status != "live" || r == nil || r.Temperature != -2.6 {
		t.Fatal("saved weather did not survive restart")
	}
	s.mu.Lock()
	s.lastAttempt = time.Now().Add(-16 * time.Minute)
	s.reading.UpdatedAt = time.Now().Add(-2 * time.Hour)
	s.mu.Unlock()
	s.refresh(context.Background(), location)
	if r, status := s.state(&location); status != "stale" || r == nil || r.Temperature != -2.6 {
		t.Fatal("outage hid or relabelled the cached reading")
	}
	other := WeatherLocation{Name: "Andet sted", Latitude: 52, Longitude: 13}
	if r, status := s.state(&other); r != nil || status != "loading" {
		t.Fatal("old location leaked into new location")
	}
	if _, status := s.state(nil); status != "demo" {
		t.Fatal("demo weather became live")
	}
}

func TestWeatherLayoutValidationAndAPI(t *testing.T) {
	l := sample(t)
	l.Widgets[1].Weather = &WeatherLocation{Name: "Brobyværk", Latitude: 55.23251, Longitude: 10.26479}
	if err := l.validate(); err != nil {
		t.Fatal(err)
	}
	l.Widgets[1].Weather.Latitude = 91
	if err := l.validate(); err == nil {
		t.Fatal("invalid coordinates accepted")
	}
	l.Widgets[1].Weather.Latitude = 55
	l.Widgets[1].Weather.Name = strings.Repeat("x", 49)
	if err := l.validate(); err == nil {
		t.Fatal("long city name accepted")
	}

	path := filepath.Join(t.TempDir(), "layout.json")
	if err := initializeConfig(path); err != nil {
		t.Fatal(err)
	}
	service := newWeatherService(path)
	location, _ := time.LoadLocation("Europe/Copenhagen")
	e, err := newEditor(path, location, service, newSpotifyService(path, ""), newCalendarService(path), newSystemService(), newUpdater(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	request := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "http://dashboard.local/api/weather", nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, req)
		return w
	}
	if request(nil).Code != 401 {
		t.Fatal("weather state was available without pairing")
	}
	code, _ := json.Marshal(map[string]string{"code": e.code})
	req := httptest.NewRequest("POST", "http://dashboard.local/api/pair", strings.NewReader(string(code)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("pair: %d", w.Code)
	}
	if got := request(w.Result().Cookies()[0]); got.Code != 200 || !strings.Contains(got.Body.String(), `"status":"demo"`) {
		t.Fatalf("weather state: %s", got.Body.String())
	}
	if _, err := os.Stat(path + ".weather.json"); !os.IsNotExist(err) {
		t.Fatal("demo mode fetched live weather")
	}
}
