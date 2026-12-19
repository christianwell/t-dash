package main

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

type codexWindow struct {
	UsedPercent        int       `json:"usedPercent"`
	WindowDurationMins int       `json:"windowDurationMins"`
	ResetsAt           time.Time `json:"resetsAt"`
}

type codexReading struct {
	Primary   *codexWindow `json:"primary"`
	Secondary *codexWindow `json:"secondary"`
	UpdatedAt time.Time    `json:"updatedAt"`
}

type codexSnapshot struct {
	Reading codexReading `json:"reading"`
	Status  string       `json:"status"`
}

type codexService struct {
	path string
	mu   sync.Mutex
}

func newCodexService(path string) *codexService { return &codexService{path: path + ".codex.json"} }

func (reading codexReading) validate(now time.Time) error {
	if reading.UpdatedAt.IsZero() || reading.UpdatedAt.After(now.Add(2*time.Minute)) || reading.Primary == nil && reading.Secondary == nil {
		return errors.New("invalid Codex reading")
	}
	for _, window := range []*codexWindow{reading.Primary, reading.Secondary} {
		if window != nil && (window.UsedPercent < 0 || window.UsedPercent > 100 || window.WindowDurationMins < 1 || window.WindowDurationMins > 20160 || window.ResetsAt.IsZero() || window.ResetsAt.Before(reading.UpdatedAt.Add(-time.Minute)) || window.ResetsAt.After(reading.UpdatedAt.Add(15*24*time.Hour))) {
			return errors.New("invalid Codex window")
		}
	}
	return nil
}

func (s *codexService) update(reading codexReading) error {
	if err := reading.validate(time.Now().UTC()); err != nil || time.Since(reading.UpdatedAt) > 2*time.Minute {
		return errors.New("invalid or outdated Codex reading")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous := s.snapshot(); !previous.Reading.UpdatedAt.IsZero() && reading.UpdatedAt.Before(previous.Reading.UpdatedAt) {
		return errors.New("older Codex reading")
	}
	data, err := json.Marshal(reading)
	if err != nil {
		return err
	}
	return atomicFile(s.path, append(data, '\n'))
}

func (s *codexService) snapshot() codexSnapshot {
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return codexSnapshot{Status: "disconnected"}
	}
	if err != nil || len(data) > 4096 {
		return codexSnapshot{Status: "offline"}
	}
	var reading codexReading
	if json.Unmarshal(data, &reading) != nil || reading.validate(time.Now().UTC()) != nil {
		return codexSnapshot{Status: "offline"}
	}
	status := "live"
	if time.Since(reading.UpdatedAt) > 15*time.Minute {
		status = "stale"
	}
	return codexSnapshot{Reading: reading, Status: status}
}
