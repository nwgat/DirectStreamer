#!/bin/sh

CONFIG_FILE="${CONFIG_PATH:-/ds-data/config.json}"
PORT="${PORT:-8282}"

if [ ! -f "$CONFIG_FILE" ]; then
    echo "ADB Manager: $CONFIG_FILE not found. Sleeping..."
    exec tail -f /dev/null
fi

read_cfg() {
    jq -r ".$1 // empty" "$CONFIG_FILE" 2>/dev/null
}

TV_IP=$(read_cfg tv_ip)
ADB_INSTALL=$(read_cfg adb_install)
LOGCAT=$(read_cfg logcat)
LOGCAT_MEDIA=$(read_cfg logcat_media)
LOGCAT_HDMI=$(read_cfg logcat_hdmi)
LOGCAT_FULL=$(read_cfg logcat_full)

if [ -z "$TV_IP" ] || [ "$TV_IP" = "0.0.0.0" ]; then
    echo "ADB Manager: No TV_IP configured. Sleeping..."
    exec tail -f /dev/null
fi

if [ "$ADB_INSTALL" != "yes" ] && [ "$LOGCAT_FULL" != "yes" ] && [ "$LOGCAT_HDMI" != "yes" ] && [ "$LOGCAT_MEDIA" != "yes" ] && [ "$LOGCAT" != "yes" ]; then
    echo "ADB Manager: All ADB features disabled. Sleeping..."
    exec tail -f /dev/null
fi

echo "================================================================"
echo "⏳ Waiting for Backend Server to start..."
while ! wget -q --spider "http://127.0.0.1:${PORT}/"; do
    sleep 1
done
echo "✅ Backend Server is up and running!"
echo "================================================================"

TARGET="${TV_IP}:5555"
echo "Connecting to TV at ${TARGET}..."
sleep 1
adb connect "$TARGET"
echo "----------------------------------------------------------------"
echo "⏳ WAITING FOR AUTHORIZATION..."
echo "👉 If this is your first time, PLEASE LOOK AT YOUR TV SCREEN AND SELECT 'ALWAYS ALLOW' 👈"
echo "----------------------------------------------------------------"
adb -s "$TARGET" wait-for-device
echo "✅ Device authorized successfully!"

if [ "$ADB_INSTALL" = "yes" ]; then
    echo "📦 Installing DirectStreamer APK on the TV..."
    if ! adb -s "$TARGET" install -r -f -d /app/public/DirectStreamer.apk; then
        echo "🗑️ Install failed (likely signature change); uninstalling existing app and retrying..."
        adb -s "$TARGET" uninstall ninja.nwgat.directstreamer || true
        adb -s "$TARGET" install -r -f -d /app/public/DirectStreamer.apk
    fi
    echo "🚀 Installation complete. Launching app on TV..."
    adb -s "$TARGET" shell am start -n ninja.nwgat.directstreamer/.MainActivity
fi

if [ "$LOGCAT_FULL" = "yes" ]; then
    echo "📝 Full Logcat enabled. Streaming ALL device logs..."
    adb -s "$TARGET" logcat -c
    exec adb -s "$TARGET" logcat
elif [ "$LOGCAT_HDMI" = "yes" ] || [ "$LOGCAT_MEDIA" = "yes" ] || [ "$LOGCAT" = "yes" ]; then
    adb -s "$TARGET" logcat -c
    REGEX=""
    [ "$LOGCAT_HDMI" = "yes" ] && REGEX="hdmitx"
    if [ "$LOGCAT_MEDIA" = "yes" ]; then
        [ -n "$REGEX" ] && REGEX="${REGEX}|mediacodec|omx|amlogic|dolby|ccodec|dvhe|c2decoder" || REGEX="mediacodec|omx|amlogic|dolby|ccodec|dvhe|c2decoder"
    fi
    if [ "$LOGCAT" = "yes" ]; then
        [ -n "$REGEX" ] && REGEX="${REGEX}|tvstream|ExoPlayer|DirectStreamer|AndroidRuntime" || REGEX="tvstream|ExoPlayer|DirectStreamer|AndroidRuntime"
    fi
    echo "📝 Streaming filtered logs: $REGEX"
    exec adb -s "$TARGET" logcat | grep --line-buffered -iE "$REGEX"
else
    echo "✅ ADB tasks complete. Sleeping..."
    exec tail -f /dev/null
fi
