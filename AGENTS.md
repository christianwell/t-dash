# DashboardOS contributor guidance

Follow `README.md` for how to run the app, use the phone editor, install on a Pi, and make signed releases. This file captures the constraints that are easy to miss when changing code.

## Product and hardware

- One Raspberry Pi 3 Model A+ with 512 MB shared RAM drives one 1920 × 1080 TV. The TV has one fixed, non-scrolling screen; all editing happens on a phone or laptop. Do not require a resident Chromium/Electron process, another server, or a hosted backend.
- Keep the sparse TV composition: unboxed clock and weather, two main cards, compact bottom row, dark background and restrained mint accents. The private design images under `design/` are references only; render actual text and components rather than shipping their pixels.
- UI text is Danish; time is 24-hour Europe/Copenhagen with daylight-saving transitions; weather is metric. Label sample values as demo, stale readings as stale, and unavailable live data as offline. Clock and cached content must remain usable without Wi-Fi.
- Pi display support is conditional. `framebuffer_linux.go` accepts a 1920 × 1080, RGB565 (16-bit) or RGB888 (32-bit) `/dev/fb0` with zero pan offset. A DRM-only system with no fbdev emulation needs a separate backend; do not infer support from a cross-build or desktop preview.

## Where behavior lives

- `main.go` owns runtime modes: PNG preview, paired HTTP editor, framebuffer loop, version display, and root update helper. `render.go` paints the same image for PNG previews, the editor preview and framebuffer output. Keep these paths visually consistent.
- `layout.go` defines the versioned JSON layout and validates widget IDs, supported types, 12-column × 3-row bounds, overlap, colours, text limits and the single required clock. Preserve those invariants when changing the editor in `web/` or the JSON endpoints in `editor.go`.
- The phone editor previews drafts and writes the private layout atomically, with a previous-good copy and revision checks. Require pairing for LAN reads and writes, and protect state-changing requests against cross-origin use. Do not put credentials into widget text or the exported layout.
- `weather.go` is the optional Open-Meteo adapter. Keep requests and retries bounded, cache readings beside the private layout, and never block a render on network I/O. Show real data only after a place is configured and a reading arrives.
- `spotify.go` is the optional read-only now-playing adapter. Use OAuth PKCE with a loopback redirect, never a client secret or arbitrary LAN redirect. Keep tokens and the editor-saved client ID beside the private layout with mode 0600, out of exported layouts, and serialize refreshes with disconnects. Changing client IDs clears the previous app's tokens. Playback polling must not block rendering.
- `calendar.go` merges private Google Calendar and AULA iCal feeds; `ical.go` parses events and bounded recurrence. Only allow the exact HTTPS Google host or AULA and its subdomains, and reject redirects. Keep secret URLs and cached events beside the private layout with mode 0600, never in exported layouts. Deduplicate overlapping AULA feeds and label cached events stale after failed refreshes.
- `update.go` verifies GitHub release signatures and downloads; `apply_update.go` is the root-owned switch-and-rollback helper. The editor must only stage signed, checksum-checked, architecture-matched releases. Preserve the prior executable and private layout across an unsuccessful update.

## Public and private files

- `config/demo.json` contains synthetic sample data. Keep local layouts, weather caches, pairing codes, logs, private mockups in `design/`, and private signing keys out of Git. The tracked `scripts/update.pub` is the public verification key; the corresponding private key must remain outside the repository.
- The source is MIT licensed. Bundled Lato fonts carry their own license in `assets/LATO-LICENSE.txt`. Retain attribution when adding third-party assets or API data.
- `.github/workflows/release.yml` builds signed ARM assets only on a version tag. A push to `main` does not install an update on a Pi. Do not present a manually built development binary as a signed release.

## Verification

- For Go changes, run `go test ./...` and `go vet ./...`; use `go test -race ./...` for concurrent editor, cache or update changes. For editor JavaScript, run `node --check web/app.js` and exercise affected interactions at phone and desktop widths.
- For Pi-facing changes, cross-build with `GOOS=linux GOARCH=arm GOARM=7 go build -o /tmp/dashboardos-armv7 .` and test on the actual Pi before claiming compatibility. On a 64-bit Pi OS, build for `GOARCH=arm64` instead.
- On the Pi, record actual HDMI mode, overscan, framebuffer format, process RSS, CPU, MemAvailable, swap, temperature, reboot and network-loss recovery. `scripts/pi-check.sh` samples resource use for a chosen duration; the desktop's numbers cannot substitute for it.
- When changing updates or provisioning, test signature/checksum rejection, successful installation, and rollback. Identify the removable disk before imaging it; preserve user data unless its erasure is authorized.
