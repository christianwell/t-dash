package main

import (
	"embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

const width, height = 1920, 1080

//go:embed assets/Lato-Regular.ttf assets/Lato-Bold.ttf
var fonts embed.FS

var (
	background = color.RGBA{14, 17, 20, 255}
	card       = color.RGBA{29, 30, 36, 255}
	white      = color.RGBA{245, 248, 247, 255}
	muted      = color.RGBA{156, 156, 169, 255}
)

type painter struct {
	img   *image.RGBA
	faces map[string]font.Face
}

func newPainter() (*painter, error) {
	p := &painter{img: image.NewRGBA(image.Rect(0, 0, width, height)), faces: map[string]font.Face{}}
	for _, weight := range []string{"Regular", "Bold"} {
		data, err := fonts.ReadFile("assets/Lato-" + weight + ".ttf")
		if err != nil {
			return nil, err
		}
		ttf, err := opentype.Parse(data)
		if err != nil {
			return nil, err
		}
		for _, size := range []int{20, 23, 26, 29, 31, 34, 38, 44, 52, 72, 82, 156, 192} {
			face, err := opentype.NewFace(ttf, &opentype.FaceOptions{Size: float64(size), DPI: 72, Hinting: font.HintingNone})
			if err != nil {
				return nil, err
			}
			p.faces[fmt.Sprintf("%s%d", weight, size)] = face
		}
	}
	return p, nil
}

func (p *painter) close() {
	for _, face := range p.faces {
		face.Close()
	}
}

func (p *painter) rect(r image.Rectangle, c color.Color) {
	draw.Draw(p.img, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func (p *painter) rounded(r image.Rectangle, radius float32, c color.Color) {
	if r.Empty() {
		return
	}
	v := vector.NewRasterizer(r.Dx(), r.Dy())
	w, h := float32(r.Dx()), float32(r.Dy())
	v.MoveTo(radius, 0)
	v.LineTo(w-radius, 0)
	v.QuadTo(w, 0, w, radius)
	v.LineTo(w, h-radius)
	v.QuadTo(w, h, w-radius, h)
	v.LineTo(radius, h)
	v.QuadTo(0, h, 0, h-radius)
	v.LineTo(0, radius)
	v.QuadTo(0, 0, radius, 0)
	v.ClosePath()
	v.Draw(p.img, r, image.NewUniform(c), image.Point{})
}

func (p *painter) text(x, y, size int, bold bool, label string, col color.Color, maxWidth int) {
	weight := "Regular"
	if bold {
		weight = "Bold"
	}
	face := p.faces[fmt.Sprintf("%s%d", weight, size)]
	if maxWidth > 0 && font.MeasureString(face, label).Ceil() > maxWidth {
		runes := []rune(label)
		for len(runes) > 0 && font.MeasureString(face, string(runes)+"…").Ceil() > maxWidth {
			runes = runes[:len(runes)-1]
		}
		label = strings.TrimRight(string(runes), " ") + "…"
	}
	drawer := font.Drawer{Dst: p.img, Src: image.NewUniform(col), Face: face, Dot: fixed.P(x, y)}
	drawer.DrawString(label)
}

func parseColor(hex string) color.RGBA {
	var r, g, b uint8
	fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b)
	return color.RGBA{r, g, b, 255}
}

func bounds(w Widget) image.Rectangle {
	const margin, gap = 64, 20
	cell := (width - margin*2 - gap*11) / 12
	x := margin + w.X*(cell+gap)
	rowTop := [...]int{48, 432, 820}
	rowEnd := [...]int{405, 795, 994}
	return image.Rect(x, rowTop[w.Y], x+w.W*cell+(w.W-1)*gap, rowEnd[w.Y+w.H-1])
}

func (p *painter) render(layout Layout, now time.Time) {
	p.renderWithServices(layout, now, nil, nil, nil)
}

func (p *painter) renderWithServices(layout Layout, now time.Time, service *weatherService, spotify *spotifyService, calendar *calendarService) {
	p.rect(p.img.Bounds(), background)
	p.text(64, 1050, 23, false, "DashboardOS · Live data mærkes LIVE · Demodata kan redigeres", muted, 1300)
	for _, w := range layout.Widgets {
		r := bounds(w)
		accent := parseColor(w.Accent)
		switch w.Type {
		case "clock":
			p.clock(r, now, w, accent)
		case "weather":
			var reading *WeatherReading
			status := "demo"
			if service != nil {
				reading, status = service.state(w.Weather)
			} else if w.Weather != nil {
				status = "loading"
			}
			p.weather(r, accent, w, reading, status)
		case "agenda":
			p.rounded(r, 20, card)
			if calendar == nil {
				p.widget(r, w, accent)
			} else {
				events, status := calendar.snapshot(now)
				p.agenda(r, w, accent, events, status, now)
			}
		case "music":
			p.rounded(r, 20, card)
			if spotify == nil {
				p.widget(r, w, accent)
			} else {
				track, status := spotify.snapshot()
				p.music(r, w, accent, track, status)
			}
		default:
			p.rounded(r, 20, card)
			p.widget(r, w, accent)
		}
	}
}

func (p *painter) music(r image.Rectangle, w Widget, accent color.RGBA, track *spotifyTrack, status string) {
	x, y := r.Min.X+38, r.Min.Y
	if r.Dy() <= 200 {
		x, y = r.Min.X+30, r.Min.Y+27
	}
	label, title, artist := "● DEMO", widgetLine(w, 0, "Stille aftener"), widgetLine(w, 1, "Demoartist · eksempel, ikke live")
	switch status {
	case "live":
		label = "● SPOTIFY · LIVE"
		if track != nil {
			title, artist = track.Title, track.Artist
		}
	case "idle":
		label, title, artist = "● SPOTIFY", "Intet spiller lige nu", "Start musik på en af dine enheder"
	case "loading":
		label, title, artist = "● SPOTIFY", "Henter musik …", ""
	case "offline":
		label, title, artist = "● SPOTIFY · OFFLINE", "Musik ikke tilgængelig", "Prøver igen om lidt"
	case "reauthorize":
		label, title, artist = "● SPOTIFY · OFFLINE", "Forbind Spotify igen", "Åbn editoren på din computer"
	}
	if r.Dy() <= 200 {
		p.rounded(image.Rect(x, y, x+118, y+118), 13, color.RGBA{53, 77, 66, 255})
		p.text(x+145, y+30, 20, false, label, accent, r.Dx()-200)
		p.text(x+145, y+72, 38, false, title, white, r.Dx()-200)
		p.text(x+145, y+110, 26, false, artist, muted, r.Dx()-200)
		return
	}
	p.text(x, y+53, 23, false, label, accent, r.Dx()-76)
	p.text(x, y+152, 44, false, title, white, r.Dx()-76)
	p.text(x, y+214, 29, false, artist, muted, r.Dx()-76)
}

func (p *painter) agenda(r image.Rectangle, w Widget, accent color.RGBA, events []CalendarEvent, status string, now time.Time) {
	if status == "disconnected" {
		p.widget(r, w, accent)
		p.text(r.Max.X-140, r.Min.Y+48, 20, false, "DEMO", accent, 75)
		return
	}
	label := "● KALENDER · LIVE"
	if status == "stale" {
		label = "● KALENDER · FORÆLDET"
	} else if status == "offline" {
		label = "● KALENDER · OFFLINE"
	} else if status == "loading" {
		label = "● KALENDER · HENTER"
	}
	if r.Dy() <= 200 {
		x, y := r.Min.X+30, r.Min.Y+27
		p.text(x, y+27, 20, false, label, accent, r.Dx()-60)
		if len(events) == 0 {
			p.text(x, y+78, 34, false, emptyAgendaText(status), white, r.Dx()-60)
			return
		}
		p.text(x, y+78, 34, false, eventTitle(events[0]), white, r.Dx()-60)
		p.text(x, y+116, 26, false, calendarEventDetail(events[0]), muted, r.Dx()-60)
		return
	}
	x, y, limit := r.Min.X+38, r.Min.Y, r.Dx()-76
	title := w.Title
	if title == "" {
		title = "KOMMENDE"
	}
	p.text(x, y+53, 23, false, strings.ToUpper(title), muted, limit-250)
	p.text(r.Max.X-285, y+51, 20, false, label, accent, 247)
	if len(events) == 0 {
		p.text(x+185, y+140, 38, false, emptyAgendaText(status), white, limit-190)
		return
	}
	for index, event := range events {
		offset := index * 120
		eventAccent := accent
		if index == 1 {
			eventAccent = color.RGBA{107, 136, 222, 255}
		}
		p.rounded(image.Rect(x, y+105+offset, x+7, y+173+offset), 3, eventAccent)
		p.text(x+25, y+145+offset, 26, false, calendarDate(event.Start, now), muted, 130)
		p.text(x+185, y+140+offset, 38, false, eventTitle(event), white, limit-190)
		p.text(x+185, y+176+offset, 23, false, calendarEventDetail(event), muted, limit-190)
	}
}

func emptyAgendaText(status string) string {
	if status == "loading" {
		return "Henter aftaler …"
	}
	if status == "offline" {
		return "Kalenderen er offline"
	}
	return "Ingen kommende aftaler"
}

func eventTitle(event CalendarEvent) string {
	if event.Title == "" {
		return "Uden titel"
	}
	return event.Title
}

func calendarDate(start, now time.Time) string {
	if start.Year() == now.Year() && start.YearDay() == now.YearDay() {
		return "I DAG"
	}
	tomorrow := now.AddDate(0, 0, 1)
	if start.Year() == tomorrow.Year() && start.YearDay() == tomorrow.YearDay() {
		return "I MORGEN"
	}
	months := [...]string{"", "JAN", "FEB", "MAR", "APR", "MAJ", "JUN", "JUL", "AUG", "SEP", "OKT", "NOV", "DEC"}
	return fmt.Sprintf("%d %s", start.Day(), months[start.Month()])
}

func calendarEventDetail(event CalendarEvent) string {
	detail := event.Start.Format("15:04") + "–" + event.End.Format("15:04")
	if event.AllDay {
		detail = "Hele dagen"
	}
	if event.Location != "" {
		detail += " · " + event.Location
	}
	if event.Source != "" {
		detail += " · " + event.Source
	}
	return detail
}

func widgetLine(w Widget, index int, fallback string) string {
	if index < len(w.Lines) && w.Lines[index] != "" {
		return w.Lines[index]
	}
	return fallback
}

func (p *painter) clock(r image.Rectangle, now time.Time, w Widget, accent color.RGBA) {
	date := []string{"søndag", "mandag", "tirsdag", "onsdag", "torsdag", "fredag", "lørdag"}[now.Weekday()]
	month := []string{"", "januar", "februar", "marts", "april", "maj", "juni", "juli", "august", "september", "oktober", "november", "december"}[now.Month()]
	p.rounded(image.Rect(r.Min.X, r.Min.Y+18, r.Min.X+8, r.Min.Y+26), 4, accent)
	p.text(r.Min.X+22, r.Min.Y+36, 23, false, strings.ToUpper(fmt.Sprintf("%s %d. %s", date, now.Day(), month)), muted, r.Dx()-22)
	p.text(r.Min.X-8, r.Min.Y+248, 192, true, now.Format("15:04"), white, r.Dx())
	greeting := "God aften."
	switch {
	case now.Hour() < 5:
		greeting = "God nat."
	case now.Hour() < 12:
		greeting = "Godmorgen."
	case now.Hour() < 18:
		greeting = "God eftermiddag."
	}
	p.text(r.Min.X, r.Min.Y+314, 34, false, widgetLine(w, 0, greeting), muted, r.Dx())
}

func (p *painter) weather(r image.Rectangle, accent color.RGBA, w Widget, reading *WeatherReading, status string) {
	if status == "demo" {
		p.text(r.Max.X-180, r.Min.Y+36, 26, false, "● DEMO", accent, 180)
		p.text(r.Max.X-230, r.Min.Y+228, 82, false, widgetLine(w, 0, "6°"), white, 225)
		p.text(r.Max.X-320, r.Min.Y+285, 26, false, widgetLine(w, 1, "Eksempelby · skyet"), muted, 320)
		return
	}
	label := "● LIVE"
	if status == "stale" {
		label = "● FORÆLDET"
	} else if status == "loading" {
		label = "● HENTER"
	} else if status == "error" {
		label = "● OFFLINE"
	}
	p.text(r.Max.X-245, r.Min.Y+36, 23, false, label, accent, 245)
	if reading == nil {
		p.text(r.Max.X-330, r.Min.Y+228, 38, false, "Vejr afventer", white, 330)
		p.text(r.Max.X-320, r.Min.Y+285, 26, false, w.Weather.Name, muted, 320)
	} else {
		p.text(r.Max.X-230, r.Min.Y+228, 82, false, fmt.Sprintf("%d°", int(math.Round(reading.Temperature))), white, 225)
		place := strings.SplitN(reading.Location.Name, " · ", 2)[0]
		p.text(r.Max.X-320, r.Min.Y+285, 26, false, place+" · "+weatherDescription(reading.Code), muted, 320)
	}
	p.text(r.Max.X-320, r.Min.Y+327, 20, false, "Vejr: Open-Meteo · CC BY 4.0", muted, 320)
}

func (p *painter) widget(r image.Rectangle, w Widget, accent color.RGBA) {
	x, y, limit := r.Min.X+38, r.Min.Y, r.Dx()-76
	if r.Dy() <= 200 {
		p.compact(r, w, accent)
		return
	}
	p.rounded(image.Rect(r.Max.X-52, y+38, r.Max.X-42, y+48), 5, accent)
	titles := map[string]string{"agenda": "KOMMENDE", "tasks": "OPGAVER", "music": "SPILLER NU", "activity": "GITHUB & AMP", "spending": "AI-FORBRUG", "system": "SYSTEM"}
	title := titles[w.Type]
	if w.Title != "" {
		title = w.Title
	}
	p.text(x, y+53, 23, false, strings.ToUpper(title), muted, limit)
	switch w.Type {
	case "agenda":
		p.rounded(image.Rect(x, y+105, x+7, y+173), 3, accent)
		p.text(x+25, y+145, 26, false, widgetLine(w, 2, "15 DEC"), muted, 130)
		p.text(x+185, y+140, 38, false, widgetLine(w, 0, "Dialogmøde"), white, limit-190)
		p.text(x+185, y+176, 23, false, "Eksempelaftale", muted, limit-190)
		p.rounded(image.Rect(x, y+225, x+7, y+293), 3, color.RGBA{107, 136, 222, 255})
		p.text(x+25, y+265, 26, false, widgetLine(w, 3, "28 JAN"), muted, 130)
		p.text(x+185, y+260, 38, false, widgetLine(w, 1, "Fælles aktivitet"), white, limit-190)
		p.text(x+185, y+296, 23, false, "Eksempelaftale", muted, limit-190)
	case "tasks":
		p.text(x, y+139, 38, false, "○  "+widgetLine(w, 0, "Skriv oplæg til mødet"), white, limit)
		p.text(x, y+219, 38, false, "○  "+widgetLine(w, 1, "Gennemgå noter"), white, limit)
		p.text(x, y+299, 38, false, "○  "+widgetLine(w, 2, "Send opfølgning"), white, limit)
	case "music":
		p.text(x, y+152, 44, false, widgetLine(w, 0, "Stille aftener"), white, limit)
		p.text(x, y+214, 29, false, widgetLine(w, 1, "Demoartist"), muted, limit)
	case "activity":
		p.text(x, y+150, 52, false, widgetLine(w, 0, "Ingen aktivitet"), white, limit)
		p.text(x, y+214, 29, false, widgetLine(w, 1, "Ingen konto tilsluttet"), muted, limit)
	case "spending":
		p.text(x, y+166, 72, true, widgetLine(w, 0, "Ingen data"), white, limit)
		p.text(x, y+226, 29, false, widgetLine(w, 1, "Ingen konto tilsluttet"), muted, limit)
	case "system":
		p.text(x, y+166, 52, false, widgetLine(w, 0, "Ingen live-status"), white, limit)
	}
}

func (p *painter) compact(r image.Rectangle, w Widget, accent color.RGBA) {
	x, y := r.Min.X+30, r.Min.Y+27
	p.rounded(image.Rect(r.Max.X-40, r.Min.Y+28, r.Max.X-30, r.Min.Y+38), 5, accent)
	switch w.Type {
	case "music":
		p.rounded(image.Rect(x, y, x+118, y+118), 13, color.RGBA{129, 91, 76, 255})
		p.text(x+145, y+50, 38, false, widgetLine(w, 0, "Stille aftener"), white, r.Dx()-175)
		p.text(x+145, y+90, 26, false, widgetLine(w, 1, "Demoartist · eksempel, ikke live"), muted, r.Dx()-175)
	case "system":
		p.text(x, y+47, 34, false, widgetLine(w, 0, "Systemstatus"), white, r.Dx()-60)
		p.text(x, y+95, 26, false, widgetLine(w, 1, "Ingen live-status"), muted, r.Dx()-60)
	default:
		label := w.Type
		if w.Title != "" {
			label = w.Title
		}
		p.text(x, y+52, 38, false, widgetLine(w, 0, label), white, r.Dx()-60)
		p.text(x, y+100, 26, false, widgetLine(w, 1, "Ingen live-data"), muted, r.Dx()-60)
	}
}
