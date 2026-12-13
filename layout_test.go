package main

import (
	"image"
	"image/color"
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
	if len(l.Widgets) != 6 {
		t.Fatal("expected six widgets on the simple screen")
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
		{bounds(l.Widgets[4]).Max.X - 35, bounds(l.Widgets[4]).Min.Y + 33},
	} {
		if got := p.img.RGBAAt(tc.x, tc.y); got != accent {
			t.Errorf("accent at (%d, %d): got %v, want %v", tc.x, tc.y, got, accent)
		}
	}
}
