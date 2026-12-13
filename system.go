package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type SystemReading struct {
	TemperatureC  *float64  `json:"temperatureC,omitempty"`
	MemoryUsedMB  int       `json:"memoryUsedMB"`
	MemoryTotalMB int       `json:"memoryTotalMB"`
	Load1         float64   `json:"load1"`
	UptimeSeconds int64     `json:"uptimeSeconds"`
	Architecture  string    `json:"architecture"`
	Version       string    `json:"version"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type systemService struct {
	mu      sync.RWMutex
	root    string
	reading SystemReading
	status  string
}

func newSystemService() *systemService {
	s := &systemService{root: "/", status: "loading"}
	s.refresh()
	return s
}

func (s *systemService) snapshot() (SystemReading, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.reading, s.status
}

func (s *systemService) run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.refresh()
		}
	}
}

func (s *systemService) refresh() {
	reading := SystemReading{Architecture: runtime.GOARCH, Version: buildVersion, UpdatedAt: time.Now()}
	memoryUsed, memoryTotal, memoryErr := readMemory(filepath.Join(s.root, "proc/meminfo"))
	uptime, uptimeErr := readUptime(filepath.Join(s.root, "proc/uptime"))
	load, loadErr := readLoad(filepath.Join(s.root, "proc/loadavg"))
	reading.MemoryUsedMB, reading.MemoryTotalMB = memoryUsed, memoryTotal
	reading.UptimeSeconds, reading.Load1 = uptime, load
	if temperature, err := os.ReadFile(filepath.Join(s.root, "sys/class/thermal/thermal_zone0/temp")); err == nil {
		if milliC, err := strconv.ParseFloat(strings.TrimSpace(string(temperature)), 64); err == nil {
			value := milliC / 1000
			reading.TemperatureC = &value
		}
	}
	status := "live"
	if memoryErr != nil || uptimeErr != nil || loadErr != nil {
		status = "unavailable"
	}
	s.mu.Lock()
	s.reading, s.status = reading, status
	s.mu.Unlock()
}

func readMemory(path string) (usedMB, totalMB int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	values := map[string]int64{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[0] != "MemTotal:" && fields[0] != "MemAvailable:") {
			continue
		}
		values[fields[0]], err = strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return 0, 0, err
		}
	}
	total, hasTotal := values["MemTotal:"]
	available, hasAvailable := values["MemAvailable:"]
	if !hasTotal || !hasAvailable || total <= 0 || available < 0 || available > total {
		return 0, 0, &os.PathError{Op: "parse", Path: path, Err: strconv.ErrSyntax}
	}
	return int((total - available) / 1024), int(total / 1024), nil
}

func readUptime(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, &os.PathError{Op: "parse", Path: path, Err: strconv.ErrSyntax}
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	return int64(seconds), err
}

func readLoad(path string) (float64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, &os.PathError{Op: "parse", Path: path, Err: strconv.ErrSyntax}
	}
	return strconv.ParseFloat(fields[0], 64)
}
