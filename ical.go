package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/teambition/rrule-go"
)

type icalProperty struct {
	name   string
	params map[string]string
	value  string
}

type icalEvent struct {
	uid, summary, location, rule, status string
	start, end                           time.Time
	allDay                               bool
	recurrenceID                         *time.Time
	exdates, rdates                      []time.Time
}

func parseICalendar(data []byte, now time.Time) ([]CalendarEvent, error) {
	lines, err := unfoldICalendar(data)
	if err != nil {
		return nil, err
	}
	location, err := time.LoadLocation("Europe/Copenhagen")
	if err != nil {
		return nil, err
	}
	var rawEvents []icalEvent
	var current *icalEvent
	inCalendar := false
	for _, line := range lines {
		property, err := parseICalProperty(line)
		if err != nil {
			return nil, err
		}
		switch property.name {
		case "BEGIN":
			if property.value == "VCALENDAR" {
				inCalendar = true
			}
			if property.value == "VEVENT" {
				current = &icalEvent{}
			}
		case "END":
			if property.value == "VEVENT" && current != nil {
				rawEvents = append(rawEvents, *current)
				current = nil
				if len(rawEvents) > 5000 {
					return nil, errors.New("calendar contains too many events")
				}
			}
		case "X-WR-TIMEZONE":
			if current == nil {
				if loaded, err := time.LoadLocation(property.value); err == nil {
					location = loaded
				}
			}
		}
		if current == nil {
			continue
		}
		switch property.name {
		case "UID":
			current.uid = property.value
		case "SUMMARY":
			current.summary = unescapeICalText(property.value)
		case "LOCATION":
			current.location = unescapeICalText(property.value)
		case "STATUS":
			current.status = property.value
		case "RRULE":
			current.rule = property.value
		case "DTSTART":
			current.start, current.allDay, err = parseICalTime(property, location)
		case "DTEND":
			current.end, _, err = parseICalTime(property, location)
		case "RECURRENCE-ID":
			var value time.Time
			value, _, err = parseICalTime(property, location)
			current.recurrenceID = &value
		case "EXDATE":
			var values []time.Time
			values, err = parseICalTimeList(property, location)
			current.exdates = append(current.exdates, values...)
		case "RDATE":
			var values []time.Time
			values, err = parseICalTimeList(property, location)
			current.rdates = append(current.rdates, values...)
		}
		if err != nil {
			return nil, fmt.Errorf("invalid calendar event: %w", err)
		}
	}
	if !inCalendar {
		return nil, errors.New("not an iCalendar feed")
	}
	return expandICalendar(rawEvents, now, location)
}

func unfoldICalendar(data []byte) ([]string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 256*1024)
	lines := []string{}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if len(lines) == 0 {
				return nil, errors.New("invalid folded iCalendar line")
			}
			lines[len(lines)-1] += line[1:]
		} else {
			lines = append(lines, line)
		}
	}
	return lines, scanner.Err()
}

func parseICalProperty(line string) (icalProperty, error) {
	separator := strings.IndexByte(line, ':')
	if separator < 1 {
		return icalProperty{}, errors.New("invalid iCalendar property")
	}
	left, value := line[:separator], line[separator+1:]
	parts := strings.Split(left, ";")
	property := icalProperty{name: strings.ToUpper(parts[0]), params: map[string]string{}, value: value}
	for _, part := range parts[1:] {
		name, parameter, found := strings.Cut(part, "=")
		if !found {
			return icalProperty{}, errors.New("invalid iCalendar parameter")
		}
		property.params[strings.ToUpper(name)] = strings.Trim(parameter, `"`)
	}
	return property, nil
}

func unescapeICalText(value string) string {
	var result strings.Builder
	escaped := false
	for _, r := range value {
		if escaped {
			if r == 'n' || r == 'N' {
				result.WriteByte(' ')
			} else {
				result.WriteRune(r)
			}
			escaped = false
		} else if r == '\\' {
			escaped = true
		} else {
			result.WriteRune(r)
		}
	}
	if escaped {
		result.WriteByte('\\')
	}
	return strings.TrimSpace(result.String())
}

func parseICalTimeList(property icalProperty, defaultLocation *time.Location) ([]time.Time, error) {
	values := strings.Split(property.value, ",")
	result := make([]time.Time, 0, len(values))
	for _, value := range values {
		item := property
		item.value = value
		parsed, _, err := parseICalTime(item, defaultLocation)
		if err != nil {
			return nil, err
		}
		result = append(result, parsed)
	}
	return result, nil
}

func parseICalTime(property icalProperty, defaultLocation *time.Location) (time.Time, bool, error) {
	location := defaultLocation
	if timezone := property.params["TZID"]; timezone != "" {
		loaded, err := time.LoadLocation(timezone)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("unknown time zone %q", timezone)
		}
		location = loaded
	}
	value := property.value
	allDay := property.params["VALUE"] == "DATE" || len(value) == 8
	if allDay {
		parsed, err := time.ParseInLocation("20060102", value, location)
		return parsed, true, err
	}
	if strings.HasSuffix(value, "Z") {
		parsed, err := time.Parse("20060102T150405Z", value)
		return parsed, false, err
	}
	parsed, err := time.ParseInLocation("20060102T150405", value, location)
	return parsed, false, err
}

func expandICalendar(rawEvents []icalEvent, now time.Time, defaultLocation *time.Location) ([]CalendarEvent, error) {
	windowStart, windowEnd := now.Add(-7*24*time.Hour), now.AddDate(0, 3, 0)
	occurrences := map[string]CalendarEvent{}
	type override struct {
		event icalEvent
		key   string
	}
	var overrides []override
	for _, raw := range rawEvents {
		uid := raw.uid
		if raw.recurrenceID != nil {
			if uid == "" {
				uid = raw.summary + raw.recurrenceID.Format(time.RFC3339)
			}
			overrides = append(overrides, override{event: raw, key: calendarOccurrenceKey(uid, *raw.recurrenceID)})
			continue
		}
		if raw.start.IsZero() {
			continue
		}
		if raw.end.IsZero() {
			if raw.allDay {
				raw.end = raw.start.AddDate(0, 0, 1)
			} else {
				raw.end = raw.start.Add(time.Hour)
			}
		}
		if raw.end.Before(raw.start) {
			return nil, errors.New("calendar event ends before it starts")
		}
		if uid == "" {
			uid = raw.summary + raw.start.Format(time.RFC3339)
		}
		key := calendarOccurrenceKey(uid, raw.start)
		if raw.status == "CANCELLED" {
			continue
		}
		if raw.rule == "" && len(raw.rdates) == 0 {
			if !raw.start.Before(windowStart) && raw.start.Before(windowEnd) {
				occurrences[key] = calendarEvent(raw, raw.start, defaultLocation)
			}
			continue
		}
		frequency, err := recurrenceFrequency(raw.rule)
		if err != nil {
			return nil, err
		}
		if raw.rule != "" && frequency != "DAILY" && frequency != "WEEKLY" && frequency != "MONTHLY" && frequency != "YEARLY" {
			return nil, fmt.Errorf("unsupported calendar recurrence frequency %q", frequency)
		}
		set := &rrule.Set{}
		set.DTStart(raw.start)
		if raw.rule != "" {
			rule, err := rrule.StrToRRule(raw.rule)
			if err != nil {
				return nil, fmt.Errorf("invalid recurrence rule: %w", err)
			}
			set.RRule(rule)
		}
		set.SetExDates(raw.exdates)
		set.SetRDates(raw.rdates)
		if raw.rule == "" && !raw.start.Before(windowStart) && raw.start.Before(windowEnd) {
			occurrences[key] = calendarEvent(raw, raw.start, defaultLocation)
		}
		for _, start := range set.Between(windowStart, windowEnd, true) {
			occurrenceKey := calendarOccurrenceKey(uid, start)
			occurrences[occurrenceKey] = calendarEvent(raw, start, defaultLocation)
			if len(occurrences) > 10000 {
				return nil, errors.New("calendar recurrence produces too many events")
			}
		}
	}
	for _, item := range overrides {
		delete(occurrences, item.key)
		if item.event.status != "CANCELLED" && !item.event.start.IsZero() && !item.event.start.Before(windowStart) && item.event.start.Before(windowEnd) {
			if item.event.end.IsZero() {
				if item.event.allDay {
					item.event.end = item.event.start.AddDate(0, 0, 1)
				} else {
					item.event.end = item.event.start.Add(time.Hour)
				}
			}
			occurrences[item.key] = calendarEvent(item.event, item.event.start, defaultLocation)
		}
	}
	events := make([]CalendarEvent, 0, len(occurrences))
	for _, event := range occurrences {
		events = append(events, event)
	}
	return events, nil
}

func calendarOccurrenceKey(uid string, start time.Time) string {
	return uid + "@" + start.UTC().Format(time.RFC3339Nano)
}

func recurrenceFrequency(rule string) (string, error) {
	if rule == "" {
		return "", nil
	}
	for _, part := range strings.Split(rule, ";") {
		if value, found := strings.CutPrefix(part, "FREQ="); found {
			return value, nil
		}
	}
	return "", errors.New("calendar recurrence has no frequency")
}

func calendarEvent(raw icalEvent, start time.Time, defaultLocation *time.Location) CalendarEvent {
	end := raw.end
	if !start.Equal(raw.start) {
		if raw.allDay {
			location := raw.start.Location()
			if location == nil {
				location = defaultLocation
			}
			startDate := time.Date(raw.start.Year(), raw.start.Month(), raw.start.Day(), 0, 0, 0, 0, time.UTC)
			endDate := time.Date(raw.end.Year(), raw.end.Month(), raw.end.Day(), 0, 0, 0, 0, time.UTC)
			days := int(endDate.Sub(startDate).Hours() / 24)
			if days < 1 {
				days = 1
			}
			end = start.AddDate(0, 0, days)
		} else {
			end = start.Add(raw.end.Sub(raw.start))
		}
	}
	return CalendarEvent{ID: raw.uid, Title: raw.summary, Location: raw.location, Start: start, End: end, AllDay: raw.allDay}
}
