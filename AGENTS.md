# DashboardOS agent guide

Use `README.md` for setup and operating procedures. Preserve these repository-specific constraints; keep task and release history elsewhere.

## Product contract

- Run as one native Go process on a Raspberry Pi 3 Model A+ with 512 MB shared RAM and a fixed 1920 × 1080 TV. Editing uses a phone or laptop; the TV must not need a browser, extra server, or hosted backend.
- Keep the sparse dark/mint composition: unboxed clock and weather, two main cards, and a compact bottom row. Files under `design/` are references only; render actual text and components.
- Use Danish UI text, 24-hour Europe/Copenhagen time with daylight-saving transitions, and metric weather. Label demo, stale, and offline data honestly; never invent live values.
- Keep the clock and cached content working offline. Bound all network requests and retries, run them in background workers, and never block rendering on them.
- `framebuffer_linux.go` supports only 1920 × 1080 `/dev/fb0`, zero pan offset, and RGB565 or RGB888. DRM-only systems need another backend; cross-builds and desktop previews do not prove display compatibility.

## Code map and invariants

- `main.go` owns runtime modes and the framebuffer loop. `render.go` paints the same frame for PNG previews, editor previews, and TV output.
- `layout.go` owns the versioned JSON contract: IDs, types, 12-column × 3-row bounds, overlap, colours, text limits, and one required clock. Keep `web/` and `editor.go` consistent with it.
- `editor.go` requires pairing or the optional HTML login from `login.go`, protects writes from cross-origin use, previews drafts, and saves atomically with revision checks and a previous-good copy. Public login requires HTTPS, bcrypt, secure cookies, generic errors, and throttling; keep credentials out of widget text and exports.
- `system.go` reads real memory, load, temperature, and uptime without shell commands. Keep unavailable metrics honest and refresh them off the rendering path.
- `mcp.go` and `mcp_tools.go` expose validated dashboard actions over loopback or OAuth from `oauth.go`. Preserve Host/Origin checks, PKCE, ChatGPT-only redirects, single-use codes, exact resource binding, token expiry, and revision-checked writes; never expose credentials, integration URLs, arbitrary shell access, or unauthenticated public MCP.
- `weather.go` fetches Open-Meteo only after configuration and caches readings privately; label stale or unavailable readings instead of replacing them with samples.
- `spotify.go` is read-only and uses OAuth PKCE with loopback redirects, never a client secret or LAN redirect. Serialize refreshes with disconnects and clear tokens when the client ID changes. Poll playback and download artwork in bounded background work, cache artwork by URL, and interpolate progress locally.
- `calendar.go` and `ical.go` merge private Google Calendar and AULA feeds. Allow only the exact HTTPS Google host or AULA and its subdomains, reject redirects, bound recurrence, deduplicate AULA events, and mark cached events stale after failures.
- `hackatime.go` and `usage.go` fetch only their documented APIs in bounded background workers. `codex.go` displays snapshots from the workstation's documented Codex app-server through an SSH-protected, paired loopback write; no Codex credentials run on the Pi. Keep private responses in mode-0600 caches outside exports and never substitute Amp telemetry or invented values for Codex/ChatGPT allowance.
- `tv.go` owns CEC power state and Europe/Copenhagen schedules. Use fixed `cec-ctl` arguments without a shell, default schedules to disabled, query before scheduled power changes, support overnight windows, and pause automation for 12 hours after manual power actions. Keep-awake only recovers standby during the on-window and must not claim to clear Sony's internal sleep timer. TV power actions stay in the paired editor, not MCP.

## Private data

- Keep private layouts, credentials, password hashes, OAuth client files, tokens, calendar URLs, integration caches, pairing codes, logs, `design/`, and signing keys out of Git and shared screenshots. Store private integration files beside the layout with mode 0600 and never print their contents.
- Startup and journal logs contain the current pairing code; redact them before sharing. `scripts/update.pub` is public, but its private key stays outside the repository. Keep demo data synthetic and retain third-party notices and attribution.

## Verification

- Run `go test ./...` and `go vet ./...` for Go changes; add `go test -race ./...` for editor, service, cache, concurrency, or update changes. Run `node --check web/app.js` and exercise affected editor interactions at phone and desktop widths.
- Inspect rendered PNGs for every affected TV state. For Pi deployments, inspect the real framebuffer or TV rather than relying on fixtures or cross-builds.
- Cross-build with `GOOS=linux GOARCH=arm GOARM=7 go build -o /tmp/dashboardos-armv7 .` (`GOARCH=arm64` on 64-bit Pi OS), then test on the Pi. Use `scripts/pi-check.sh` and record HDMI mode, overscan, framebuffer format, resources, temperature, reboot, and network-loss behavior for Pi-facing changes.
- Exercise TV schedules against a fake CEC transport first. Test standby, wake, source selection, keep-awake and manual pause on the real TV only with the user's approval, and report each operation separately.
- Test signature/checksum rejection, installation, and rollback for update changes. Preserve the previous executable and private state after failure. Identify removable disks before imaging and preserve user data unless erasure is authorized.

## Releases and managed Pis

- Pushing `main` never deploys. A `vN.N.N` tag runs `.github/workflows/release.yml` to build and sign ARM assets; never present a manual development build as a signed release.
- `update.go` verifies signatures, checksums, and architecture. `apply_update.go` owns the root switch, restart, and rollback; the editor stages only verified releases.
- Before debugging a missing Pi feature, check `/opt/dashboardos/current -version` and loopback `/api/health`; do not assume a commit or push is deployed.
- Managed updates install through the paired editor without sudo. Restarting requires pairing again; updates preserve the layout and private integration state.
