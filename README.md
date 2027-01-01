![Logo](logo.svg)

# DirectStreamer

DirectStreamer is a high-performance, containerized streaming solution designed for Android TV, focusing on direct-play playback with enhanced HDR/Dolby Vision support and automated deployment.

why you say? many of the current options have horrible HDR compatibility issues


<img width="1920" height="1080" alt="android-demo-1080p" src="https://github.com/user-attachments/assets/1fd51ed7-1cc9-4098-890d-84f3b0dd4ce5" />
<img width="1920" height="1080" alt="webui-demo-1080p" src="https://github.com/user-attachments/assets/22c4c34d-eda9-467f-8738-613539012f6a" />



## ✨ Key Features

*   **Direct Play Architecture:** Minimalistic Player UI with a modular Go backend serving media files directly to the client.

*   **Minimalistic Interface**
    *   Only show a list of files sorted by latest
    *   Simplified Player UI to be as light as possible
    *   APK built on the fly (~7MB) with an in-app **Update APK** button and WebUI download link
    *   OSD text overlay in the player (can be turned off in WebUI settings for a distraction-free movie watching experience)

*   **WebUI** for browsing, playback, settings, custom URL playback, and live logs
    *   Web Interface at port `8282` with live file search/filtering and playback in browser or on Android TV
    *   Drag-and-drop local video file or URL box in the **Play URL** tab with zero-disk WebSocket + HTTP range relay to stream local files directly to your TV
    *   Live log viewer and runtime configuration editor (`ds-store/config.json`)

*   **Enhanced HDR & Dolby Vision:**
    *   Detect DoVi/HDR10/HLG in media files and automatically select the correct decoder (bypasses Android/Amlogic quirks)
    *   Disable DoVi 07.06 (Profile 7) and force fallback to HDR10 (`fallback=yes`)
    *   Force hardware Dolby Vision decoder for DV Profile 5/8 (`dvforce=yes` universal, or `dvforce=amlogic`)
    *   Holds HDR/Dolby Vision window mode when paused (and across seeks/retries) instead of dropping back to SDR

*   **Smart Playback & Audio:**
    *   Throttled streaming and OkHttp-backed playback with optional hardware tunneled playback (`tunneling`) to prevent mid-movie audio cutout/desync
    *   On-start FFmpeg audio transcoding (`enc_audio`) supporting `eac3`, `ac3`, `flac`, `aac`, and `opus` with configurable bitrate, bit depth, and channels, auto-loaded as an external audio track
    *   Smart Seek functionality for smooth navigation (`Left`/`Right` D-pad to seek)
    *   Real-time subtitle and audio track cycling with hold-to-cycle support (`Up` D-pad for subtitles, `Down` D-pad for audio)

*   **Automated Deployment:** Seamless "One-Click" build and install process using Docker and ADB (Android Debug Bridge), plus in-app APK updates from the backend.

*   **Debug Monitoring:**
    *   Automatic detection of HDR10, HLG, and Dolby Vision profiles via `ffprobe` in Docker logs
    *   Built-in monitoring for LG OLED (WebOS) TVs to track HDMI input formats and signal changes in real-time in Docker logs
    *   Built-in Logcat monitoring (app, media/codecs, HDMI, or full) directly to Docker logs
    *   Persistent storage for TV/ADB authentication keys and configuration in `ds-store/`

## Notes
* Very much a work in progress
* Am not a coder, ive used Gemini AI but feel free to help improve it tho, there is a reason why ive released it under GPLv3

## Tested Hardware
* Mostly tested on my [Xiaomi TV Box S (3rd Gen) aka Twilight](https://www.androidtv-guide.com/streaming-gaming/xiaomi-tv-box-s-v3/)
  Should hopefully work on other Android TV devices with Dolby Vision support, as decoder selection is hardware-agnostic.

## 🚀 Getting Started

on your android tv device
1. Enable ADB or MiTV ADB Debugging under Developer Options (it shows up after you press about 7 times on Android TV Build in **Settings > System > About**, then under **Settings > System** or the Quick Settings menu)

on your server
* `apt-get install docker.io docker-compose-v2 nano` (Ubuntu)
* `git clone https://github.com/nwgat/DirectStreamer && cd DirectStreamer`
* `./setup.sh` (reads `.env` or creates it if missing, generates a per-host signing key at `ds-store/signing.keystore` if absent so in-app **Update APK** upgrades cleanly across rebuilds, then runs `docker compose up -d`; use `./setup.sh --reconfigure` to edit `.env` or `./gen-keystore.sh` standalone)
* Optional: `nano ds-store/config.json` (change `tv_ip` and `hdmi_check_ip` to your IPs, or configure them in the WebUI)
* Open the WebUI at `http://<BACKEND_IP>:8282`

## Todolist, Known Issues List

All
- [x] release the code
- [x] hope stability works out with high bitrate files
- [x] use `config.json` file

WebUI
- [x] Web Interface has backend with playback/browse
- [x] Web Interface has custom URL option, drag-and-drop local file relay, and a menu
- [x] Web settings, ADB, logcat, and HDMI log options in Web Interface
- [x] Web Interface has viewable logs
- [x] Proper search/filter in Web Interface
- [ ] Ability to set subtitle brightness

Backend
- [x] Audio transcoding on the backend (FFmpeg on-start) to improve support on devices without certain codecs
- [ ] Ability to tweak throttling buffer
- [ ] Restart supervisor task instead of restarting container for ADB/logcat stuff

Android TV App
- [x] OSD - seeking (`0:23:41 / 1:30:34`)
- [x] OSD - convert toast to text overlay instead
- [x] External Audio and subtitle support (`.srt`/`.ass` for subs, `.eac3`/`.ac3`/`.flac` for audio)
- [x] Hold-to-cycle for subtitle and audio tracks
- [x] In-app Update APK button
- [x] Optional hardware tunneled playback for A/V sync
- [x] Hold the HDR mode when paused / seeking
- [ ] Fix weird issue with playback on TV from webserver listview
- [ ] Fix HDR detection to include full profile names (`dv07.06` etc.) in Docker logs
- [ ] Remember last position
- [ ] OSD more seeking options (5min/3min/30s/15s/10s?)
- [ ] Optimize/minimize the build and installer APK/AAB
- [ ] Improve branding, icons, Web Interface colors/logo

`x` = fixed (i hope)

## ❤ Made with these Projects
Built with Alpine, Golang, Docker, ffmpeg, Android SDK, Gradle
