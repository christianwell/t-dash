# DashboardOS

An early TV dashboard based on `design/image.png`: one fixed 1920 × 1080 dark screen with an unboxed clock and weather, two main cards and a compact bottom row. The Danish/Copenhagen clock and Pi system readings are live; weather, Spotify playback, Google Calendar events, Hackatime coding activity, Codex quota and Token Pass credit become live when configured. Notes and tasks can be managed through the editor or MCP. The phone editor and Linux framebuffer use the same native renderer for previews and TV output. There is no browser running on the TV.

## Run it

Go 1.22 or newer:

```sh
go test ./...
go run . -config config/demo.json -output preview.png
```

Open `preview.png` to inspect the actual renderer. On a Pi with Raspberry Pi OS Lite, a 1920 × 1080 RGB565 (16-bit) or RGB888 (32-bit) `/dev/fb0`, and appropriate device permissions:

```sh
go build -o dashboardos .
./dashboardos -fb /dev/fb0 -listen 0.0.0.0:8080
```

For editor-only development without the TV, run `go run . -listen 127.0.0.1:8080` and open <http://127.0.0.1:8080> on this machine. For a phone on the same trusted LAN, use `-listen 0.0.0.0:8080` and open `http://PI-LAN-IP:8080`. Enter the long pairing code printed **once on the Pi terminal at startup**; keep it private. Editor HTTP traffic is unencrypted, so do not expose this port to the internet or an untrusted Wi-Fi network without the HTML login and HTTPS setup below. Sessions last until the process restarts; restarting prints a new code and requires pairing again. The TV still runs without the network.

Tap a box on the preview or in the list, drag it to a free position, or change its column, row, width, height, accent, heading and text. Add or remove boxes when space allows. The clock stays in the header; notes, activity and spending are optional. Notes and tasks hold up to five visible lines; compact boxes show the first two and a `+N` count for the rest. The first task added through MCP replaces the sample tasks. System text is not editable because the box reads live temperature, memory, load and uptime from the Pi every 15 seconds. Projects and AI-forbrug use their connection forms rather than editable text lines. Each change previews before saving; **Gem på skærmen** persists the layout to the private `config/local.json`, with a previous-good backup and stale-editor protection. The TV checks for a new layout once per second. **Fortryd trin** and **Gendan trin** step through draft edits, including adding, removing and resetting boxes; consecutive typing in one field counts as one edit. **Kassér kladde** reloads the saved state, **Nulstil layout** restores the sample as an unsaved draft, and **Eksportér JSON** downloads the current draft (including text you entered; never store credentials in widget text). The sample `config/demo.json` stays unchanged.

Select **Vejret**, search for a place and select one of the matches, then save. The Pi fetches current temperature and conditions from [Open-Meteo](https://open-meteo.com/) every 15 minutes after a successful fetch, retrying once a minute on failures. The provider receives the selected coordinates; no key is needed. Weather is cached privately beside the layout (`config/local.json.weather.json`) across restarts. A failed fetch leaves the last reading visible and labels it **FORÆLDET**, while a first fetch with no connection shows **OFFLINE** rather than invented numbers. **Brug eksempeldata i stedet** switches that card back to demo mode. Open-Meteo data are licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/); attribution appears beside live weather on the TV and as a link in the editor. The free API is for non-commercial use.

### Widget gallery

Choose **Tilføj en boks** to browse widgets grouped by purpose (Plan, Tid, Vejr, Medier, Teknik), search by name or use the group filter. The editor finds a free position automatically. If the screen is full, choose which existing box to replace in **Hvor skal den vises?**; unavailable choices explain when a wider box or free space is needed. The list of existing boxes is grouped by screen row. **Udskift denne boks** keeps the selected position, size and accent. After choosing a widget, adjust it in the settings below and save to apply changes to the TV. Undo restores the old contents.

**Regnudsigt** (`rain`) and **Dagslys** (`sunlight`) share the location in **Vejret**. **Næste aftale** (`nextevent`) uses the connected calendars and skips all-day and ongoing events. Without setup these cards show labeled examples. For **Verdensur** (`worldclock`), choose a time zone or set `lines[0]` to an IANA name such as `Asia/Tokyo`. **Fokusur** (`focus`) defaults to 25 minutes. Choose 1–90 minutes, start, pause, resume or reset, then save. The countdown starts at the button press and continues after closing the editor once saved.

Under **Medier**, **DemocracyCraft** counts players visible on the public maps of Reveille, Hamilton and Wilderness, not everyone logged into the server. **DC Realty** shows the latest property events and in-game prices when available. Adding either card to a preview or displaying it on the TV requests the corresponding public feed, without a login. The TV refreshes about once a minute. Failed refreshes show **FORÆLDET** with the last saved reading or **OFFLINE** if none exists. Only aggregate counts and event summaries are cached, without player names or positions.

Under **Tid**, **Weekend** counts down to your chosen Friday finish time (14:30 by default) and resets on Monday. In **Opgaver**, press Enter for the next task, ↑ to move a task up or ✓ to finish it. **Vis større** shows the draft without selection outlines. Save to apply changes to the TV.

### Automatic rotation

Select a card below the header and choose **Automatisk rotation → Tilføj en visning**. Add up to five alternatives, edit each under **Rediger visning**, and choose 30–60 seconds under **Skift visning**. The interval defaults to 45 seconds. **Slået fra** keeps your choices but only displays the original. Save to apply. Existing cards stay fixed unless you add a view. Clock and weather never rotate.

The TV and preview use the same clock boundaries. Each turn shows the next eligible view, skipping idle Spotify, inactive timers, empty lists and unconfigured feeds. If none qualify, the original stays visible. All views share the card's position, size and accent.

### Offline calendar and countdown

Choose **Månedskalender** or **Nedtælling** in the gallery. Both work offline and use the dashboard's Copenhagen date. The calendar starts on Monday and highlights today; in the compact bottom row it shows the current week and ISO week number instead of the full month. It does not display calendar-feed events; use **Aftaler** for those.

For a countdown, set the heading to the event name and choose its date. It counts calendar days, including across daylight-saving changes, shows **I morgen** and **I dag** near the date, then shows how many days have passed. An unset date shows **Vælg en dato**. In JSON or MCP, use type `month` or `countdown`; the countdown date is `lines[0]` in `YYYY-MM-DD` format. Existing layouts and the demo layout are unchanged.

## HTML login and Cloudflare Tunnel

For a public dashboard such as `https://dash-t.christianwell.xyz`, enable DashboardOS's own HTML username/password login. It uses bcrypt, a secure HttpOnly SameSite session cookie, generic login errors, and a 30-second pause after five failed attempts. The editor and its writes remain protected, and **Log ud** destroys the session. Sessions last until logout or a DashboardOS restart. Enabling this mode disables the pairing-code endpoint.

Create a private `username:bcrypt-hash` file with mode 0600. For example, `htpasswd -niBC 12 YOUR_USERNAME` reads the chosen password from standard input and prints the required line; save that line without exposing it in command arguments or Git. Start the loopback service with:

```sh
go run . -listen 127.0.0.1:18081 -auth-file /private/path/dashboardos.login
```

HTML-login cookies are marked Secure, so use this mode only behind HTTPS. For Cloudflare Tunnel, add the explicit hostname before any wildcard entry and restart `cloudflared`:

```yaml
- hostname: dash-t.christianwell.xyz
  service: http://127.0.0.1:18081
```

Cloudflare terminates public HTTPS and the existing outbound tunnel reaches the loopback Go service directly; no Caddy, public inbound port, or OpenAI credential is involved. The `/mcp` endpoint remains loopback-only unless OAuth MCP is explicitly enabled below.

### Link a separate public editor to the TV

The optional `DASHBOARDOS_TV_LINK` directory is for an editor-only host with HTML login and a public OAuth URL. The TV remains the only source of layouts, previews, integrations and MCP actions. The public host keeps its login and OAuth clients. If the TV goes offline, the editor returns 503 instead of writing its old local layout.

The deployed editor uses `~/.local/state/dashboardos/link` (0700), `~/.local/lib/dashboardos/tv.conf`, and the `dashboardos-link.service`, `dashboardos-stream.socket` and `dashboardos-stream@.service` user units in `scripts/`. The link unit needs lingering enabled, a private `~/.ssh/dashboardos-tv` key and the verified TV host key pinned in `~/.ssh/dashboardos-tv.hosts`. Enable only `dashboardos-link.service`; it starts the private socket. Never redirect its session output to a terminal or journal.

On the TV Pi, install `scripts/dashboardos-link.py` as `~/.local/lib/dashboardos-link` (0700) for a journal-reading user with OpenBSD netcat. Authorize only the dedicated public key with `restrict,command="/home/christian/.local/lib/dashboardos-link"` (adjust the absolute path for another user). The helper pairs over loopback, caches the session privately per service invocation and allows only a fixed connection to DashboardOS. To disconnect, stop and disable the link, stop the stream socket, remove the dedicated authorized key, and remove the editor's link override before restarting it. The separate public layout is not merged or overwritten.

## Spotify playback

The **Musik** box shows the track currently playing on your Spotify account. It uses Spotify's HTTPS API directly from DashboardOS; there is no browser on the TV and the integration cannot control playback. The app owner needs Spotify Premium for a Personal/development-mode app. Start by creating an app in the [Spotify Developer Dashboard](https://developer.spotify.com/dashboard), and add this exact redirect URI:

```text
http://127.0.0.1:8080/api/spotify/callback
```

For a local development run, start DashboardOS with the app's public client ID (no client secret is used):

```sh
go run . -listen 127.0.0.1:8080 -spotify-client-id 'DIT_CLIENT_ID'
```

On a managed Pi, select **Musik** in the paired editor, paste the client ID and choose **Gem**. It is stored as `layout.json.spotify-client` with mode 0600, requires no sudo, and survives restarts. Saving a different ID removes the previous app's tokens. Alternatively, set the ID through a systemd override with `sudo systemctl edit dashboardos.service`, then restart the service:

```ini
[Service]
Environment=DASHBOARDOS_SPOTIFY_CLIENT_ID=DIT_CLIENT_ID
```

Spotify only permits an HTTP redirect on a loopback address. If DashboardOS runs on your computer, open `http://127.0.0.1:8080`, select **Musik**, and choose **Forbind Spotify**. If it runs on the Pi, create a tunnel from your computer with `ssh -N -L 18080:127.0.0.1:8080 PI-BRUGER@PI-LAN-IP`, leave it running, and open `http://127.0.0.1:18080`. Spotify's PKCE flow accepts that different loopback port when the registered path matches. Pair, select **Musik**, and connect. Normal layout editing still works from a phone; only Spotify authorization requires this local-browser step.

The Pi refreshes playback every 5 seconds while a music box exists and respects Spotify's `Retry-After` response after rate limiting. DashboardOS requests only `user-read-currently-playing`, stores its access and refresh tokens privately beside the layout (`layout.json.spotify.json`, mode 0600), and never puts them in the exported layout. Playback changes do not require saving the layout. Empty playback, network failures and revoked access appear as idle, **OFFLINE** or a request to reconnect rather than demo content. **Afbryd Spotify** removes the saved tokens and returns the box to explicitly labelled demo text. The client ID can also be supplied through `DASHBOARDOS_SPOTIFY_CLIENT_ID` on development runs.

## Calendar agenda

Use [calendar.google.com](https://calendar.google.com/) to create and edit events, then select **Aftaler** in DashboardOS to show the next two on the TV. This is a read-only integration; the TV does not create or change events.

In Google Calendar on a computer, open **Settings → Settings for my calendars → your calendar → Integrate calendar**, then copy **Secret address in iCal format**. Paste it into **Privat iCal-adresse** and choose **Forbind kalender**. The address is a credential: do not publish it, put it in widget text, or include it in a shared screenshot. You do not need to make the calendar public. See [Google's secret-address instructions](https://support.google.com/calendar/answer/37648?hl=en).

A supervised child account can use Google Calendar only if that service and sharing option are available to the account. Google does not guarantee that every managed account exposes a secret iCal address. If the field is missing, a parent or administrator must allow it, or a parent can provide a separate shared calendar with its own private iCal address. This has not been verified against your child account.

For AULA, sign in at [aula.dk](https://www.aula.dk/) and open **Kalender → Kalendersynkronisering**. Add both the **ugekalender** and **årskalender** links in DashboardOS, one at a time with **Tilføj kalender**. AULA events are labelled on the TV. Messages, posts and the separate ugeplan are not part of AULA's calendar feeds.

DashboardOS merges up to eight feeds and deduplicates overlapping events from AULA's week and year calendars. It accepts only HTTPS Google Calendar addresses and `aula.dk` or its subdomains, and rejects redirects. It fetches feeds every five minutes while an agenda box exists, supports all-day events, Danish time zones, daily/weekly/monthly/yearly recurrence, exclusions, moved occurrences and cancellations, and converts event times to Europe/Copenhagen. Secret addresses and cached events live in `layout.json.calendar.json` with mode 0600, separate from the exported layout. A failed refresh keeps cached events and marks them **FORÆLDET**; with no cached events it shows **OFFLINE**. **Afbryd kalender** deletes all private addresses and cached events. Recurrence expansion uses the MIT-licensed `rrule-go` package; its notice is in `licenses/rrule-go.txt`.

## Hackatime

The **Projekter** card displays Hackatime coding activity. Select it in the editor to connect the service.

For Hackatime, copy the API key from <https://hackatime.hackclub.com/my/settings> and choose **Forbind**. DashboardOS reads today's `statusbar/today` total and `my/heartbeats/most_recent` once per minute. A latest heartbeat no more than five minutes old counts as coding now. The card shows today's total and latest project; no editor history or source code is fetched.

Hackatime credentials and cached responses live in `layout.json.hackatime.json` with mode 0600, separate from the exported layout. Failed refreshes retain cached data and mark it **FORÆLDET**. **Afbryd** deletes the credential and cache. Old `layout.json.github.json` files from earlier versions are no longer read; remove them from a private installation if they still exist.

## Token Pass and AI Gateway credit

Select **AI-forbrug** and paste a **standard** Vercel AI Gateway API key, not a Token Pass-scoped key. DashboardOS calls `GET https://ai-gateway.vercel.sh/v1/credits` every five minutes and displays Token Pass remaining credit and reset time when an active pass exists, plus the separate AI Gateway balance. Values are USD. `total_used` is lifetime credit used, not today's spending. A null Token Pass balance is shown as unknown rather than zero.

The key and cached reading live in `layout.json.ai-usage.json` with mode 0600 and are never included in layout exports. Failed refreshes mark cached values **FORÆLDET**; disconnecting deletes both.

## Automatic Codex usage

Each ring shows the percentage **remaining** for one Codex window. It turns amber at 25% and red at 10%. After a reset, **Afventer nye tal** replaces that ring until the computer sends fresh data. A separate live balance in the header shows Token Pass credit when active, otherwise AI Gateway credit.

The **AI-forbrug** card also shows signed-in Codex/ChatGPT quota percentages for the short and weekly windows. The Codex CLI on your computer must already be signed in with ChatGPT (not an API key). DashboardOS does not read OpenAI API billing, Amp telemetry or Token Pass as a substitute for Codex quota. Codex's [documented app-server](https://developers.openai.com/codex/app-server) supplies `account/rateLimits/read` on the computer; a five-minute user timer sends only the percentages, window lengths, reset times and observation time through SSH to the Pi's loopback-only paired editor. No OAuth credentials leave the computer. The Pi stores snapshots in `layout.json.codex.json` (mode 0600), outside layout exports. When the computer is off or SSH fails, the TV shows **FORÆLDET** after 15 minutes rather than presenting outdated numbers as live.

On the computer that runs Codex, set up the user timer after the new DashboardOS release is installed on the Pi:

```sh
python3 scripts/codex-sync.py --check
install -Dm755 scripts/codex-sync.py "$HOME/.local/share/dashboardos/codex-sync.py"
install -Dm644 scripts/dashboardos-codex.service "$HOME/.config/systemd/user/dashboardos-codex.service"
install -Dm644 scripts/dashboardos-codex.timer "$HOME/.config/systemd/user/dashboardos-codex.timer"
systemctl --user daemon-reload
systemctl --user enable --now dashboardos-codex.timer
systemctl --user start dashboardos-codex.service
```

The computer needs working passwordless `ssh christian@dashboardos.local` and permission to read the `dashboardos.service` journal on the Pi. The timer works while this computer's user session is running; it cannot update while the computer is off. Use `systemctl --user status dashboardos-codex.service` to check errors, `systemctl --user disable --now dashboardos-codex.timer` to stop updates, or `python3 scripts/codex-sync.py --host USER@HOST` for another Pi. This setup uses the Pi's rotating pairing code only inside the Pi, over loopback; no SSH password is needed. HTML-login mode disables the pairing route and requires a different integration.

## TV schedules and keep-awake

DashboardOS auto-detects `/dev/cec0`, so existing managed Pis do not need a systemd change; the managed service also passes `-cec /dev/cec0` explicitly. Install `v4l-utils` so `/usr/bin/cec-ctl` exists. The `dashboardos` service user already receives the `video` supplementary group. No root helper, shell command, or MCP power tool is used.

Under **TV / HDMI-CEC**, choose daily on and off times in Europe/Copenhagen. Overnight windows such as 18:00–02:00 are supported. The schedule is disabled by default. At the on time, DashboardOS sends CEC `Image View On`, then selects the Pi's detected physical HDMI address with `Active Source`. At the off time, it sends `Standby`. Scheduled power commands only run after a successful power-status query and are retried in the background.

**Hold vågen** wakes the TV after unexpected standby during the scheduled on-window. It cannot clear Sony's internal sleep-timer setting directly. Manual **Tænd nu** or **Sluk nu** pauses automation for 12 hours so the schedule does not immediately undo the requested state; **Pause i 12 timer** and **Fortsæt automatik** control that override without changing power. The schedule and pause survive restarts in `layout.json.tv.json` with mode 0600.

CEC standby and power-status reading have been verified on the Sony TV. Automatic wake, input selection, schedules, and keep-awake still require an on-device test before they should be considered reliable.

Build an ARMv7 binary from a desktop with `GOOS=linux GOARCH=arm GOARM=7 go build -o dashboardos-armv7 .`. On a 64-bit Pi OS, use `GOOS=linux GOARCH=arm64` instead. **Neither build proves display compatibility.** The framebuffer mode requires the exact resolution, RGB565 or 32-bit RGB colour channels and zero pan offset; a DRM-only setup without `/dev/fb0` needs a different display backend. Do not replace the active desktop framebuffer without checking which display it controls. On a Pi that boots to a text console, add `vt.global_cursor_default=0 consoleblank=0` to the single line in `/boot/firmware/cmdline.txt` and reboot so the console cursor does not draw over the dashboard or blank the TV.

## MCP and ChatGPT

DashboardOS exposes a Streamable HTTP MCP endpoint at `http://127.0.0.1:8080/mcp` in the same Go process as the editor. By default it accepts only loopback connections, validates the Host and any Origin header, and is not paired-editor or internet accessible. Do not expose it publicly without the OAuth mode below. The TV, editor and all boxes work without MCP or an internet connection.

The server provides eight tools:

- `dashboard_status` reads the saved layout and live weather, music, calendar and Pi health without returning credentials, tokens or calendar URLs.
- `dashboard_add_box` creates any supported non-clock box, with automatic or explicit placement and optional title, text, accent and weather location.
- `dashboard_update_box` edits an existing box's title, text and accent. System text remains live.
- `dashboard_show_note` creates or updates a Notes box with up to five short lines. Creating one requires a free four-column grid space.
- `dashboard_add_task` and `dashboard_complete_task` manage real tasks; completing removes the matching task.
- `dashboard_move_box` validates a new position and size on the existing grid.
- `dashboard_remove_box` removes an optional box; the required clock stays protected.

MCP writes use the same validation, atomic previous-good backup and revision checks as the phone editor. An editor with a stale revision must reload rather than overwrite an assistant's changes.

For another MCP client on your computer, forward the loopback endpoint over SSH and configure the client to use `http://127.0.0.1:18081/mcp`:

```sh
ssh -N -L 18081:127.0.0.1:8080 PI-BRUGER@PI-LAN-IP
```

For public ChatGPT MCP, enable OAuth with the canonical HTTPS origin in addition to `-auth-file`:

```sh
go run . -listen 127.0.0.1:18081 -auth-file /private/path/dashboardos.login -public-url https://dash-t.christianwell.xyz
```

DashboardOS publishes OAuth protected-resource and authorization-server metadata, supports ChatGPT dynamic client registration, and uses authorization codes with S256 PKCE. Redirects are restricted to ChatGPT, codes expire after two minutes and are single-use, and opaque access tokens expire after eight hours. Rotating refresh tokens expire after 30 days and are single-use. Tokens are hashed in memory and bound to the exact `/mcp` resource; client registrations live in `layout.json.oauth-clients.json` with mode 0600. Restarting expires browser sessions and tokens but keeps client registrations.

In [ChatGPT Plugins](https://chatgpt.com/plugins), choose **Add custom MCP server**, enter `https://dash-t.christianwell.xyz/mcp`, and select **OAuth** with dynamic client registration. ChatGPT opens the normal DashboardOS HTML login; sign in and choose **Giv adgang**. No API key or OpenAI Platform tunnel is needed. An [OpenAI Secure MCP Tunnel](https://developers.openai.com/api/docs/guides/secure-mcp-tunnels) remains an alternative if public MCP is disabled.

After installing the plugin, select it in a chat and ask, for example, “Show a three-line evening plan on DashboardOS” or “Create a new box with my morning routine.” ChatGPT normally asks before write tools. A real ChatGPT connection requires your account and workspace permission; the repository tests exercise the OAuth and MCP flows without confirming that external account behavior.

## Architecture decision

The appliance uses Go software drawing into one RGBA frame, with PNG output for desktop/editor inspection and a direct framebuffer blit. Its small local HTTP service is served by the same process. Only configured weather, Spotify, calendar, Hackatime and AI Gateway boxes make external requests, on bounded background workers; drawing never waits on the network. The unboxed clock and sparse cards follow `image.png`; private files under `design/` are never used as runtime assets. Lato is bundled under SIL OFL 1.1; see `assets/LATO-LICENSE.txt`.

Glance is a server-rendered web dashboard, Homepage is a web app, and MagicMirror² uses Electron. Each would require a resident TV browser (or Electron) on top of its server for this appliance. They remain options if measurements on the **Pi 3 Model A+** show adequate headroom, but a desktop run cannot establish that. A native LVGL/DRM renderer could be a later alternative if the framebuffer path fails on the actual display; no LVGL dependency or Pi compatibility claim is made here.

The remaining milestones include long-running Pi/BRAVIA display and memory testing, then further data integrations. The editor has been exercised in a desktop browser at a narrow viewport, not yet on a real phone. CEC standby and power-status reading have been verified on the Sony; automatic wake, source selection and scheduled power remain hardware-test milestones.

## Signed software updates

The editor's **Opdater DashboardOS** section checks published, stable releases from [christianwell/t-dash](https://github.com/christianwell/t-dash/releases). Desktop and development builds show an explanation rather than an install button. On a managed Pi, the button appears only when a *newer* release has a manifest signed by the Pi's trusted Ed25519 public key. Binary downloads are streamed to a private staging directory with a 32 MB limit, checked against the signed SHA-256 digest and architecture, and only then offered to the root-owned `dashboardos-update.path` service. It switches a symlink, restarts DashboardOS, and reverts to the old binary if the new version does not answer the local health check within 30 seconds. The layout, weather cache, private Spotify tokens and calendar cache remain separate from binaries.

The private Ed25519 signing key lives **outside this repository** at `~/.config/dashboardos/release.pem` on the maintainer's machine; make an offline backup because GitHub Actions secrets cannot be read back. Its public half is committed as `scripts/update.pub`, and GitHub Actions uses the encrypted `DASHBOARDOS_RELEASE_KEY_B64` secret. The workflow in `.github/workflows/release.yml` builds ARMv7/ARM64 executables, signs their checksums and creates a release when a `vN.N.N` tag is pushed. Protect release tags and enable GitHub immutable releases before tagging. **Never commit or share the private key.** Verify the signed manifest and binary checksum before the *initial* Pi install. Install the public PEM on the Pi using `sudo sh scripts/install-pi.sh /path/to/dashboardos-linux-armv7 scripts/update.pub vN.N.N` (use the ARM64 binary on 64-bit Pi OS). The binary must report the matching version with `-version`. Review the installer and check `/dev/fb0` and the actual display mode first. The service listens on port 8080 on the trusted LAN; do not expose it to the internet.

The source is MIT licensed; the bundled Lato fonts retain their own [SIL OFL 1.1 license](assets/LATO-LICENSE.txt). Private mockups, personal configuration and signing keys are not part of the public source.

## Verify on the real Pi

Use `sh scripts/pi-check.sh PID 3600` after starting the dashboard. It records lifetime-average CPU, RSS, available memory, swap and temperature every ten seconds for one hour. The first Pi 3 Model A+ run on Raspberry Pi OS Lite 32-bit (Trixie) found 1920 × 1080 @ 60 Hz and RGB565 `/dev/fb0`; a one-minute sample after reboot showed 35–36 MB process RSS, 283–285 MB MemAvailable, 0.6–0.8% lifetime-average CPU, 39–41 °C, and no swap use. The service restarted automatically after one reboot without a crash. These are **not** one-hour stability or overscan results. Record actual BRAVIA overscan, forced-exit and Wi-Fi-loss behavior separately; check momentary refresh CPU with a process profiler on the Pi. The script does not change display modes, power settings or network state. No OOM kills or persistent swapping is the acceptance bar.
