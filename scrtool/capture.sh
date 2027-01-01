#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${BASE_URL:-http://host.docker.internal:8282}"
OUT_DIR="${OUT_DIR:-/output}"
CAPTURE_WEBUI="${CAPTURE_WEBUI:-yes}"
CAPTURE_ANDROID="${CAPTURE_ANDROID:-yes}"
APK_PATH="${APK_PATH:-}"

mkdir -p "$OUT_DIR"

if [[ "$CAPTURE_WEBUI" == "yes" ]]; then
  echo "[scrtool] Capturing WebUI at 1920x1080 from ${BASE_URL}..."
  node -e '
    const { chromium } = require("playwright");
    (async () => {
      const browser = await chromium.launch();
      const page = await browser.newPage({ viewport: { width: 1920, height: 1080 }, deviceScaleFactor: 1 });
      await page.goto(process.env.BASE_URL, { waitUntil: "domcontentloaded", timeout: 30000 });
      await page.waitForSelector("img", { timeout: 10000 }).catch(() => {});
      await page.evaluate(async () => {
        const imgs = Array.from(document.querySelectorAll("img"));
        await Promise.all(imgs.map(img => img.complete ? Promise.resolve() : new Promise(r => {
          img.addEventListener("load", r, { once: true });
          img.addEventListener("error", r, { once: true });
          setTimeout(r, 15000);
        })));
      });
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
  trap 'kill "$EMU_PID" 2>/dev/null || true' EXIT

  adb wait-for-device
  while [[ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" != "1" ]]; do
    sleep 2
  done

  if [[ -n "$APK_PATH" && -f "$APK_PATH" ]]; then
    echo "[scrtool] Installing ${APK_PATH}..."
    adb install -r "$APK_PATH"
    adb shell am start -n ninja.nwgat.directstreamer/.MainActivity
    sleep 4
  fi

  echo "[scrtool] Capturing Android TV screenshot at 1080p..."
  adb exec-out screencap -p > "${OUT_DIR}/android-demo-1080p.png"
  echo "[scrtool] Saved ${OUT_DIR}/android-demo-1080p.png"
fi
