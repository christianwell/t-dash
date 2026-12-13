package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSystemServiceReadsPiMetrics(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"proc", "sys/class/thermal/thermal_zone0"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"proc/meminfo":                         "MemTotal:        4194304 kB\nMemFree:          100000 kB\nMemAvailable:    2621440 kB\n",
		"proc/uptime":                          "90061.25 180000.00\n",
		"proc/loadavg":                         "0.75 0.50 0.25 1/100 123\n",
		"sys/class/thermal/thermal_zone0/temp": "42500\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	service := &systemService{root: root, status: "loading"}
	service.refresh()
	reading, status := service.snapshot()
	if status != "live" {
		t.Fatalf("system status: %s", status)
	}
	if reading.MemoryUsedMB != 1536 || reading.MemoryTotalMB != 4096 {
		t.Fatalf("unexpected memory reading: %+v", reading)
	}
	if reading.TemperatureC == nil || *reading.TemperatureC != 42.5 || reading.Load1 != 0.75 || reading.UptimeSeconds != 90061 {
		t.Fatalf("unexpected Pi reading: %+v", reading)
	}
	if got := uptimeText(reading.UptimeSeconds); got != "Oppe 25 timer" {
		t.Fatalf("uptime text: %q", got)
	}
}

func TestSystemServiceReportsUnavailableMetrics(t *testing.T) {
	service := &systemService{root: t.TempDir(), status: "loading"}
	service.refresh()
	if _, status := service.snapshot(); status != "unavailable" {
		t.Fatalf("missing proc files reported as %q", status)
	}
}
