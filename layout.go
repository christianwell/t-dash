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
	"time"
	"unicode/utf8"
)

type Widget struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	X        int              `json:"x"`
	Y        int              `json:"y"`
	W        int              `json:"w"`
	H        int              `json:"h"`
	Accent   string           `json:"accent"`
	Title    string           `json:"title,omitempty"`
	Lines    []string         `json:"lines,omitempty"`
	Weather  *WeatherLocation `json:"weather,omitempty"`
	Focus    *FocusTimer      `json:"focus,omitempty"`
	Rotation *Rotation        `json:"rotation,omitempty"`
}

type Rotation struct {
	Seconds  int            `json:"seconds"`
	Disabled bool           `json:"disabled,omitempty"`
	Items    []RotationItem `json:"items"`
}

type RotationItem struct {
	Type  string      `json:"type"`
	Title string      `json:"title,omitempty"`
	Lines []string    `json:"lines,omitempty"`
	Focus *FocusTimer `json:"focus,omitempty"`
}

func (w Widget) uses(kind string) bool {
	if w.Type == kind {
		return true
	}
	if w.Rotation != nil && !w.Rotation.Disabled {
		for _, item := range w.Rotation.Items {
			if item.Type == kind {
				return true
			}
		}
	}
	return false
}

func (w Widget) alternate(item RotationItem) Widget {
	w.Type, w.Title, w.Lines, w.Focus, w.Rotation = item.Type, item.Title, item.Lines, item.Focus, nil
	return w
}

type FocusTimer struct {
	Minutes   int   `json:"minutes"`
	Until     int64 `json:"until,omitempty"`
	Remaining int   `json:"remaining,omitempty"`
}

type Layout struct {
	Version int      `json:"version"`
	Widgets []Widget `json:"widgets"`
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type widgetSpec struct {
	Name, Icon, Category, Sample, Hint string
	Width                              int
	Header                             bool
}

var widgetTypes = map[string]widgetSpec{
	"clock":      {"Ur og dato", "◷", "Tid", "07:42", "Fast på skærmen", 6, true},
	"weather":    {"Vejret", "☀", "Vejr", "8° · Skyet", "Vælg sted · Open-Meteo", 4, true},
	"dcmap":      {"DemocracyCraft", "◉", "Medier", "Spillere på kortet", "Reveille, Hamilton og Wilderness", 4, false},
	"dcrealty":   {"DC Realty", "▤", "Medier", "Seneste handler", "Ejendomsaktivitet på DemocracyCraft", 4, false},
	"weekend":    {"Weekend", "◷", "Tid", "Fredag 14:30", "Tæl ned til du har fri", 4, false},
	"rain":       {"Regnudsigt", "☂", "Vejr", "Regn kl. 14", "Bruger stedet fra Vejret", 4, false},
	"sunlight":   {"Dagslys", "☼", "Vejr", "↑ 07:24   ↓ 17:38", "Bruger stedet fra Vejret", 4, false},
	"nextevent":  {"Næste aftale", "◴", "Plan", "Om 42 min", "Google Kalender eller AULA", 4, false},
	"worldclock": {"Verdensur", "◎", "Tid", "13:42 · Tokyo", "Vælg tidszone", 4, false},
	"focus":      {"Fokusur", "◷", "Tid", "25:00", "Fokus og pauser fra mobilen", 4, false},
	"agenda":     {"Aftaler", "▦", "Plan", "09:00   Møde", "Google Kalender eller AULA", 4, false},
	"tasks":      {"Opgaver", "✓", "Plan", "✓   Køb ind", "Op til fem opgaver", 4, false},
	"note":       {"Noter", "≡", "Plan", "Husk nøgler", "Din egen tekst", 4, false},
	"month":      {"Månedskalender", "▦", "Plan", "12  13  14  15  16", "Denne måned", 4, false},
	"countdown":  {"Nedtælling", "◴", "Tid", "12 dage", "Vælg en dato", 4, false},
	"music":      {"Musik", "♫", "Medier", "▶   Nu spiller", "Spotify", 4, false},
	"activity":   {"Projekter", "⌁", "Teknik", "2 t 34 min", "Hackatime", 4, false},
	"spending":   {"AI-forbrug", "◈", "Teknik", "72 % tilbage", "Codex eller Token Pass", 4, false},
	"system":     {"System", "◉", "Teknik", "48 °C", "Status fra din Pi", 4, false},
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
		spec, known := widgetTypes[w.Type]
		if !known || w.ID == "" || ids[w.ID] {
			return fmt.Errorf("invalid widget type or duplicate/empty id: %q", w.ID)
		}
		ids[w.ID] = true
		if w.X < 0 || w.Y < 0 || w.W < 1 || w.H < 1 || w.X+w.W > 12 || w.Y+w.H > 3 {
			return fmt.Errorf("widget %q is outside the 12 × 3 grid", w.ID)
		}
		if w.Type == "clock" {
			clocks++
		}
		if spec.Header != (w.Y == 0) || (w.Y == 0 && w.H != 1) {
			return fmt.Errorf("widget %q belongs in a different row", w.ID)
		}
		if err := w.validateContent(); err != nil {
			return err
		}
		if rot := w.Rotation; rot != nil {
			if spec.Header || rot.Seconds < 30 || rot.Seconds > 60 || len(rot.Items) < 1 || len(rot.Items) > 5 {
				return fmt.Errorf("invalid rotation for %q", w.ID)
			}
			for _, item := range rot.Items {
				if alt, ok := widgetTypes[item.Type]; !ok || alt.Header {
					return fmt.Errorf("invalid rotation item for %q", w.ID)
				}
				if err := w.alternate(item).validateContent(); err != nil {
					return err
				}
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

func (w Widget) validateContent() error {
	minimum := widgetTypes[w.Type].Width
	if f := w.Focus; f != nil && (w.Type != "focus" || f.Minutes < 1 || f.Minutes > 90 || f.Until < 0 || f.Until > 253402300799 || f.Remaining < 0 || f.Remaining > f.Minutes*60 || f.Until != 0 && f.Remaining != 0) {
		return fmt.Errorf("invalid focus timer for %q", w.ID)
	}
	if w.Type == "weekend" && len(w.Lines) > 0 {
		if _, err := time.Parse("15:04", w.Lines[0]); err != nil || len(w.Lines) != 1 || len(w.Lines[0]) != 5 {
			return fmt.Errorf("invalid weekend start for %q", w.ID)
		}
	}
	if w.Type == "worldclock" && len(w.Lines) > 0 {
		zone := w.Lines[0]
		if _, err := time.LoadLocation(zone); err != nil || zone == "Local" || zone == "" {
			return fmt.Errorf("invalid time zone for %q", w.ID)
		}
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
	if w.Type == "countdown" && len(w.Lines) > 0 && w.Lines[0] != "" {
		if _, err := time.Parse("2006-01-02", w.Lines[0]); err != nil {
			return fmt.Errorf("widget %q needs a countdown date in YYYY-MM-DD format", w.ID)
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
	return nil
}
