package main

import "time"

// Use the same wall-clock slot for previews and TV. Filter first so a skipped
// item never grants the following item a second consecutive turn.
func (s renderServices) visible(w Widget, layout Layout, now time.Time) (Widget, int) {
	r := w.Rotation
	if r == nil || r.Disabled {
		return w, 0
	}
	var eligible [6]int
	count := 0
	for i := 0; i <= len(r.Items); i++ {
		candidate := w
		if i > 0 {
			candidate = w.alternate(r.Items[i-1])
		}
		if s.relevant(candidate, layout, now) {
			eligible[count] = i
			count++
		}
	}
	if count == 0 {
		return w, 0
	}
	slot := now.Unix() / int64(r.Seconds)
	index := eligible[(slot%int64(count)+int64(count))%int64(count)]
	if index == 0 {
		return w, 0
	}
	return w.alternate(r.Items[index-1]), index
}

func (s renderServices) relevant(w Widget, layout Layout, now time.Time) bool {
	switch w.Type {
	case "music":
		if s.spotify == nil {
			return false
		}
		track, status := s.spotify.snapshot()
		return status == "live" && track != nil
	case "agenda", "nextevent":
		if s.calendar == nil {
			return false
		}
		events, _ := s.calendar.upcoming(now, w.Type == "nextevent")
		return len(events) > 0
	case "note", "tasks":
		return len(contentLines(w)) > 0
	case "focus":
		return w.Focus != nil && (w.Focus.Until > now.Unix() || w.Focus.Remaining > 0)
	case "countdown":
		return widgetLine(w, 0, "") != ""
	case "activity":
		if s.hackatime == nil {
			return false
		}
		return !s.hackatime.snapshot().Reading.UpdatedAt.IsZero()
	case "spending":
		return s.usage != nil && !s.usage.snapshot().Reading.UpdatedAt.IsZero() || s.codex != nil && !s.codex.snapshot().Reading.UpdatedAt.IsZero()
	case "rain", "sunlight":
		f, status := forecastState(layout, s.weather, now)
		if f == nil || status == "demo" {
			return false
		}
		if w.Type == "rain" {
			return len(f.rainHours(now)) > 0
		}
		rise, _, _ := f.daylight(now)
		return !rise.IsZero()
	case "dcmap", "dcrealty":
		data, _ := s.dc.snapshot(w.Type, now)
		return !data.Updated.IsZero() && (w.Type == "dcmap" || len(data.Events) > 0)
	}
	return true
}
