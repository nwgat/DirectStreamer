#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8282}"
OUT_DIR="${OUT_DIR:-/output}"
CAPTURE_WEBUI="${CAPTURE_WEBUI:-yes}"
CAPTURE_ANDROID="${CAPTURE_ANDROID:-yes}"
APK_PATH="${APK_PATH:-/scrtool/ds-client.apk}"
DEMO_MODE="${DEMO_MODE:-yes}"

DS_PID=""
EMU_PID=""

cleanup() {
  [[ -n "$EMU_PID" ]] && kill "$EMU_PID" 2>/dev/null || true
  [[ -n "$DS_PID" ]] && kill "$DS_PID" 2>/dev/null || true
}
trap cleanup EXIT

mkdir -p "$OUT_DIR"

# Start bundled ds-server in demo mode if nothing is already listening on BASE_URL
if ! curl -fsS "${BASE_URL}/api/config" >/dev/null 2>&1; then
  if command -v ds-server >/dev/null 2>&1; then
    echo "[scrtool] Starting bundled ds-server (demo_mode=${DEMO_MODE})..."
    mkdir -p /tmp/ds-demo
    printf '{"demo_mode":"%s","view_mode":"poster"}\n' "$DEMO_MODE" > /tmp/ds-demo/config.json
    CONFIG_PATH=/tmp/ds-demo/config.json AUDIO_CACHE_DIR=/tmp/ds-demo/audio-cache ds-server &
    DS_PID=$!
    for _ in $(seq 1 30); do
      if curl -fsS "${BASE_URL}/api/config" >/dev/null 2>&1; then
        break
      fi
      sleep 0.5
    done
  else
    echo "[scrtool] ERROR: Nothing listening on ${BASE_URL} and ds-server not found." >&2
    exit 1
  fi
fi

if [[ "$CAPTURE_WEBUI" == "yes" ]]; then
  echo "[scrtool] Capturing WebUI at 1920x1080 from ${BASE_URL}..."
  node -e '
    const { chromium } = require("playwright");
    (async () => {
      const browser = await chromium.launch();
      const page = await browser.newPage({ viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
      await page.goto(process.env.BASE_URL, { waitUntil: "domcontentloaded", timeout: 30000 });
      await page.waitForSelector("img", { timeout: 10000 }).catch(() => {});
      const stats = await page.evaluate(async () => {
        const imgs = Array.from(document.querySelectorAll("img"));
        await Promise.all(imgs.map(img => img.complete ? Promise.resolve() : new Promise(r => {
          img.addEventListener("load", r, { once: true });
          img.addEventListener("error", r, { once: true });
          setTimeout(r, 15000);
        })));
        return {
          total: imgs.length,
          loaded: imgs.filter(i => i.naturalWidth > 0).length
        };
      });
      console.log("[scrtool] WebUI posters:", stats);
      await page.waitForTimeout(500);
      await page.screenshot({ path: `${process.env.OUT_DIR}/webui-demo-1080p.png`, fullPage: false });
      await browser.close();
    })().catch((err) => { console.error(err); process.exit(1); });
  '
  echo "[scrtool] Saved ${OUT_DIR}/webui-demo-1080p.png"
fi

if [[ "$CAPTURE_ANDROID" == "yes" ]]; then
  echo "[scrtool] Starting Android TV 1080p emulator (tv_1080p)..."
  emulator -avd tv_1080p -no-window -no-audio -no-boot-anim -gpu swiftshader_indirect &
  EMU_PID=$!

  adb wait-for-device
  while [[ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" != "1" ]]; do
    sleep 2
  done

  if [[ -n "$APK_PATH" && -f "$APK_PATH" ]]; then
    echo "[scrtool] Installing ${APK_PATH}..."
    adb install -r "$APK_PATH"
    adb shell am start -n ninja.nwgat.directstreamer/.MainActivity
    sleep 3
    if [[ "$DEMO_MODE" == "yes" ]]; then
      adb forward tcp:8080 tcp:8080 >/dev/null 2>&1 || true
      curl -fsS "http://127.0.0.1:8080/config?demo_mode=yes&view_mode=poster" >/dev/null 2>&1 || true
    fi
    sleep 5
  fi

  echo "[scrtool] Capturing Android TV screenshot at 1080p..."
  adb exec-out screencap -p > "${OUT_DIR}/android-demo-1080p.png"
  echo "[scrtool] Saved ${OUT_DIR}/android-demo-1080p.png"
fi
