#!/bin/sh
set -e
RELEASE=${RELEASE:-yes}

# Apply optimizations: Build cache, no configuration cache, and disable daemon (ideal for Docker)
GRADLE_ARGS="--build-cache --no-configuration-cache --no-daemon --parallel"

KS_PATH="${KEYSTORE_FILE:-../ds-store/signing.keystore}"
if [ -f "$KS_PATH" ]; then
    echo "🔐 Signing APK with persistent keystore: $KS_PATH"
else
    echo "⚠️  No persistent keystore found ($KS_PATH) — using ephemeral debug key."
    echo "    Run ./gen-keystore.sh once so in-app 'Update APK' works across rebuilds."
fi

echo "Running Gradle Build..."
if [ "$RELEASE" = "yes" ]; then
    echo "⚙️ Optimizing for Release Build..."
    gradle assembleRelease -x lintVitalRelease $GRADLE_ARGS

    # Standardize output for the final Docker copy command
    if [ -f app/build/outputs/apk/release/app-release.apk ]; then
        cp app/build/outputs/apk/release/app-release.apk app/build/outputs/apk/output.apk
    else
        cp app/build/outputs/apk/release/app-release-unsigned.apk app/build/outputs/apk/output.apk
    fi
else
    echo "🐛 Running Debug Build..."
    gradle assembleDebug $GRADLE_ARGS
    cp app/build/outputs/apk/debug/app-debug.apk app/build/outputs/apk/output.apk
fi
