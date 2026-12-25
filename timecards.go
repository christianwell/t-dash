package main

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"
	_ "time/tzdata"
)

func focusState(timer *FocusTimer, now time.Time) (string, string, float64) {
	if timer == nil {
		timer = &FocusTimer{Minutes: 25}
	}
	total := int64(timer.Minutes) * 60
	if total <= 0 {
		total = 25 * 60
	}
	left, state := total, "Klar"
	if timer.Until > 0 {
		left = max(0, min(total, timer.Until-now.Unix()))
		state = "I gang"
		if left == 0 {
			state = "Færdig"
		}
	} else if timer.Remaining > 0 {
		left, state = min(total, int64(timer.Remaining)), "På pause"
	}
	return fmt.Sprintf("%02d:%02d", left/60, left%60), state, float64(total-left) / float64(total)
}

func worldClockText(w Widget, now time.Time) (city, value, detail string) {
	zone := widgetLine(w, 0, "America/New_York")
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return "Verdensur", "—", "Ukendt tidszone"
	}
	local := now.In(loc)
	copenhagen, _ := time.LoadLocation("Europe/Copenhagen")
	_, here := now.In(copenhagen).Zone()
	_, there := local.Zone()
	minutes := (there - here) / 60
	sign := "+"
	if minutes < 0 {
		sign, minutes = "−", -minutes
	}
	city = strings.ReplaceAll(zone[strings.LastIndex(zone, "/")+1:], "_", " ")
	detail = fmt.Sprintf("%s · %s%d:%02d i forhold til København", local.Format("02.01."), sign, minutes/60, minutes%60)
	return city, local.Format("15:04"), detail
}

func nextEventText(calendar *calendarService, now time.Time) (status, value, detail string) {
	var events []CalendarEvent
	status = "disconnected"
	if calendar != nil {
		events, status = calendar.upcoming(now, true)
	}
	if status == "disconnected" {
		return "DEMO", "Om 30 min", now.Add(30*time.Minute).Format("15:04") + " · Teammøde"
	}
	label := map[string]string{"live": "LIVE", "offline": "OFFLINE", "loading": "HENTER", "stale": "FORÆLDET"}[status]
	if len(events) == 0 {
		detail = emptyAgendaText(status)
		if status == "live" || status == "stale" {
			detail = "Ingen aftaler med klokkeslæt"
		}
		return label, "—", detail
	}
	event := events[0]
	minutes := int((event.Start.Sub(now) + time.Minute - 1) / time.Minute)
	switch {
	case minutes >= 1440:
		value = fmt.Sprintf("Om %d d %d t", minutes/1440, minutes/60%24)
	case minutes >= 60:
		value = fmt.Sprintf("Om %d t %d min", minutes/60, minutes%60)
	default:
		value = fmt.Sprintf("Om %d min", minutes)
	}
	return label, value, calendarDate(event.Start, now) + event.Start.Format(" 15:04 · ") + eventTitle(event)
}

func (p *painter) timeCard(r image.Rectangle, now time.Time, w Widget, accent color.RGBA, calendar *calendarService) {
	title := w.Title
	var status, value, detail string
	var progress float64
	switch w.Type {
	case "weekend":
		if title == "" {
			title = "Til weekend"
		}
		clock := widgetLine(w, 0, "14:30")
		end, _ := time.Parse("15:04", clock)
		friday := time.Date(now.Year(), now.Month(), now.Day()+int(time.Friday-now.Weekday()), end.Hour(), end.Minute(), 0, 0, now.Location())
		if now.Weekday() == time.Sunday || !now.Before(friday) {
			value, detail = "Weekend!", "God fornøjelse"
		} else {
			minutes := int((friday.Sub(now) + time.Minute - 1) / time.Minute)
			value, detail = fmt.Sprintf("%d t %02d min", minutes/60, minutes%60), "Fredag kl. "+clock
		}
	case "worldclock":
		city, clock, date := worldClockText(w, now)
		if title == "" || strings.EqualFold(title, "Verdensur") {
			title = city
		} else if !strings.EqualFold(title, city) {
			title = city + " · " + title
		}
		value, detail = clock, date
	case "focus":
		if title == "" {
			title = "Fokus"
		}
		value, detail, progress = focusState(w.Focus, now)
		detail = "Pomodoro · " + detail
	case "nextevent":
		if title == "" {
			title = "Næste aftale"
		}
		status, value, detail = nextEventText(calendar, now)
	}
	p.rounded(r, 20, card)
	x, y, limit := r.Min.X+30, r.Min.Y, r.Dx()-60
	valueY, detailY, size, detailSize := r.Dy()/2+14, r.Dy()/2+74, 82, 29
	if w.Type == "nextevent" || w.Type == "weekend" {
		size = 52
	}
	if r.Dy() <= 200 {
		valueY, detailY, size, detailSize = 99, 137, 52, 23
		if w.Type == "nextevent" {
			size = 38
		}
	}
	titleWidth := limit
	if status != "" {
		titleWidth -= 140
		p.text(x+limit-120, y+42, 20, false, status, accent, 120)
	}
	p.text(x, y+43, 23, false, strings.ToUpper(title), accent, titleWidth)
	p.text(x, y+valueY, size, true, value, white, limit)
	p.text(x, y+detailY, detailSize, false, detail, muted, limit)
	if w.Type == "focus" {
		bar := image.Rect(x, r.Max.Y-24, x+limit, r.Max.Y-17)
		p.rounded(bar, 3, background)
		bar.Max.X = x + int(progress*float64(limit))
		if bar.Dx() > 0 {
			p.rounded(bar, min(3, float32(bar.Dx())/2), accent)
		}
	}
}
