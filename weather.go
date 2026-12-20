package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type WeatherLocation struct {
	Name      string  `json:"name"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type WeatherReading struct {
	Location    WeatherLocation `json:"location"`
	Temperature float64         `json:"temperature"`
	Code        int             `json:"code"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	forecast    *weatherForecast
}

type weatherCache struct {
	WeatherReading
	Forecast *weatherForecast `json:"forecast,omitempty"`
}

type weatherService struct {
	client      *http.Client
	forecastURL string
	geocodeURL  string
	cachePath   string
	mu          sync.Mutex
	reading     *WeatherReading
	lastKey     string
	lastAttempt time.Time
	lastError   string
}

func newWeatherService(configPath string) *weatherService {
	s := &weatherService{
		client:      &http.Client{Timeout: 6 * time.Second},
		forecastURL: "https://api.open-meteo.com/v1/forecast",
		geocodeURL:  "https://geocoding-api.open-meteo.com/v1/search",
		cachePath:   configPath + ".weather.json",
	}
	if data, err := os.ReadFile(s.cachePath); err == nil {
		var cached weatherCache
		if json.Unmarshal(data, &cached) == nil && cached.Location.validate() == nil && !cached.UpdatedAt.IsZero() && !math.IsNaN(cached.Temperature) && !math.IsInf(cached.Temperature, 0) {
			cached.forecast = cached.Forecast
			s.reading = &cached.WeatherReading
		}
	}
	return s
}

func (l WeatherLocation) validate() error {
	if strings.TrimSpace(l.Name) == "" || len([]rune(l.Name)) > 48 || strings.ContainsAny(l.Name, "\r\n\x00") || math.IsNaN(l.Latitude) || math.IsNaN(l.Longitude) || math.IsInf(l.Latitude, 0) || math.IsInf(l.Longitude, 0) || l.Latitude < -90 || l.Latitude > 90 || l.Longitude < -180 || l.Longitude > 180 {
		return errors.New("invalid weather location")
	}
	return nil
}

func weatherKey(l WeatherLocation) string {
	return fmt.Sprintf("%.6f,%.6f", l.Latitude, l.Longitude)
}

func (s *weatherService) state(l *WeatherLocation) (*WeatherReading, string) {
	if l == nil {
		return nil, "demo"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reading != nil && weatherKey(s.reading.Location) == weatherKey(*l) {
		copy := *s.reading
		copy.Location = *l
		if time.Since(copy.UpdatedAt) > time.Hour || (s.lastError != "" && s.lastKey == weatherKey(*l)) {
			return &copy, "stale"
		}
		return &copy, "live"
	}
	if s.lastError != "" && s.lastKey == weatherKey(*l) {
		return nil, "error"
	}
	return nil, "loading"
}

func (s *weatherService) run(ctx context.Context, configPath string) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		layout, err := loadLayout(configPath)
		if err == nil {
			for _, widget := range layout.Widgets {
				if widget.Weather != nil {
					s.refresh(ctx, *widget.Weather)
					break
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *weatherService) refresh(ctx context.Context, location WeatherLocation) {
	key := weatherKey(location)
	s.mu.Lock()
	if key == s.lastKey && time.Since(s.lastAttempt) < time.Minute || s.lastError == "" && s.reading != nil && s.reading.forecast != nil && weatherKey(s.reading.Location) == key && time.Since(s.reading.UpdatedAt) < 15*time.Minute {
		s.mu.Unlock()
		return
	}
	s.lastKey, s.lastAttempt = key, time.Now()
	s.mu.Unlock()

	u, err := url.Parse(s.forecastURL)
	if err != nil {
		return
	}
	query := u.Query()
	query.Set("latitude", strconv.FormatFloat(location.Latitude, 'f', 6, 64))
	query.Set("longitude", strconv.FormatFloat(location.Longitude, 'f', 6, 64))
	query.Set("current", "temperature_2m,weather_code")
	query.Set("hourly", "rain,showers")
	query.Set("daily", "sunrise,sunset")
	query.Set("timeformat", "unixtime")
	query.Set("timezone", "Europe/Copenhagen")
	query.Set("forecast_days", "2")
	u.RawQuery = query.Encode()
	var result struct {
		weatherForecast
		Current struct {
			Temperature *float64 `json:"temperature_2m"`
			Code        *int     `json:"weather_code"`
		} `json:"current"`
	}
	err = s.getJSON(ctx, u.String(), &result)
	if err == nil && (result.Current.Temperature == nil || result.Current.Code == nil || math.IsNaN(*result.Current.Temperature) || math.IsInf(*result.Current.Temperature, 0) || *result.Current.Temperature < -100 || *result.Current.Temperature > 70 || *result.Current.Code < 0 || *result.Current.Code > 99) {
		err = errors.New("invalid forecast")
	}
	s.mu.Lock()
	if err != nil {
		s.lastError = err.Error()
		s.mu.Unlock()
		return
	}
	reading := &WeatherReading{Location: location, Temperature: *result.Current.Temperature, Code: *result.Current.Code, UpdatedAt: time.Now().UTC()}
	reading.forecast = &result.weatherForecast
	s.reading, s.lastError = reading, ""
	s.mu.Unlock()
	if data, err := json.Marshal(weatherCache{*reading, reading.forecast}); err == nil {
		_ = atomicFile(s.cachePath, append(data, '\n'))
	}
}

func (s *weatherService) getJSON(ctx context.Context, target string, value any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("weather service returned %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
	if err != nil || len(data) > 64*1024 {
		return errors.New("weather response too large or unreadable")
	}
	return json.Unmarshal(data, value)
}

func (s *weatherService) search(ctx context.Context, name string) ([]WeatherLocation, error) {
	name = strings.TrimSpace(name)
	if len([]rune(name)) < 2 || len([]rune(name)) > 80 {
		return nil, errors.New("enter at least two characters")
	}
	u, err := url.Parse(s.geocodeURL)
	if err != nil {
		return nil, err
	}
	query := u.Query()
	query.Set("name", name)
	query.Set("count", "5")
	query.Set("language", "da")
	u.RawQuery = query.Encode()
	var result struct {
		Results []struct {
			Name      string  `json:"name"`
			Country   string  `json:"country"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"results"`
	}
	if err := s.getJSON(ctx, u.String(), &result); err != nil {
		return nil, err
	}
	locations := make([]WeatherLocation, 0, len(result.Results))
	for _, item := range result.Results {
		location := WeatherLocation{Name: item.Name, Latitude: item.Latitude, Longitude: item.Longitude}
		if item.Country != "" {
			location.Name += " · " + item.Country
		}
		if location.validate() == nil {
			locations = append(locations, location)
		}
	}
	return locations, nil
}

func weatherDescription(code int) string {
	switch code {
	case 0:
		return "klart"
	case 1, 2:
		return "let skyet"
	case 3:
		return "overskyet"
	case 45, 48:
		return "tåget"
	case 51, 53, 55, 56, 57:
		return "finregn"
	case 61, 63, 65, 66, 67, 80, 81, 82:
		return "regn"
	case 71, 73, 75, 77, 85, 86:
		return "sne"
	case 95, 96, 99:
		return "torden"
	default:
		return "vejrdata"
	}
}
