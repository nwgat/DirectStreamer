# DirectStreamer Project Rules

## Architecture & Stack
- **Backend (`backend/`):** Go server on Alpine Linux (port 8282) handling media serving, HTTP range/WebSocket zero-disk relay, on-start FFmpeg audio transcoding (`enc_audio`), `ffprobe` HDR/DoVi detection, ADB/Logcat control, and LG WebOS HDMI monitoring.
- **WebUI (`frontend/`):** Lightweight web interface for browsing, playback, live logs, and runtime config (`ds-store/config.json`).
- **Android TV Client:** Minimalistic native Android TV player (~7MB APK built on the fly via Gradle/Android SDK, signed with `ds-store/signing.keystore` for in-app updates).
- **Deployment:** Containerized via `Dockerfile`, `docker-compose.yml`, and `setup.sh`.

## Critical Domain Constraints
- **HDR / Dolby Vision:** Never break DoVi Profile 7 fallback (`fallback=yes` -> HDR10), hardware DoVi forcing (`dvforce=yes` / `amlogic`), or HDR window retention during pause/seek.
- **Audio & Streaming:** Keep OkHttp + hardware tunneled playback (`tunneling`) intact; preserve zero-disk streaming for local drag-and-drop relays.
- **Persistence:** Runtime state, keys, and `config.json` live in `ds-store/`—never hardcode IPs or secrets.
- **Build Size & Simplicity:** Keep the Android APK minimal (~7MB target) and UI/OSD lightweight for D-pad navigation.

## Coding & Token Efficiency (Gemini Helium)
- **Scope:** Only inspect and edit the specific layer (`backend/`, `frontend/`, or Android app) needed for the task. Do not refactor unrelated modules.
- **Go style:** Idiomatic Go with explicit error handling (`if err != nil`), minimal dependencies, and `CGO_ENABLED=0` compatibility on Alpine.
- **Verification:** Run targeted checks (`go vet ./...` / `go test ./...` in `backend/`, or Gradle build check for Android changes) once per logical fix rather than after every small edit.
- **Conciseness:** Provide direct diffs and brief, actionable notes—skip long explanations.
