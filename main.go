package main

import (
	"context"
	"flag"
	"fmt"
	"image/png"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

func defaultCECDevice() string {
	if value := os.Getenv("DASHBOARDOS_CEC_DEVICE"); value != "" {
		return value
	}
	if _, err := os.Stat("/dev/cec0"); err == nil {
		return "/dev/cec0"
	}
	return ""
}

func main() {
	config := flag.String("config", "config/demo.json", "layout JSON path")
	output := flag.String("output", "preview.png", "PNG preview path")
	device := flag.String("fb", "", "Linux framebuffer device; keep running and refresh the clock")
	listen := flag.String("listen", "", "serve paired phone editor on this address, e.g. 0.0.0.0:8080")
	authFile := flag.String("auth-file", os.Getenv("DASHBOARDOS_AUTH_FILE"), "private username:bcrypt file for HTML login (HTTPS required)")
	publicURL := flag.String("public-url", os.Getenv("DASHBOARDOS_PUBLIC_URL"), "public HTTPS origin for OAuth MCP, e.g. https://dash-t.example.com")
	link := os.Getenv("DASHBOARDOS_TV_LINK")
	spotifyClientID := flag.String("spotify-client-id", os.Getenv("DASHBOARDOS_SPOTIFY_CLIENT_ID"), "Spotify developer app client ID for read-only now playing")
	updateKey := flag.String("update-key", "", "trusted Ed25519 release public key PEM (required for signed updates)")
	managedUpdate := flag.Bool("managed-update", false, "allow paired editor to stage verified updates (requires dashboardos-update.path)")
	cecDevice := flag.String("cec", defaultCECDevice(), "Linux CEC device for optional TV schedules, e.g. /dev/cec0")
	applyUpdate := flag.Bool("apply-update", false, "apply a staged update from the root-owned update service")
	installDir := flag.String("install-dir", "/opt/dashboardos", "root-owned managed installation")
	showVersion := flag.Bool("version", false, "print the built version and exit")
	flag.Parse()
	if link != "" && (*device != "" || *listen == "" || *authFile == "" || *publicURL == "") {
		log.Fatal("TV link requires an editor-only HTTPS login and public URL")
	}
	if *showVersion {
		fmt.Println(buildVersion)
		return
	}
	if *applyUpdate {
		if os.Geteuid() != 0 || *updateKey == "" {
			log.Fatal("update helper requires root and an update public key")
		}
		if err := applyStagedUpdate(filepath.Join(filepath.Dir(*config), ".update"), *installDir, *updateKey, runtime.GOARCH, restartDashboard, dashboardHealthy); err != nil {
			log.Fatal(err)
		}
		return
	}
	location, err := time.LoadLocation("Europe/Copenhagen")
	if err != nil {
		log.Fatal(err)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	serverErrors := make(chan error, 1)
	if *listen != "" && *config == "config/demo.json" {
		*config = "config/local.json"
	}
	if *listen != "" {
		if err := initializeConfig(*config); err != nil {
			log.Fatal(err)
		}
	}
	weather := newWeatherService(*config)
	spotify := newSpotifyService(*config, *spotifyClientID)
	calendar := newCalendarService(*config)
	system := newSystemService()
	hackatime := newHackatimeService(*config)
	usage := newAIUsageService(*config)
	codex := newCodexService(*config)
	dc := newDCService(*config)
	liveServices := renderServices{dc: dc, weather: weather, spotify: spotify, calendar: calendar, system: system, hackatime: hackatime, usage: usage, codex: codex}
	updates := newUpdater(*config, *updateKey)
	updates.managed = *managedUpdate
	tv := newTVService(*config, *cecDevice, location)
	if link == "" && (*listen != "" || *device != "") {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		dc.ctx = ctx
		go weather.run(ctx, *config)
		go spotify.run(ctx, *config)
		go calendar.run(ctx, *config)
		go system.run(ctx)
		go hackatime.run(ctx, *config)
		go usage.run(ctx, *config)
		go tv.run(ctx)
	}
	if *listen != "" {
		e, err := newEditor(*config, location, weather, spotify, calendar, system, updates)
		if err != nil {
			log.Fatal(err)
		}
		e.hackatime, e.usage, e.codex = hackatime, usage, codex
		e.dc = dc
		e.tv = tv
		if link != "" {
			e.link = newTVLink(link)
		}
		if *authFile != "" {
			e.login, err = loadLoginService(*authFile)
			if err != nil {
				log.Fatal(err)
			}
		}
		if *publicURL != "" {
			if e.login == nil {
				log.Fatal("public-url requires HTML login with -auth-file")
			}
			e.oauth, err = newOAuthService(*config, *publicURL)
			if err != nil {
				log.Fatal(err)
			}
		}
		defer e.close()
		listener, err := net.Listen("tcp", *listen)
		if err != nil {
			log.Fatal(err)
		}
		server := &http.Server{Handler: e, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second}
		defer server.Close()
		fmt.Fprintf(os.Stderr, "Editor: http://%s\nParringskode (hold privat): %s\n", listener.Addr(), e.code)
		go func() { serverErrors <- server.Serve(listener) }()
		if *device == "" {
			select {
			case <-stop:
				return
			case err := <-serverErrors:
				log.Fatal(err)
			}
		}
	}
	layout, err := loadLayout(*config)
	if err != nil {
		log.Fatal(err)
	}
	p, err := newPainter()
	if err != nil {
		log.Fatal(err)
	}
	defer p.close()
	if *device == "" {
		p.renderWithServices(layout, time.Now().In(location), liveServices)
		file, err := os.Create(*output)
		if err != nil {
			log.Fatal(err)
		}
		if err := png.Encode(file, p.img); err != nil {
			file.Close()
			log.Fatal(err)
		}
		if err := file.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Preview:", *output)
		return
	}
	fb, err := openFramebuffer(*device)
	if err != nil {
		log.Fatal(err)
	}
	defer fb.close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastMinute string
	var lastConfig time.Time
	var lastWeather string
	var lastSpotify string
	var lastCalendar string
	var lastIntegrations string
	var lastSlot [36]int
	for {
		info, err := os.Stat(*config)
		if err == nil && !info.ModTime().Equal(lastConfig) {
			if next, err := loadLayout(*config); err != nil {
				log.Printf("invalid config; retaining last good layout: %v", err)
			} else {
				layout = next
				lastMinute = ""
			}
			lastConfig = info.ModTime()
		}
		now := time.Now().In(location)
		weatherTag := ""
		hasCompactMusic := false
		for i, card := range layout.Widgets {
			widget, slot := liveServices.visible(card, layout, now)
			if slot != lastSlot[i] {
				lastSlot[i] = slot
				lastMinute = ""
			}
			if f := widget.Focus; f != nil && f.Until >= now.Unix() {
				lastMinute = ""
			}
			if widget.Type == "music" && widget.H == 1 {
				hasCompactMusic = true
			}
			if widget.Type == "dcmap" || widget.Type == "dcrealty" {
				data, status := dc.snapshot(widget.Type, now)
				weatherTag += status + data.Updated.String()
			}
			if widget.Weather != nil {
				reading, status := weather.state(widget.Weather)
				weatherTag += status
				if reading != nil {
					weatherTag += reading.UpdatedAt.String()
				}
			}
		}
		track, spotifyStatus := spotify.snapshot()
		spotifyTag := spotifyStatus
		if track != nil {
			spotifyTag += track.Title + track.Artist + track.ArtworkURL
			if hasCompactMusic && spotifyStatus == "live" {
				spotifyTag += fmt.Sprintf("%d%d", track.ProgressMs/1000, track.DurationMs)
			}
		}
		events, calendarStatus := calendar.snapshot(now)
		calendarTag := calendarStatus
		for _, event := range events {
			calendarTag += event.ID + event.Title + event.Start.String()
		}
		integrationsTag := fmt.Sprintf("%#v|%#v|%#v", hackatime.snapshot(), usage.snapshot(), codex.snapshot())
		if minute := now.Format("2006-01-02 15:04 -0700"); minute != lastMinute || weatherTag != lastWeather || spotifyTag != lastSpotify || calendarTag != lastCalendar || integrationsTag != lastIntegrations {
			p.renderWithServices(layout, now, liveServices)
			fb.blit(p.img)
			lastMinute = minute
			lastWeather = weatherTag
			lastSpotify = spotifyTag
			lastCalendar = calendarTag
			lastIntegrations = integrationsTag
		}
		select {
		case <-stop:
			return
		case err := <-serverErrors:
			log.Fatal(err)
		case <-ticker.C:
		}
	}
}
