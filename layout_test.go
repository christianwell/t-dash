package main

import (
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T) Layout {
	t.Helper()
	l, err := loadLayout("config/demo.json")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLayoutValidation(t *testing.T) {
	l := sample(t)
	if len(l.Widgets) != 7 {
		t.Fatal("expected clock, weather, two main cards and three compact cards")
	}
	tests := []struct {
		name   string
		change func(*Layout)
	}{
		{"overlap", func(l *Layout) { l.Widgets[1].X = 7 }},
		{"out of bounds", func(l *Layout) { l.Widgets[1].X = 9 }},
		{"duplicate ID", func(l *Layout) { l.Widgets[1].ID = "clock" }},
		{"invalid color", func(l *Layout) { l.Widgets[1].Accent = "transparent" }},
		{"unknown type", func(l *Layout) { l.Widgets[1].Type = "shell" }},
		{"version", func(l *Layout) { l.Version = 2 }},
		{"too narrow", func(l *Layout) { l.Widgets[1].W = 3 }},
		{"missing clock", func(l *Layout) { l.Widgets[0].Type = "weather" }},
		{"clock below header", func(l *Layout) { l.Widgets[0].Y = 2 }},
		{"card in header", func(l *Layout) { l.Widgets[2].Y = 0 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			modified := l
			modified.Widgets = append([]Widget(nil), l.Widgets...)
			tc.change(&modified)
			if err := modified.validate(); err == nil {
				t.Fatal("invalid layout was accepted")
			}
		})
	}
}

func TestRejectTrailingJSON(t *testing.T) {
	data, err := os.ReadFile("config/demo.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "invalid.json")
	if err := os.WriteFile(path, append(data, []byte("{}")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLayout(path); err == nil {
		t.Fatal("trailing JSON was accepted")
	}
}

func TestWidgetSettings(t *testing.T) {
	l := sample(t)
	w := &l.Widgets[3]
	for _, tc := range []struct {
		kind  string
		lines []string
		focus *FocusTimer
		valid bool
	}{
		{"worldclock", []string{"Asia/Kathmandu"}, nil, true},
		{"worldclock", []string{"Bad/Zone"}, nil, false},
		{"focus", nil, &FocusTimer{Minutes: 1, Remaining: 60}, true},
		{"focus", nil, &FocusTimer{Minutes: 1, Remaining: 61}, false},
		{"focus", nil, &FocusTimer{Minutes: 25, Remaining: 8, Until: 1000}, false},
		{"note", nil, &FocusTimer{Minutes: 25}, false},
	} {
		w.Type, w.Lines, w.Focus = tc.kind, tc.lines, tc.focus
		if err := l.validate(); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestRotationSettings(t *testing.T) {
	for _, tc := range []struct {
		card, seconds int
		item          RotationItem
		valid         bool
	}{
		{0, 30, RotationItem{Type: "month"}, false},
		{1, 45, RotationItem{Type: "note"}, false},
		{2, 30, RotationItem{Type: "weather"}, false},
		{2, 60, RotationItem{Type: "clock"}, false},
		{2, 60, RotationItem{Type: "unknown"}, false},
		{2, 29, RotationItem{Type: "month"}, false},
		{2, 61, RotationItem{Type: "month"}, false},
		{2, 30, RotationItem{Type: "month"}, true},
		{2, 60, RotationItem{Type: "weekend", Lines: []string{"13:25"}}, true},
		{2, 45, RotationItem{Type: "weekend", Lines: []string{"25:01"}}, false},
		{2, 37, RotationItem{Type: "countdown", Lines: []string{"2026-02-30"}}, false},
	} {
		l := sample(t)
		l.Widgets[tc.card].Rotation = &Rotation{Seconds: tc.seconds, Items: []RotationItem{tc.item}}
		if err := l.validate(); (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestRotationSkipsIdleAndPreservesCard(t *testing.T) {
	l := sample(t)
	card := l.Widgets[4]
	services := renderServices{spotify: &spotifyService{status: "idle"}}
	check := func(seconds int64, want string) {
		t.Helper()
		got, _ := services.visible(card, l, time.Unix(seconds, 0))
		if got.Type != want || bounds(got) != bounds(card) || got.Accent != card.Accent || got.ID != card.ID {
			t.Fatalf("at %d: wanted %s in original slot, got %+v", seconds, want, got)
		}
	}
	check(0, "music")
	card.Rotation = &Rotation{Seconds: 37, Items: []RotationItem{{Type: "tasks"}, {Type: "month"}, {Type: "note", Lines: []string{"Plan"}}}}
	check(0, "month")
	check(36, "month")
	check(37, "note")
	check(74, "month")
	services.spotify.track = &spotifyTrack{Title: "Live"}
	services.spotify.status = "live"
	check(0, "music")
	check(37, "month")
	check(74, "note")
	check(111, "music")
	card.Rotation.Disabled = true
	check(37, "music")
	card.Rotation.Disabled = false
	card.Rotation.Items = card.Rotation.Items[:1]
	services.spotify.status = "idle"
	check(37, "music")
}

func TestCountdownDates(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Copenhagen")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ now, date, want string }{
		{"2026-03-28T23:30:00", "2026-03-30", "2 dage"},
		{"2026-10-24T23:30:00", "2026-10-26", "2 dage"},
		{"2026-12-31T23:59:00", "2027-01-01", "I morgen"},
		{"2027-01-01T00:01:00", "2027-01-01", "I dag"},
		{"2027-01-02T00:01:00", "2027-01-01", "For 1 dag siden"},
		{"2027-01-03T00:01:00", "2027-01-01", "For 2 dage siden"},
		{"2028-02-28T12:00:00", "2028-03-01", "2 dage"},
		{"2026-12-20T12:00:00", "", "Vælg en dato"},
	} {
		now, err := time.ParseInLocation("2006-01-02T15:04:05", tc.now, loc)
		if err != nil {
			t.Fatal(err)
		}
		w := Widget{Type: "countdown", Lines: []string{tc.date}}
		if got, _ := countdownText(w, now); got != tc.want {
			t.Errorf("%s to %s: got %q, want %q", tc.now, tc.date, got, tc.want)
		}
	}
	for _, date := range []string{"", "2028-02-29", "2027-02-29", "tomorrow", "2026-2-01"} {
		l := sample(t)
		l.Widgets[2].Type = "month"
		l.Widgets[3].Type = "countdown"
		l.Widgets[3].Lines = []string{date}
		valid := date == "" || date == "2028-02-29"
		if err := l.validate(); (err == nil) != valid {
			t.Errorf("date %q: valid=%v, error=%v", date, valid, err)
		}
	}
}

func TestMoveWidgetAndRenderDanish(t *testing.T) {
	l := sample(t)
	before := bounds(l.Widgets[2])
	l.Widgets[2].X, l.Widgets[3].X = l.Widgets[3].X, l.Widgets[2].X
	if err := l.validate(); err != nil {
		t.Fatal(err)
	}
	if before == bounds(l.Widgets[2]) {
		t.Fatal("moving widget did not change its bounds")
	}
	p, err := newPainter()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	loc, _ := time.LoadLocation("Europe/Copenhagen")
	p.render(l, time.Date(2026, 12, 12, 15, 44, 0, 0, loc))
	if p.img.Bounds().Dx() != width {
		t.Fatal("wrong preview width")
	}
	p.img = image.NewRGBA(image.Rect(0, 0, width, height))
	p.text(50, 100, 29, false, strings.Repeat("Økonomi og fællesmøde ", 20), white, 400)
	for y := 65; y < 110; y++ {
		for x := 450; x < width; x++ {
			if _, _, _, alpha := p.img.At(x, y).RGBA(); alpha != 0 {
				t.Fatal("Danish text spilled beyond its allotted width")
			}
		}
	}
}

func TestAccentVisibleOnHeaderAndCards(t *testing.T) {
	l := sample(t)
	accent := color.RGBA{227, 169, 134, 255}
	for i := range l.Widgets {
		l.Widgets[i].Accent = "#e3a986"
	}
	p, err := newPainter()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	p.render(l, time.Date(2026, 12, 12, 15, 44, 0, 0, time.UTC))
	for _, tc := range []struct{ x, y int }{
		{68, 70},
		{bounds(l.Widgets[3]).Max.X - 47, bounds(l.Widgets[3]).Min.Y + 43},
		{bounds(l.Widgets[4]).Min.X + 160, bounds(l.Widgets[4]).Min.Y + 38},
	} {
		if got := p.img.RGBAAt(tc.x, tc.y); got != accent {
			t.Errorf("accent at (%d, %d): got %v, want %v", tc.x, tc.y, got, accent)
		}
	}
}

func TestCompactMusicArtworkAndProgress(t *testing.T) {
	p, err := newPainter()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	widget := sample(t).Widgets[4]
	widget.W = 8
	r := bounds(widget)
	accent := parseColor(widget.Accent)
	artColor := color.RGBA{R: 120, G: 75, B: 55, A: 255}
	artwork := image.NewRGBA(image.Rect(0, 0, 300, 300))
	draw.Draw(artwork, artwork.Bounds(), image.NewUniform(artColor), image.Point{}, draw.Src)
	track := &spotifyTrack{Title: "+45", Artist: "Lamin", ProgressMs: 71000, DurationMs: 142000, Artwork: artwork}
	p.music(r, widget, accent, track, "live")

	if got := p.img.RGBAAt(r.Min.X+80, r.Min.Y+80); got != artColor {
		t.Fatalf("album artwork was not rendered: got %v, want %v", got, artColor)
	}
	progressX := r.Min.X + 555
	if got := p.img.RGBAAt(progressX+70, r.Min.Y+108); got != accent {
		t.Fatalf("elapsed progress was not rendered: got %v, want %v", got, accent)
	}
	if got := p.img.RGBAAt(progressX+200, r.Min.Y+108); got == accent {
		t.Fatal("remaining progress was incorrectly filled")
	}
	if got := playbackTime(142000); got != "2:22" {
		t.Fatalf("playback time: got %q, want 2:22", got)
	}
}
