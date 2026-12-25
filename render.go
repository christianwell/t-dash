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

	imagedraw "golang.org/x/image/draw"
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

func roundedRasterizer(width, height int, radius float32) *vector.Rasterizer {
	v := vector.NewRasterizer(width, height)
	w, h := float32(width), float32(height)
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
	return v
}

func (p *painter) rounded(r image.Rectangle, radius float32, c color.Color) {
	if r.Empty() {
		return
	}
	roundedRasterizer(r.Dx(), r.Dy(), radius).Draw(p.img, r, image.NewUniform(c), image.Point{})
}

func (p *painter) artwork(r image.Rectangle, source image.Image) {
	if r.Empty() || source == nil {
		return
	}
	scaled := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	imagedraw.CatmullRom.Scale(scaled, scaled.Bounds(), source, source.Bounds(), imagedraw.Src, nil)
	mask := image.NewAlpha(scaled.Bounds())
	roundedRasterizer(r.Dx(), r.Dy(), 7).Draw(mask, mask.Bounds(), image.NewUniform(color.White), image.Point{})
	draw.DrawMask(p.img, r, scaled, image.Point{}, mask, image.Point{}, draw.Over)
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

type renderServices struct {
	dc        *dcService
	weather   *weatherService
	spotify   *spotifyService
	calendar  *calendarService
	system    *systemService
	hackatime *hackatimeService
	usage     *aiUsageService
	codex     *codexService
}

func (p *painter) render(layout Layout, now time.Time) {
	p.renderWithServices(layout, now, renderServices{})
}

func (p *painter) renderWithServices(layout Layout, now time.Time, services renderServices) {
	p.rect(p.img.Bounds(), background)
	p.text(64, 1050, 23, false, "DashboardOS · Live data mærkes LIVE · Demodata kan redigeres", muted, 1300)
	for _, w := range layout.Widgets {
		w, _ = services.visible(w, layout, now)
		r := bounds(w)
		accent := parseColor(w.Accent)
		switch w.Type {
		case "clock":
			p.clock(r, now, w, accent)
		case "month":
			p.month(r, now, w, accent)
		case "countdown":
			p.countdown(r, now, w, accent)
		case "dcmap", "dcrealty":
			p.dcCard(r, now, w, accent, services.dc)
		case "rain", "sunlight":
			p.forecast(r, now, w, accent, layout, services.weather)
		case "nextevent", "worldclock", "focus", "weekend":
			p.timeCard(r, now, w, accent, services.calendar)
		case "weather":
			var reading *WeatherReading
			status := "demo"
			if services.weather != nil {
				reading, status = services.weather.state(w.Weather)
			} else if w.Weather != nil {
				status = "loading"
			}
			p.weather(r, accent, w, reading, status)
		case "agenda":
			p.rounded(r, 20, card)
			if services.calendar == nil {
				p.widget(r, w, accent)
			} else {
				events, status := services.calendar.snapshot(now)
				p.agenda(r, w, accent, events, status, now)
			}
		case "music":
			radius := float32(20)
			if r.Dy() <= 200 {
				radius = 12
			}
			p.rounded(r, radius, card)
			var track *spotifyTrack
			status := "disconnected"
			if services.spotify != nil {
				track, status = services.spotify.snapshot()
			}
			p.music(r, w, accent, track, status)
		case "system":
			p.rounded(r, 20, card)
			if services.system == nil {
				p.widget(r, w, accent)
			} else {
				reading, status := services.system.snapshot()
				p.system(r, w, accent, reading, status)
			}
		case "activity":
			p.rounded(r, 20, card)
			hackatime := hackatimeSnapshot{Status: "disconnected"}
			if services.hackatime != nil {
				hackatime = services.hackatime.snapshot()
			}
			p.projects(r, w, accent, hackatime)
		case "spending":
			p.rounded(r, 20, card)
			usage := aiUsageSnapshot{Status: "disconnected"}
			if services.usage != nil {
				usage = services.usage.snapshot()
			}
			codex := codexSnapshot{Status: "disconnected"}
			if services.codex != nil {
				codex = services.codex.snapshot()
			}
			p.aiUsage(r, w, accent, usage, codex, now)
		default:
			p.rounded(r, 20, card)
			p.widget(r, w, accent)
		}
	}
}

func (p *painter) music(r image.Rectangle, w Widget, accent color.RGBA, track *spotifyTrack, status string) {
	label, title, artist := "SPOTIFY · DEMO", widgetLine(w, 0, "Stille aftener"), widgetLine(w, 1, "Demoartist · eksempel, ikke live")
	switch status {
	case "live":
		label = "SPOTIFY · LIVE"
		if track != nil {
			title, artist = track.Title, track.Artist
		}
	case "idle":
		label, title, artist = "SPOTIFY", "Intet spiller lige nu", "Start musik på en af dine enheder"
	case "loading":
		label, title, artist = "SPOTIFY", "Henter musik …", ""
	case "offline":
		label, title, artist = "SPOTIFY · OFFLINE", "Musik ikke tilgængelig", "Prøver igen om lidt"
	case "reauthorize":
		label, title, artist = "SPOTIFY · OFFLINE", "Forbind Spotify igen", "Åbn editoren på din computer"
	}
	if r.Dy() <= 200 {
		x, y := r.Min.X, r.Min.Y
		artBounds := image.Rect(x+15, y+18, x+147, y+150)
		if track != nil && track.Artwork != nil {
			p.artwork(artBounds, track.Artwork)
		} else {
			p.rounded(artBounds, 7, color.RGBA{42, 57, 50, 255})
			p.rounded(image.Rect(x+93, y+50, x+100, y+112), 3, accent)
			p.rounded(image.Rect(x+93, y+50, x+122, y+58), 3, accent)
			p.rounded(image.Rect(x+68, y+99, x+97, y+124), 14, accent)
		}

		contentX := x + 155
		p.rounded(image.Rect(contentX, y+32, contentX+13, y+45), 7, accent)
		p.text(contentX+22, y+45, 20, false, label, accent, r.Max.X-contentX-52)

		progressMs, durationMs := int64(0), int64(0)
		if track != nil {
			progressMs, durationMs = track.ProgressMs, track.DurationMs
		} else if status == "disconnected" {
			durationMs = 142000
		}
		showProgress := durationMs > 0 && (status == "live" || status == "disconnected")
		textLimit := r.Max.X - contentX - 30
		progressX, progressWidth := contentX+400, 282
		progressY, timeY := 107, 134
		if showProgress {
			right := r.Max.X - 30
			if r.Dx() < 800 {
				progressX, progressWidth = contentX, right-contentX
				progressY, timeY = 146, 166
			} else {
				if progressX+progressWidth > right {
					progressX = right - progressWidth
				}
				if progressX < contentX+180 {
					progressX = contentX + 180
					progressWidth = right - progressX
				}
				textLimit = progressX - contentX - 30
			}
		}
		p.text(contentX, y+92, 34, false, title, white, textLimit)
		p.text(contentX, y+126, 23, false, artist, muted, textLimit)
		if !showProgress {
			return
		}

		progressMs = max(0, min(progressMs, durationMs))
		p.rounded(image.Rect(progressX, y+progressY, progressX+progressWidth, y+progressY+3), 2, color.RGBA{87, 87, 98, 255})
		if elapsedWidth := int(math.Round(float64(progressWidth) * float64(progressMs) / float64(durationMs))); elapsedWidth > 0 {
			p.rounded(image.Rect(progressX, y+progressY, progressX+elapsedWidth, y+progressY+3), 2, accent)
		}
		times := playbackTime(progressMs) + " / " + playbackTime(durationMs)
		timeWidth := font.MeasureString(p.faces["Regular20"], times).Ceil()
		timeX := progressX + (progressWidth-timeWidth)/2
		if timeWidth > progressWidth {
			timeX = progressX
		}
		p.text(timeX, y+timeY, 20, false, times, muted, progressWidth)
		return
	}
	x, y := r.Min.X+38, r.Min.Y
	p.text(x, y+53, 23, false, "● "+label, accent, r.Dx()-76)
	p.text(x, y+152, 44, false, title, white, r.Dx()-76)
	p.text(x, y+214, 29, false, artist, muted, r.Dx()-76)
}

func playbackTime(milliseconds int64) string {
	seconds := max(milliseconds/1000, 0)
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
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

func contentLines(w Widget) []string {
	lines := make([]string, 0, len(w.Lines))
	for _, line := range w.Lines {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func taskLines(w Widget) ([]string, bool) {
	if w.Lines == nil {
		return []string{"Skriv oplæg til mødet", "Gennemgå noter", "Send opfølgning"}, true
	}
	return contentLines(w), false
}

func decimal(value float64) string {
	return strings.Replace(fmt.Sprintf("%.1f", value), ".", ",", 1)
}

func uptimeText(seconds int64) string {
	if seconds < 3600 {
		return fmt.Sprintf("Oppe %d min", seconds/60)
	}
	if seconds < 48*3600 {
		hours := seconds / 3600
		if hours == 1 {
			return "Oppe 1 time"
		}
		return fmt.Sprintf("Oppe %d timer", hours)
	}
	days := seconds / (24 * 3600)
	if days == 1 {
		return "Oppe 1 dag"
	}
	return fmt.Sprintf("Oppe %d dage", days)
}

func (p *painter) system(r image.Rectangle, w Widget, accent color.RGBA, reading SystemReading, status string) {
	x, y, limit := r.Min.X+30, r.Min.Y+24, r.Dx()-60
	label := "● SYSTEM · LIVE"
	if status != "live" {
		label = "● SYSTEM · OFFLINE"
	}
	p.text(x, y+22, 20, false, label, accent, limit)
	if status != "live" {
		p.text(x, y+76, 34, false, "Systemstatus utilgængelig", white, limit)
		p.text(x, y+116, 23, false, "Pi’ens målinger kunne ikke læses", muted, limit)
		return
	}
	temperature := "-- °C"
	if reading.TemperatureC != nil {
		temperature = fmt.Sprintf("%d °C", int(math.Round(*reading.TemperatureC)))
	}
	memory := fmt.Sprintf("%s / %s GB RAM", decimal(float64(reading.MemoryUsedMB)/1024), decimal(float64(reading.MemoryTotalMB)/1024))
	load := "Belastning " + decimal(reading.Load1)
	if r.Dy() <= 200 {
		p.text(x, y+74, 34, false, temperature+" · "+memory, white, limit)
		p.text(x, y+116, 23, false, load+" · "+uptimeText(reading.UptimeSeconds), muted, limit)
		return
	}
	p.text(x, y+126, 52, false, temperature+" · "+memory, white, limit)
	p.text(x, y+183, 29, false, load, muted, limit)
	p.text(x, y+229, 26, false, uptimeText(reading.UptimeSeconds), muted, limit)
	p.text(x, y+275, 23, false, reading.Architecture+" · DashboardOS "+reading.Version, muted, limit)
}

func codingDuration(seconds int64) string {
	if seconds < 3600 {
		return fmt.Sprintf("%d min", max(seconds/60, 0))
	}
	hours := seconds / 3600
	minutes := seconds / 60 % 60
	if minutes == 0 {
		return fmt.Sprintf("%d t", hours)
	}
	return fmt.Sprintf("%d t %d min", hours, minutes)
}

func (p *painter) projects(r image.Rectangle, w Widget, accent color.RGBA, hackatime hackatimeSnapshot) {
	title := w.Title
	if title == "" {
		title = "PROJEKTER"
	}
	if hackatime.Status != "disconnected" {
		title += " · " + map[string]string{"live": "LIVE", "stale": "FORÆLDET", "offline": "OFFLINE", "loading": "HENTER", "reauthorize": "FORBIND IGEN"}[hackatime.Status]
	}
	primary, secondary := "Forbind Hackatime", "Se dagens kodetid og seneste projekt"
	if hackatime.Status != "disconnected" {
		primary, secondary = "Henter kodetid …", ""
		if !hackatime.Reading.UpdatedAt.IsZero() {
			primary = codingDuration(hackatime.Reading.TodaySeconds) + " i dag"
			if hackatime.Reading.Project != "" {
				primary = codingDuration(hackatime.Reading.TodaySeconds) + " · " + hackatime.Reading.Project
			}
			if hackatime.Active {
				primary += " · NU"
			}
		}
	}
	x, y, limit := r.Min.X+30, r.Min.Y+24, r.Dx()-60
	p.text(x, y+22, 20, false, strings.ToUpper(title), accent, limit)
	if r.Dy() <= 200 {
		p.text(x, y+74, 34, false, primary, white, limit)
		p.text(x, y+116, 23, false, secondary, muted, limit)
		return
	}
	p.text(x, y+126, 52, false, primary, white, limit)
	p.text(x, y+183, 29, false, secondary, muted, limit)
	if hackatime.Reading.Editor != "" {
		p.text(x, y+229, 23, false, hackatime.Reading.Editor, muted, limit)
	}
}

func usd(value float64) string {
	return "$" + strings.Replace(fmt.Sprintf("%.2f", value), ".", ",", 1)
}

func codexCountdown(d time.Duration) string {
	minutes := int64(math.Ceil(d.Minutes()))
	if minutes >= 1440 {
		return fmt.Sprintf("%d d %d t", minutes/1440, minutes/60%24)
	}
	return codingDuration(minutes * 60)
}

func (p *painter) quotaRing(x, y, diameter, left int, accent color.RGBA) {
	ink := white
	if left <= 10 {
		accent = color.RGBA{255, 145, 139, 255}
		ink = accent
	} else if left <= 25 {
		accent = color.RGBA{255, 203, 121, 255}
		ink = accent
	}
	r := image.Rect(x, y, x+diameter, y+diameter)
	radius := float32(diameter) / 2
	arc := func(percent int, c color.RGBA) {
		v := vector.NewRasterizer(diameter, diameter)
		v.MoveTo(radius, 0)
		for i := 1; i <= percent; i++ {
			s, cos := math.Sincos(float64(i) * math.Pi / 50)
			v.LineTo(radius+radius*float32(s), radius-radius*float32(cos))
		}
		for i := percent; i >= 0; i-- {
			s, cos := math.Sincos(float64(i) * math.Pi / 50)
			v.LineTo(radius+radius*0.85*float32(s), radius-radius*0.85*float32(cos))
		}
		v.ClosePath()
		v.Draw(p.img, r, image.NewUniform(c), image.Point{})
	}
	arc(100, color.RGBA{60, 64, 71, 255})
	if left > 0 {
		arc(left, accent)
	}
	size := 29
	if diameter > 100 {
		size = 44
	} else if left == 100 {
		size = 26
	}
	value := fmt.Sprintf("%d%%", left)
	width := font.MeasureString(p.faces[fmt.Sprintf("Bold%d", size)], value).Ceil()
	p.text(x+(diameter-width)/2, y+diameter/2+size/3, size, true, value, ink, diameter)
}

func (p *painter) codexQuota(r image.Rectangle, title string, accent color.RGBA, reading codexReading, usage aiUsageSnapshot, now time.Time) {
	x, y, limit := r.Min.X+30, r.Min.Y, r.Dx()-60
	if title == "" {
		title = "Codex"
	} else if !strings.Contains(strings.ToLower(title), "codex") {
		title += " · Codex"
	}
	headingWidth := limit
	if usage.Status == "live" {
		credit := "Gateway " + usd(usage.Reading.Balance)
		if usage.Reading.HasTokenPass {
			credit = "Token Pass · ukendt"
			if usage.Reading.TokenPassRemaining != nil {
				credit = "Token Pass " + usd(*usage.Reading.TokenPassRemaining)
			}
		}
		width := min(limit/2, font.MeasureString(p.faces["Regular20"], credit).Ceil())
		p.text(x+limit-width, y+40, 20, false, credit, muted, width)
		headingWidth -= width + 18
	}
	const label = " · TILBAGE · LIVE"
	title = strings.ToUpper(title)
	titleWidth := min(headingWidth-font.MeasureString(p.faces["Regular20"], label).Ceil(), font.MeasureString(p.faces["Regular20"], title).Ceil())
	p.text(x, y+40, 20, false, title, accent, titleWidth)
	p.text(x+titleWidth, y+40, 20, false, label, accent, headingWidth-titleWidth)
	column := limit
	if reading.Primary != nil && reading.Secondary != nil {
		column = (limit - 32) / 2
	}
	tall := r.Dy() > 200
	for _, window := range []*codexWindow{reading.Primary, reading.Secondary} {
		if window == nil {
			continue
		}
		period := codingDuration(int64(window.WindowDurationMins) * 60)
		switch window.WindowDurationMins {
		case 300:
			period = "5 timer"
		case 10080:
			period = "Uge"
		}
		if !now.Before(window.ResetsAt) {
			p.text(x, y+94, 26, true, period, white, column)
			p.text(x, y+130, 20, false, "Afventer nye tal", muted, column)
		} else if tall {
			p.quotaRing(x, y+74, 148, 100-window.UsedPercent, accent)
			p.text(x, y+266, 29, true, period, white, column)
			p.text(x, y+300, 20, false, "Nulstilles om "+codexCountdown(window.ResetsAt.Sub(now)), muted, column)
			p.text(x, y+330, 20, false, window.ResetsAt.In(now.Location()).Format("02/01 kl. 15:04"), muted, column)
		} else {
			p.quotaRing(x, y+58, 96, 100-window.UsedPercent, accent)
			p.text(x+110, y+86, 26, true, period, white, column-110)
			p.text(x+110, y+114, 20, false, "Nulstilles om", muted, column-110)
			p.text(x+110, y+140, 20, false, codexCountdown(window.ResetsAt.Sub(now)), muted, column-110)
		}
		x += column + 32
	}
}

func (p *painter) aiUsage(r image.Rectangle, w Widget, accent color.RGBA, usage aiUsageSnapshot, codex codexSnapshot, now time.Time) {
	if codex.Status == "live" {
		p.codexQuota(r, w.Title, accent, codex.Reading, usage, now)
		return
	}
	title := w.Title
	if title == "" {
		title = "AI-FORBRUG"
	}
	label := ""
	status := usage.Status
	if codex.Status != "disconnected" {
		status = codex.Status
	}
	switch status {
	case "live":
		label = "LIVE"
	case "stale":
		label = "FORÆLDET"
	case "offline":
		label = "OFFLINE"
	case "loading":
		label = "HENTER"
	case "reauthorize":
		label = "FORBIND IGEN"
	}
	if label != "" {
		title += " · " + label
	}
	primary, secondary := "Forbind AI Gateway", "Token Pass og saldo vises her"
	if usage.Status != "disconnected" {
		primary, secondary = "Henter AI-forbrug …", ""
		if !usage.Reading.UpdatedAt.IsZero() {
			reading := usage.Reading
			primary = "AI Gateway · " + usd(reading.Balance)
			secondary = "Intet aktivt Token Pass"
			if reading.HasTokenPass {
				primary = "Token Pass · saldo ukendt"
				if reading.TokenPassRemaining != nil {
					primary = "Token Pass · " + usd(*reading.TokenPassRemaining)
				}
				secondary = "Gateway · " + usd(reading.Balance)
				if !reading.TokenPassResetsAt.IsZero() {
					secondary = "Nulstilles " + reading.TokenPassResetsAt.In(now.Location()).Format("2/1 kl. 15:04")
				}
			}
		}
		if usage.Status == "reauthorize" {
			primary, secondary = "Forbind AI Gateway igen", "Nøglen blev ikke accepteret"
		}
	}
	if codex.Status != "disconnected" {
		primary, secondary = "Codex-data utilgængelige", "Åbn Codex på din computer"
		if codex.Status == "stale" {
			primary, secondary = "Codex · forældet", "Computeren synkroniserer ikke"
		}
	}
	x, y, limit := r.Min.X+30, r.Min.Y+24, r.Dx()-60
	p.text(x, y+22, 20, false, strings.ToUpper(title), accent, limit)
	if r.Dy() <= 200 {
		p.text(x, y+74, 34, false, primary, white, limit)
		p.text(x, y+116, 23, false, secondary, muted, limit)
		return
	}
	p.text(x, y+126, 52, false, primary, white, limit)
	p.text(x, y+183, 29, false, secondary, muted, limit)
	if !usage.Reading.UpdatedAt.IsZero() {
		bottom := "Gateway · " + usd(usage.Reading.Balance)
		if codex.Status == "disconnected" {
			bottom = "Samlet forbrug · " + usd(usage.Reading.TotalUsed)
		}
		p.text(x, y+229, 23, false, bottom, muted, limit)
	}
}

func (p *painter) month(r image.Rectangle, now time.Time, w Widget, accent color.RGBA) {
	p.rounded(r, 20, card)
	x, y, limit := r.Min.X+30, r.Min.Y, r.Dx()-60
	compact := r.Dy() <= 200
	month := []string{"januar", "februar", "marts", "april", "maj", "juni", "juli", "august", "september", "oktober", "november", "december"}[now.Month()-1]
	_, week := now.ISOWeek()
	title := fmt.Sprintf("%s %d", month, now.Year())
	if compact {
		title = fmt.Sprintf("%s · uge %d", month, week)
	}
	if w.Title != "" {
		title = w.Title + " · " + title
	}
	headerY, dayY, step := 53, 132, 35
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	offset := (int(first.Weekday()) + 6) % 7
	count := first.AddDate(0, 1, -1).Day()
	if compact {
		headerY, dayY = 37, 123
		first = now.AddDate(0, 0, -(int(now.Weekday())+6)%7)
		offset, count = 0, 7
	}
	p.text(x, y+headerY, 23, false, strings.ToUpper(title), accent, limit)
	cell := limit / 7
	for i, day := range []string{"MA", "TI", "ON", "TO", "FR", "LØ", "SØ"} {
		p.text(x+i*cell+8, y+dayY-37, 20, false, day, muted, cell-8)
	}
	for i := 0; i < count; i++ {
		date := first.AddDate(0, 0, i)
		col, row := (offset+i)%7, (offset+i)/7
		dx, dy := x+col*cell, y+dayY+row*step
		ink := white
		if date.Day() == now.Day() && date.Month() == now.Month() && date.Year() == now.Year() {
			p.rounded(image.Rect(dx, dy-27, dx+cell-6, dy+7), 8, accent)
			ink = background
		} else if date.Month() != now.Month() {
			ink = muted
		}
		p.text(dx+8, dy, 23, false, fmt.Sprint(date.Day()), ink, cell-12)
	}
}

func countdownText(w Widget, now time.Time) (string, string) {
	date := widgetLine(w, 0, "")
	if date == "" {
		return "Vælg en dato", "Indstil datoen i editoren"
	}
	target, err := time.Parse("2006-01-02", date)
	if err != nil {
		return "Ugyldig dato", "Brug ÅÅÅÅ-MM-DD"
	}
	// Compare civil dates in UTC so a 23- or 25-hour Copenhagen day still counts as one day.
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	days := (target.Unix() - today.Unix()) / 86400
	label := "I dag"
	switch {
	case days == 1:
		label = "I morgen"
	case days > 1:
		label = fmt.Sprintf("%d dage", days)
	case days == -1:
		label = "For 1 dag siden"
	case days < -1:
		label = fmt.Sprintf("For %d dage siden", -days)
	}
	return label, target.Format("02.01.2006")
}

func (p *painter) countdown(r image.Rectangle, now time.Time, w Widget, accent color.RGBA) {
	p.rounded(r, 20, card)
	x, y, limit := r.Min.X+30, r.Min.Y, r.Dx()-60
	title := w.Title
	if title == "" {
		title = "Nedtælling"
	}
	label, date := countdownText(w, now)
	valueY, dateY, size := 180, 240, 52
	if r.Dy() <= 200 {
		valueY, dateY, size = 102, 144, 34
	}
	p.text(x, y+43, 23, false, strings.ToUpper(title), accent, limit)
	p.text(x, y+valueY, size, true, label, white, limit)
	p.text(x, y+dateY, 26, false, date, muted, limit)
}

func (p *painter) widget(r image.Rectangle, w Widget, accent color.RGBA) {
	x, y, limit := r.Min.X+38, r.Min.Y, r.Dx()-76
	if r.Dy() <= 200 {
		p.compact(r, w, accent)
		return
	}
	p.rounded(image.Rect(r.Max.X-52, y+38, r.Max.X-42, y+48), 5, accent)
	titles := map[string]string{"agenda": "KOMMENDE", "tasks": "OPGAVER", "note": "NOTER", "system": "SYSTEM"}
	title := titles[w.Type]
	if w.Title != "" {
		title = w.Title
	}
	if w.Type == "tasks" && w.Lines == nil {
		title += " · DEMO"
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
		lines, _ := taskLines(w)
		if len(lines) == 0 {
			p.text(x, y+139, 38, false, "Ingen opgaver", white, limit)
			p.text(x, y+190, 26, false, "Tilføj fra editoren eller en MCP-assistent", muted, limit)
		}
		for index, line := range lines {
			p.text(x, y+112+index*48, 31, false, "○  "+line, white, limit)
		}
	case "note":
		lines := contentLines(w)
		if len(lines) == 0 {
			p.text(x, y+139, 38, false, "Ingen noter", white, limit)
		}
		for index, line := range lines {
			p.text(x, y+112+index*48, 31, false, line, white, limit)
		}
	case "system":
		p.text(x, y+166, 52, false, widgetLine(w, 0, "Ingen live-status"), white, limit)
	}
}

func (p *painter) compact(r image.Rectangle, w Widget, accent color.RGBA) {
	x, y := r.Min.X+30, r.Min.Y+27
	p.rounded(image.Rect(r.Max.X-40, r.Min.Y+28, r.Max.X-30, r.Min.Y+38), 5, accent)
	switch w.Type {
	case "system":
		p.text(x, y+47, 34, false, widgetLine(w, 0, "Systemstatus"), white, r.Dx()-60)
		p.text(x, y+95, 26, false, widgetLine(w, 1, "Ingen live-status"), muted, r.Dx()-60)
	case "tasks", "note":
		label := "NOTER"
		if w.Type == "tasks" {
			label = "OPGAVER"
		}
		if w.Title != "" {
			label = w.Title
		}
		if w.Type == "tasks" && w.Lines == nil {
			label += " · DEMO"
		}
		lines := contentLines(w)
		if w.Type == "tasks" {
			lines, _ = taskLines(w)
		}
		if len(lines) > 2 {
			label += fmt.Sprintf(" · +%d", len(lines)-2)
		}
		p.text(x, y+18, 20, false, strings.ToUpper(label), accent, r.Dx()-60)
		if len(lines) == 0 {
			p.text(x, y+78, 34, false, "Intet at vise", white, r.Dx()-60)
			return
		}
		for index, line := range lines[:min(len(lines), 2)] {
			size := 34
			if index == 1 {
				size = 23
			}
			if w.Type == "tasks" {
				line = "○  " + line
			}
			p.text(x, y+70+index*42, size, false, line, white, r.Dx()-60)
		}
	default:
		label := w.Type
		if w.Title != "" {
			label = w.Title
		}
		p.text(x, y+52, 38, false, widgetLine(w, 0, label), white, r.Dx()-60)
		p.text(x, y+100, 26, false, widgetLine(w, 1, "Ingen live-data"), muted, r.Dx()-60)
	}
}
