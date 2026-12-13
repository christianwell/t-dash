package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

type Widget struct {
	ID      string           `json:"id"`
	Type    string           `json:"type"`
	X       int              `json:"x"`
	Y       int              `json:"y"`
	W       int              `json:"w"`
	H       int              `json:"h"`
	Accent  string           `json:"accent"`
	Title   string           `json:"title,omitempty"`
	Lines   []string         `json:"lines,omitempty"`
	Weather *WeatherLocation `json:"weather,omitempty"`
}

type Layout struct {
	Version int      `json:"version"`
	Widgets []Widget `json:"widgets"`
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

var widgetTypes = map[string]bool{
	"clock": true, "weather": true, "agenda": true, "tasks": true, "note": true,
	"music": true, "activity": true, "spending": true, "system": true,
}

func loadLayout(path string) (Layout, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Layout{}, err
	}
	return decodeLayout(data)
}

func decodeLayout(data []byte) (Layout, error) {
	var layout Layout
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&layout); err != nil {
		return Layout{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Layout{}, errors.New("extra content after layout")
	}
	return layout, layout.validate()
}

func (l Layout) validate() error {
	if l.Version != 1 {
		return fmt.Errorf("unsupported layout version %d", l.Version)
	}
	if len(l.Widgets) == 0 || len(l.Widgets) > 36 {
		return errors.New("layout must contain 1–36 widgets")
	}
	ids := map[string]bool{}
	var occupied [3][12]bool
	clocks := 0
	for _, w := range l.Widgets {
		if !widgetTypes[w.Type] || w.ID == "" || ids[w.ID] {
			return fmt.Errorf("invalid widget type or duplicate/empty id: %q", w.ID)
		}
		ids[w.ID] = true
		if w.X < 0 || w.Y < 0 || w.W < 1 || w.H < 1 || w.X+w.W > 12 || w.Y+w.H > 3 {
			return fmt.Errorf("widget %q is outside the 12 × 3 grid", w.ID)
		}
		if w.Type == "clock" {
			clocks++
		}
		if (w.Type == "clock" || w.Type == "weather") != (w.Y == 0) || (w.Y == 0 && w.H != 1) {
			return fmt.Errorf("widget %q belongs in a different row", w.ID)
		}
		minimum := 4
		if w.Type == "clock" {
			minimum = 6
		}
		if w.W < minimum {
			return fmt.Errorf("widget %q needs at least %d columns for readable text", w.ID, minimum)
		}
		if !hexColor.MatchString(w.Accent) {
			return fmt.Errorf("widget %q has invalid accent colour", w.ID)
		}
		if w.Weather != nil {
			if w.Type != "weather" || w.Weather.validate() != nil {
				return fmt.Errorf("widget %q has invalid weather location", w.ID)
			}
		}
		if utf8.RuneCountInString(w.Title) > 48 || len(w.Lines) > 5 || strings.ContainsAny(w.Title, "\r\n\x00") {
			return fmt.Errorf("widget %q has invalid title or too many lines", w.ID)
		}
		for _, line := range w.Lines {
			if utf8.RuneCountInString(line) > 80 || strings.ContainsAny(line, "\r\n\x00") {
				return fmt.Errorf("widget %q has invalid content", w.ID)
			}
		}
		for y := w.Y; y < w.Y+w.H; y++ {
			for x := w.X; x < w.X+w.W; x++ {
				if occupied[y][x] {
					return fmt.Errorf("widget %q overlaps another widget", w.ID)
				}
				occupied[y][x] = true
			}
		}
	}
	if clocks != 1 {
		return errors.New("layout must contain exactly one clock")
	}
	return nil
}
