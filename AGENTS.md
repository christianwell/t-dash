# DashboardOS contributor guidance

- Follow `README.md` for build, editor, Pi installation and update instructions. Run `go test ./...` for Go changes; run `node --check web/app.js` for editor JavaScript changes.
- Target one Raspberry Pi 3 Model A+ with 512 MB RAM and one 1920 × 1080 TV. Keep the TV renderer native and the phone editor served by the same Go process; do not add a resident TV browser or hosted backend.
- Keep the TV on one fixed screen and the editor in Danish. Use 24-hour Europe/Copenhagen time and metric weather. Offline clock and cached readings must remain usable without network access.
- Treat `config/demo.json` as synthetic example data. Keep personal config, weather caches, pairing codes, signing keys and private mockups out of commits. Never copy private `design/` images into public assets or embed them as the UI.
- Reuse the versioned layout validation, atomic save and preview renderer when adding widgets. Background fetches must have bounded timeouts and must not block drawing. Require pairing for LAN writes.
- Keep software updates signed and checksum-verified, with a root-owned installer and rollback that leaves local config intact. Never add arbitrary command execution to the editor.
- A desktop build, emulator or screenshot cannot establish Pi/display compatibility. Test actual HDMI mode, framebuffer format, RSS, swap and restart behavior on the Pi before claiming hardware support; `scripts/pi-check.sh` records the resource baseline.
