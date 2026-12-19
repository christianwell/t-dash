package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTVScheduleValidationAndOvernightWindow(t *testing.T) {
	schedule := tvSchedule{OnTime: "22:00", OffTime: "06:00"}
	if err := schedule.validate(); err != nil {
		t.Fatal(err)
	}
	location, _ := time.LoadLocation("Europe/Copenhagen")
	for _, test := range []struct {
		hour, minute int
		on           bool
		sinceOn      int
	}{
		{23, 0, true, 60},
		{5, 59, true, 479},
		{6, 0, false, 480},
		{12, 0, false, 840},
		{22, 0, true, 0},
	} {
		now := time.Date(2026, 12, 14, test.hour, test.minute, 0, 0, location)
		on, sinceOn, _ := schedule.stateAt(now)
		if on != test.on || sinceOn != test.sinceOn {
			t.Errorf("at %02d:%02d: on=%v sinceOn=%d", test.hour, test.minute, on, sinceOn)
		}
	}
	action, next := nextTVTransition(schedule, time.Date(2026, 12, 14, 23, 0, 0, 0, location))
	if action != "off" || next.Hour() != 6 || next.Day() != 15 {
		t.Fatalf("next overnight transition: %s %v", action, next)
	}
	for _, invalid := range []tvSchedule{{OnTime: "07:00", OffTime: "07:00"}, {OnTime: "25:00", OffTime: "06:00"}, {OnTime: "7", OffTime: "06:00"}} {
		if err := invalid.validate(); err == nil {
			t.Fatalf("invalid schedule accepted: %+v", invalid)
		}
	}
}

func TestTVSpringDSTGapTransitions(t *testing.T) {
	location, _ := time.LoadLocation("Europe/Copenhagen")
	previous := time.Date(2026, 3, 29, 1, 59, 30, 0, location)
	now := previous.Add(time.Minute)
	if now.Hour() != 3 {
		t.Fatalf("test did not cross the Copenhagen DST gap: %v", now)
	}
	for _, test := range []struct {
		name     string
		schedule tvSchedule
		power    string
		want     string
	}{
		{"wake", tvSchedule{Enabled: true, OnTime: "02:30", OffTime: "06:00", KeepAwake: false}, "standby", "on"},
		{"standby", tvSchedule{Enabled: true, OnTime: "00:00", OffTime: "02:30", KeepAwake: false}, "on", "standby"},
	} {
		t.Run(test.name, func(t *testing.T) {
			power := test.power
			var commands []string
			s := newTestTVService(t, &power, &commands)
			if err := s.updateSchedule(test.schedule); err != nil {
				t.Fatal(err)
			}
			s.lastTick = previous
			s.tickAt(context.Background(), now)
			if power != test.want {
				t.Fatalf("DST transition was skipped: power=%s commands=%v", power, commands)
			}
		})
	}
}

func newTestTVService(t *testing.T, power *string, commands *[]string) *tvService {
	t.Helper()
	location, _ := time.LoadLocation("Europe/Copenhagen")
	s := newTVService(filepath.Join(t.TempDir(), "layout.json"), "/dev/test-cec", location)
	s.supported = true
	s.sourceDelay = 0
	s.command = func(_ context.Context, arguments ...string) (string, error) {
		*commands = append(*commands, strings.Join(arguments, " "))
		switch arguments[0] {
		case "--give-device-power-status":
			return fmt.Sprintf("Physical Address           : 2.0.0.0\npwr-state: %s\n", *power), nil
		case "--image-view-on":
			*power = "on"
			return "", nil
		case "--standby":
			*power = "standby"
			return "", nil
		case "--active-source":
			return "", nil
		default:
			return "", errors.New("unexpected CEC command")
		}
	}
	return s
}

func TestTVAutomaticOnKeepAwakeAndOff(t *testing.T) {
	power := "standby"
	var commands []string
	s := newTestTVService(t, &power, &commands)
	schedule := tvSchedule{Enabled: true, OnTime: "07:00", OffTime: "23:00", KeepAwake: true}
	if err := s.updateSchedule(schedule); err != nil {
		t.Fatal(err)
	}
	location := s.location
	s.tickAt(context.Background(), time.Date(2026, 12, 14, 7, 0, 20, 0, location))
	if power != "on" || len(commands) != 3 || !strings.Contains(strings.Join(commands, " "), "--image-view-on --active-source phys-addr=2.0.0.0") {
		t.Fatalf("scheduled wake: power=%s commands=%v", power, commands)
	}
	power = "standby"
	s.tickAt(context.Background(), time.Date(2026, 12, 14, 12, 0, 0, 0, location))
	if power != "on" {
		t.Fatal("keep-awake did not recover unexpected standby")
	}
	s.tickAt(context.Background(), time.Date(2026, 12, 14, 23, 0, 0, 0, location))
	if power != "standby" {
		t.Fatal("scheduled standby was not sent")
	}
	status := s.status(time.Date(2026, 12, 14, 23, 1, 0, 0, location))
	if status.Power != "standby" || status.LastAction != "off" || status.LastError != "" {
		t.Fatalf("TV status after schedule: %+v", status)
	}
	info, err := os.Stat(s.path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private TV schedule: %v %v", info, err)
	}
}

func TestTVDoesNotWakeOutsideWindowOrWhilePaused(t *testing.T) {
	power := "standby"
	var commands []string
	s := newTestTVService(t, &power, &commands)
	if err := s.updateSchedule(tvSchedule{Enabled: true, OnTime: "07:00", OffTime: "23:00", KeepAwake: false}); err != nil {
		t.Fatal(err)
	}
	s.tickAt(context.Background(), time.Date(2026, 12, 14, 12, 0, 0, 0, s.location))
	if len(commands) != 1 || power != "standby" {
		t.Fatalf("wake happened outside scheduled boundary: %v", commands)
	}
	now := time.Now().In(s.location)
	if err := s.pauseUntil(now.Add(12 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	s.tickAt(context.Background(), now)
	if len(commands) != 2 {
		t.Fatalf("pause sent an unexpected power command: %v", commands)
	}
	restored := newTVService(s.path[:len(s.path)-len(".tv.json")], "/dev/test-cec", s.location)
	if !restored.status(now).Paused {
		t.Fatal("manual pause did not survive restart")
	}
}

func TestTVManualStandbyPausesAutomation(t *testing.T) {
	power := "on"
	var commands []string
	s := newTestTVService(t, &power, &commands)
	if err := s.updateSchedule(tvSchedule{Enabled: true, OnTime: "00:00", OffTime: "23:59", KeepAwake: true}); err != nil {
		t.Fatal(err)
	}
	before := time.Now().In(s.location)
	if err := s.manual("off"); err != nil {
		t.Fatal(err)
	}
	status := s.status(before.Add(time.Minute))
	if power != "standby" || !status.Paused || status.Paused && !status.Schedule.PausedUntil.After(before.Add(11*time.Hour)) {
		t.Fatalf("manual standby did not pause automation: power=%s status=%+v", power, status)
	}
	commandsBefore := len(commands)
	s.tickAt(context.Background(), before.Add(time.Minute))
	if len(commands) != commandsBefore+1 || power != "standby" {
		t.Fatal("keep-awake fought manual standby during pause")
	}
}

func TestTVFailedManualCommandRestoresPause(t *testing.T) {
	location, _ := time.LoadLocation("Europe/Copenhagen")
	s := newTVService(filepath.Join(t.TempDir(), "layout.json"), "/dev/test-cec", location)
	s.supported = true
	s.command = func(_ context.Context, arguments ...string) (string, error) {
		if arguments[0] == "--standby" {
			return "", errors.New("CEC failed")
		}
		return "Physical Address: 2.0.0.0\npwr-state: on\n", nil
	}
	if err := s.updateSchedule(tvSchedule{Enabled: true, OnTime: "07:00", OffTime: "23:00", KeepAwake: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.manual("off"); err == nil {
		t.Fatal("failed CEC command was reported as successful")
	}
	if status := s.status(time.Now().In(location)); status.Paused || !status.Schedule.PausedUntil.IsZero() {
		t.Fatalf("failed command left automation paused: %+v", status)
	}
}

func TestTVEditorSchedulePauseAndManualAction(t *testing.T) {
	power := "on"
	var commands []string
	e := newMCPTestEditor(t)
	e.tv = newTestTVService(t, &power, &commands)
	if got := loginTestRequest(t, e, "GET", "/api/tv", nil, nil).Code; got != 401 {
		t.Fatalf("TV status was available without pairing: %d", got)
	}
	paired := loginTestRequest(t, e, "POST", "/api/pair", map[string]string{"code": e.code}, nil)
	if paired.Code != 200 {
		t.Fatalf("pairing failed: %d", paired.Code)
	}
	cookie := paired.Result().Cookies()[0]
	schedule := map[string]any{"enabled": true, "onTime": "07:30", "offTime": "22:45", "keepAwake": true}
	if got := loginTestRequest(t, e, "PUT", "/api/tv", schedule, cookie); got.Code != 200 || !strings.Contains(got.Body.String(), `"onTime":"07:30"`) {
		t.Fatalf("schedule API: %d %s", got.Code, got.Body.String())
	}
	paused := loginTestRequest(t, e, "POST", "/api/tv", map[string]string{"action": "pause"}, cookie)
	if paused.Code != 200 || !strings.Contains(paused.Body.String(), `"paused":true`) {
		t.Fatalf("pause API: %d %s", paused.Code, paused.Body.String())
	}
	schedule["offTime"] = "22:50"
	staleEditorSave := loginTestRequest(t, e, "PUT", "/api/tv", schedule, cookie)
	if staleEditorSave.Code != 200 || !strings.Contains(staleEditorSave.Body.String(), `"paused":true`) || !strings.Contains(staleEditorSave.Body.String(), `"offTime":"22:50"`) {
		t.Fatalf("stale editor save cleared pause: %d %s", staleEditorSave.Code, staleEditorSave.Body.String())
	}
	resumed := loginTestRequest(t, e, "POST", "/api/tv", map[string]string{"action": "resume"}, cookie)
	if resumed.Code != 200 || !strings.Contains(resumed.Body.String(), `"paused":false`) {
		t.Fatalf("resume API: %d %s", resumed.Code, resumed.Body.String())
	}
	off := loginTestRequest(t, e, "POST", "/api/tv", map[string]string{"action": "off"}, cookie)
	if off.Code != 200 || power != "standby" || !strings.Contains(off.Body.String(), `"paused":true`) {
		t.Fatalf("manual standby API: %d power=%s %s", off.Code, power, off.Body.String())
	}
}

func TestTVStatusFailureSendsNoPowerCommand(t *testing.T) {
	location, _ := time.LoadLocation("Europe/Copenhagen")
	s := newTVService(filepath.Join(t.TempDir(), "layout.json"), "/dev/test-cec", location)
	s.supported = true
	commands := 0
	s.command = func(context.Context, ...string) (string, error) {
		commands++
		return "", errors.New("CEC unavailable")
	}
	if err := s.updateSchedule(tvSchedule{Enabled: true, OnTime: "00:00", OffTime: "23:59", KeepAwake: true}); err != nil {
		t.Fatal(err)
	}
	s.tickAt(context.Background(), time.Now().In(location))
	if commands != 1 || s.status(time.Now().In(location)).LastError == "" {
		t.Fatalf("power command attempted without status: commands=%d status=%+v", commands, s.status(time.Now().In(location)))
	}
}
