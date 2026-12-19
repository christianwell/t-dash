package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

type tvSchedule struct {
	Enabled     bool      `json:"enabled"`
	OnTime      string    `json:"onTime"`
	OffTime     string    `json:"offTime"`
	KeepAwake   bool      `json:"keepAwake"`
	PausedUntil time.Time `json:"pausedUntil,omitempty"`
}

type tvStatus struct {
	Supported    bool       `json:"supported"`
	Power        string     `json:"power"`
	Schedule     tvSchedule `json:"schedule"`
	Paused       bool       `json:"paused"`
	NextAction   string     `json:"nextAction,omitempty"`
	NextActionAt time.Time  `json:"nextActionAt,omitempty"`
	LastAction   string     `json:"lastAction,omitempty"`
	LastActionAt time.Time  `json:"lastActionAt,omitempty"`
	LastError    string     `json:"lastError,omitempty"`
}

func defaultTVSchedule() tvSchedule {
	return tvSchedule{OnTime: "07:00", OffTime: "23:00", KeepAwake: true}
}

func scheduleMinutes(value string) (int, error) {
	parsed, err := time.Parse("15:04", value)
	if err != nil {
		return 0, errors.New("time must use HH:MM")
	}
	return parsed.Hour()*60 + parsed.Minute(), nil
}

func (s tvSchedule) validate() error {
	on, err := scheduleMinutes(s.OnTime)
	if err != nil {
		return err
	}
	off, err := scheduleMinutes(s.OffTime)
	if err != nil {
		return err
	}
	if on == off {
		return errors.New("on and off times must differ")
	}
	return nil
}

func (s tvSchedule) stateAt(now time.Time) (on bool, sinceOn, sinceOff int) {
	onMinutes, _ := scheduleMinutes(s.OnTime)
	offMinutes, _ := scheduleMinutes(s.OffTime)
	minutes := now.Hour()*60 + now.Minute()
	if onMinutes < offMinutes {
		on = minutes >= onMinutes && minutes < offMinutes
	} else {
		on = minutes >= onMinutes || minutes < offMinutes
	}
	sinceOn = (minutes - onMinutes + 24*60) % (24 * 60)
	sinceOff = (minutes - offMinutes + 24*60) % (24 * 60)
	return on, sinceOn, sinceOff
}

func nextTVTransition(schedule tvSchedule, now time.Time) (string, time.Time) {
	var nextAction string
	var nextTime time.Time
	for day := 0; day <= 1; day++ {
		date := now.AddDate(0, 0, day)
		for _, transition := range []struct {
			action string
			value  string
		}{{"on", schedule.OnTime}, {"off", schedule.OffTime}} {
			minutes, _ := scheduleMinutes(transition.value)
			candidate := time.Date(date.Year(), date.Month(), date.Day(), minutes/60, minutes%60, 0, 0, now.Location())
			if candidate.After(now) && (nextTime.IsZero() || candidate.Before(nextTime)) {
				nextAction, nextTime = transition.action, candidate
			}
		}
	}
	return nextAction, nextTime
}

func wallClockOrdinal(value time.Time) int64 {
	date := time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400
	return date*1440 + int64(value.Hour()*60+value.Minute())
}

func crossedScheduleTime(previous, now time.Time, target string) bool {
	if previous.IsZero() || !now.After(previous) || now.Sub(previous) > 5*time.Minute {
		return false
	}
	minutes, err := scheduleMinutes(target)
	if err != nil {
		return false
	}
	previousOrdinal, nowOrdinal := wallClockOrdinal(previous), wallClockOrdinal(now)
	firstDay := previousOrdinal/1440 - 1
	lastDay := nowOrdinal/1440 + 1
	for day := firstDay; day <= lastDay; day++ {
		transition := day*1440 + int64(minutes)
		if previousOrdinal < transition && transition <= nowOrdinal {
			return true
		}
	}
	return false
}

type tvService struct {
	path            string
	device          string
	binary          string
	location        *time.Location
	supported       bool
	command         func(context.Context, ...string) (string, error)
	actionMu        sync.Mutex
	mu              sync.Mutex
	schedule        tvSchedule
	power           string
	physicalAddress string
	lastAction      string
	lastActionAt    time.Time
	lastError       string
	lastAutoAction  string
	lastTick        time.Time
	sourceDelay     time.Duration
}

func newTVService(path, device string, location *time.Location) *tvService {
	s := &tvService{path: path + ".tv.json", device: device, binary: "/usr/bin/cec-ctl", location: location, schedule: defaultTVSchedule(), power: "unknown", sourceDelay: 1500 * time.Millisecond}
	s.supported = device != ""
	if _, err := os.Stat(s.binary); err != nil {
		s.supported = false
	}
	if device != "" {
		if _, err := os.Stat(device); err != nil {
			s.supported = false
		}
	}
	if data, err := os.ReadFile(s.path); err == nil && len(data) <= 64*1024 {
		var stored tvSchedule
		if json.Unmarshal(data, &stored) == nil {
			if stored.OnTime == "" {
				stored.OnTime = s.schedule.OnTime
			}
			if stored.OffTime == "" {
				stored.OffTime = s.schedule.OffTime
			}
			if stored.validate() == nil {
				s.schedule = stored
			}
		}
	}
	return s
}

func (s *tvService) status(now time.Time) tvStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := tvStatus{Supported: s.supported, Power: s.power, Schedule: s.schedule, Paused: now.Before(s.schedule.PausedUntil), LastAction: s.lastAction, LastActionAt: s.lastActionAt, LastError: s.lastError}
	if s.supported && s.schedule.Enabled && !status.Paused {
		status.NextAction, status.NextActionAt = nextTVTransition(s.schedule, now)
	}
	return status
}

func (s *tvService) storeSchedule(schedule tvSchedule) error {
	if err := schedule.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(schedule)
	if err != nil {
		return err
	}
	if err := atomicFile(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.mu.Lock()
	s.schedule = schedule
	s.mu.Unlock()
	return nil
}

func (s *tvService) updateSchedule(schedule tvSchedule) error {
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	if !s.supported {
		return errors.New("CEC is not configured")
	}
	s.mu.Lock()
	schedule.PausedUntil = s.schedule.PausedUntil
	s.mu.Unlock()
	if err := s.storeSchedule(schedule); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastAutoAction, s.lastError, s.lastTick = "", "", time.Time{}
	s.mu.Unlock()
	return nil
}

func (s *tvService) pauseUntilLocked(until time.Time) error {
	s.mu.Lock()
	schedule := s.schedule
	s.mu.Unlock()
	schedule.PausedUntil = until
	if err := s.storeSchedule(schedule); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastAutoAction = ""
	s.mu.Unlock()
	return nil
}

func (s *tvService) pauseUntil(until time.Time) error {
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	return s.pauseUntilLocked(until)
}

func (s *tvService) run(ctx context.Context) {
	if !s.supported {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		s.tickAt(ctx, time.Now().In(s.location))
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *tvService) cec(ctx context.Context, arguments ...string) (string, error) {
	if s.command != nil {
		return s.command(ctx, arguments...)
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	args := []string{"-d", s.device, "--to", "0"}
	args = append(args, arguments...)
	command := exec.CommandContext(ctx, s.binary, args...)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		return output.String(), fmt.Errorf("CEC command failed: %w", err)
	}
	return output.String(), nil
}

var cecPhysicalAddress = regexp.MustCompile(`(?m)^\s*Physical Address\s*:\s*([0-9A-Fa-f]{1,4}(?:\.[0-9A-Fa-f]{1,4}){3})\s*$`)

func (s *tvService) powerStatus(ctx context.Context) (string, error) {
	output, err := s.cec(ctx, "--give-device-power-status")
	if err != nil {
		return "unknown", err
	}
	if match := cecPhysicalAddress.FindStringSubmatch(output); len(match) == 2 {
		s.mu.Lock()
		s.physicalAddress = match[1]
		s.mu.Unlock()
	}
	lower := strings.ToLower(output)
	switch {
	case strings.Contains(lower, "pwr-state: on"), strings.Contains(lower, "power status: on"):
		return "on", nil
	case strings.Contains(lower, "pwr-state: standby"), strings.Contains(lower, "power status: standby"):
		return "standby", nil
	case strings.Contains(lower, "in transition"):
		return "transition", nil
	default:
		return "unknown", errors.New("TV power status was not reported")
	}
}

func (s *tvService) sendPower(ctx context.Context, action string) error {
	switch action {
	case "off":
		_, err := s.cec(ctx, "--standby")
		return err
	case "on":
		if _, err := s.cec(ctx, "--image-view-on"); err != nil {
			return err
		}
		s.mu.Lock()
		physicalAddress := s.physicalAddress
		s.mu.Unlock()
		if physicalAddress == "" {
			return nil
		}
		timer := time.NewTimer(s.sourceDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		_, err := s.cec(ctx, "--active-source", "phys-addr="+physicalAddress)
		return err
	default:
		return errors.New("unknown TV power action")
	}
}

func (s *tvService) recordAction(action string, now time.Time, automatic bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastError = "CEC-kommandoen mislykkedes"
		return
	}
	s.power = map[string]string{"on": "on", "off": "standby"}[action]
	s.lastAction, s.lastActionAt, s.lastError = action, now, ""
	if automatic {
		s.lastAutoAction = action + ":" + now.Format("2006-01-02")
	}
}

func (s *tvService) manual(action string) error {
	if action != "on" && action != "off" {
		return errors.New("unknown TV power action")
	}
	if !s.supported {
		return errors.New("CEC is not configured")
	}
	now := time.Now().In(s.location)
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	s.mu.Lock()
	previousPause := s.schedule.PausedUntil
	s.mu.Unlock()
	if err := s.pauseUntilLocked(now.Add(12 * time.Hour)); err != nil {
		return err
	}
	err := s.sendPower(context.Background(), action)
	if err != nil {
		if restoreErr := s.pauseUntilLocked(previousPause); restoreErr != nil {
			err = fmt.Errorf("%w; could not restore previous pause", err)
		}
	}
	s.recordAction(action, now, false, err)
	return err
}

func (s *tvService) tickAt(ctx context.Context, now time.Time) {
	if !s.supported {
		return
	}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	power, err := s.powerStatus(ctx)
	s.mu.Lock()
	if err != nil {
		s.power, s.lastError = "unknown", "TV-status kunne ikke læses"
	} else {
		s.power, s.lastError = power, ""
	}
	schedule := s.schedule
	paused := now.Before(schedule.PausedUntil)
	lastAutoAction := s.lastAutoAction
	previousTick := s.lastTick
	s.lastTick = now
	s.mu.Unlock()
	if err != nil || !schedule.Enabled || paused || power == "unknown" || power == "transition" {
		return
	}
	on, sinceOn, sinceOff := schedule.stateAt(now)
	crossedOn := crossedScheduleTime(previousTick, now, schedule.OnTime)
	crossedOff := crossedScheduleTime(previousTick, now, schedule.OffTime)
	action := ""
	if on && power == "standby" && (schedule.KeepAwake || sinceOn < 2 || crossedOn) {
		action = "on"
	} else if !on && power == "on" && (sinceOff < 2 || crossedOff) {
		action = "off"
	}
	if action == "" {
		return
	}
	actionKey := action + ":" + now.Format("2006-01-02")
	if lastAutoAction == actionKey && (action == "off" || sinceOn < 2 || crossedOn) {
		return
	}
	err = s.sendPower(ctx, action)
	s.recordAction(action, now, true, err)
}
