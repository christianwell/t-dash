package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"
)

// Immutable once published with the current observation. Null amounts are unknown, not dry.
type weatherForecast struct {
	Hourly struct {
		Time          []int64
		Rain, Showers []*float64
	}
	Daily struct {
		Sunrise, Sunset []int64
	}
}

func demoForecast(now time.Time) *weatherForecast {
	f := new(weatherForecast)
	for i, mm := range []float64{0, 0, .3, 1.2, .6, .1, 0, 0, 0, .4, .2, 0} {
		f.Hourly.Time = append(f.Hourly.Time, now.Truncate(time.Hour).Add(time.Duration(i+1)*time.Hour).Unix())
		f.Hourly.Rain = append(f.Hourly.Rain, &mm)
		f.Hourly.Showers = append(f.Hourly.Showers, new(float64))
	}
	y, m, d := now.Date()
	f.Daily.Sunrise = []int64{time.Date(y, m, d, 6, 24, 0, 0, now.Location()).Unix()}
	f.Daily.Sunset = []int64{time.Date(y, m, d, 20, 36, 0, 0, now.Location()).Unix()}
	return f
}

func forecastState(layout Layout, weather *weatherService, now time.Time) (*weatherForecast, string) {
	for _, w := range layout.Widgets {
		if w.Type != "weather" || w.Weather == nil {
			continue
		}
		if weather == nil {
			return nil, "loading"
		}
		reading, status := weather.state(w.Weather)
		if reading == nil {
			return nil, status
		}
		if reading.forecast == nil && status == "live" {
			return nil, "loading"
		}
		return reading.forecast, status
	}
	return demoForecast(now), "demo"
}

// Open-Meteo reports accumulation for the hour ENDING at each timestamp.
func (f *weatherForecast) rainHours(now time.Time) []float64 {
	h := f.Hourly
	if len(h.Time) != len(h.Rain) || len(h.Time) != len(h.Showers) {
		return nil
	}
	start := now.Truncate(time.Hour).Unix()
	var hours []float64
	for i, end := range h.Time {
		if end <= start {
			continue
		}
		if end != start+int64(len(hours)+1)*3600 || h.Rain[i] == nil || h.Showers[i] == nil || *h.Rain[i] < 0 || *h.Showers[i] < 0 {
			break
		}
		hours = append(hours, *h.Rain[i]+*h.Showers[i])
		if len(hours) == 12 {
			break
		}
	}
	return hours
}

func rainWindow(start time.Time, hours []float64) string {
	for i, mm := range hours {
		if mm == 0 {
			continue
		}
		j := i + 1
		for j < len(hours) && hours[j] > 0 {
			j++
		}
		from := start.Add(time.Duration(i) * time.Hour).Format("15:04")
		if i == 0 {
			from = "Nu"
		}
		if j == len(hours) {
			return from + " →"
		}
		return from + "–" + start.Add(time.Duration(j)*time.Hour).Format("15:04")
	}
	return fmt.Sprintf("Regnfrit · %d t", len(hours))
}

func (f *weatherForecast) daylight(now time.Time) (rise, set time.Time, left time.Duration) {
	for i, stamp := range f.Daily.Sunrise {
		if stamp <= 0 || i >= len(f.Daily.Sunset) {
			continue
		}
		a, b := time.Unix(stamp, 0).In(now.Location()), time.Unix(f.Daily.Sunset[i], 0).In(now.Location())
		if a.Year() == now.Year() && a.YearDay() == now.YearDay() && b.After(a) && b.Sub(a) < 24*time.Hour {
			return a, b, max(0, min(b.Sub(a), b.Sub(now)))
		}
	}
	return
}

func (p *painter) forecast(r image.Rectangle, now time.Time, w Widget, accent color.RGBA, layout Layout, weather *weatherService) {
	p.rounded(r, 20, card)
	f, status := forecastState(layout, weather, now)
	var hours []float64
	var rise, set time.Time
	var left time.Duration
	if f != nil {
		if w.Type == "rain" {
			hours = f.rainHours(now)
		} else {
			rise, set, left = f.daylight(now)
		}
		if len(hours) == 0 && rise.IsZero() && status == "live" {
			status = "missing"
		}
	}
	title := w.Title
	if title == "" {
		title = "Regn"
		if w.Type == "sunlight" {
			title = "Dagslys"
		}
	}
	badge := map[string]string{"live": "LIVE", "stale": "FORÆLDET", "demo": "DEMO", "loading": "HENTER", "error": "FEJL", "missing": "MANGLER"}[status]
	pad := min(30, r.Dx()/14)
	x, y, width := r.Min.X+pad, r.Min.Y, r.Dx()-2*pad
	compact := r.Dy() <= 200
	valueY, size, bottom, chartH := 125, 52, r.Max.Y-78, r.Dy()-240
	if compact {
		valueY, size, bottom, chartH = 76, 34, r.Max.Y-45, 33
	}
	if width < 350 {
		size = 29
	}
	if width < 200 {
		p.text(x, y+25, 20, true, badge, accent, width)
		p.text(x, y+49, 20, false, strings.ToUpper(title), muted, width)
		size = 20
	} else {
		badgeWidth := 64
		if len(badge) > 5 {
			badgeWidth = 114
		}
		p.text(x, y+36, 23, false, strings.ToUpper(title), accent, width-badgeWidth-8)
		p.text(x+width-badgeWidth, y+36, 20, true, badge, muted, badgeWidth)
	}
	if len(hours) == 0 && rise.IsZero() {
		message := "Ingen prognose"
		if status == "loading" {
			message = "Henter…"
		} else if status == "error" {
			message = "Vejrdata offline"
		}
		p.text(x, y+valueY, min(size, 34), true, message, white, width)
		return
	}
	if len(hours) > 0 {
		start := now.Truncate(time.Hour)
		p.text(x, y+valueY, size, true, rainWindow(start, hours), white, width)
		peak, total := 0.5, 0.0
		for _, mm := range hours {
			peak = max(peak, mm)
			total += mm
		}
		for i, mm := range hours {
			l, right := x+i*width/len(hours), x+(i+1)*width/len(hours)-3
			h, c := 4, muted
			if mm > 0 {
				h, c = max(9, int(mm/peak*float64(chartH))), accent
			}
			p.rounded(image.Rect(l, bottom-h, right, bottom), 2, c)
			if width >= 350 && i%3 == 0 {
				p.text(l, bottom+28, 20, false, start.Add(time.Duration(i)*time.Hour).Format("15"), muted, 30)
			}
		}
		if width < 350 || !compact {
			amount := strings.Replace(fmt.Sprintf("%.1f mm", total), ".", ",", 1)
			if width >= 200 {
				amount += fmt.Sprintf(" · %d timer", len(hours))
			}
			p.text(x, r.Max.Y-13, 20, false, amount, muted, width)
		}
		return
	}
	minutes := int(math.Ceil(left.Minutes()))
	label := fmt.Sprintf("%d t %02d min tilbage", minutes/60, minutes%60)
	if width < 350 {
		label = fmt.Sprintf("%d t %02d min", minutes/60, minutes%60)
	}
	if minutes == 0 {
		label = "Solen er gået ned"
		if width < 350 {
			label = "0 t 00 min"
		}
	}
	if width < 500 {
		size = min(size, 34)
	}
	p.text(x, y+valueY, size, true, label, white, width)
	cy := bottom - chartH/2
	pos := x + int((1-float64(left)/float64(set.Sub(rise)))*float64(width))
	p.rounded(image.Rect(x, cy-3, x+width, cy+3), 3, muted)
	if pos > x+6 {
		p.rounded(image.Rect(x, cy-3, pos, cy+3), 3, accent)
	}
	p.rounded(image.Rect(pos-9, cy-9, pos+9, cy+9), 9, accent)
	a, b := rise.Format("15:04"), set.Format("15:04")
	offset := 56
	if width >= 350 {
		a, b = "Solopgang "+a, "Solnedgang "+b
		offset = 170
	}
	p.text(x, bottom+27, 20, false, a, muted, width/2)
	p.text(x+width-offset, bottom+27, 20, false, b, muted, offset)
}
