#!/bin/sh
set -eu

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
KEYSTORE_DIR="${SCRIPT_DIR}/ds-store"
KEYSTORE_FILE="${KEYSTORE_DIR}/signing.keystore"

# Load optional overrides from .env if not already set in the environment
if [ -f "${SCRIPT_DIR}/.env" ]; then
    while IFS='=' read -r k v; do
        case "$k" in
            KEYSTORE_PASSWORD|KEY_ALIAS|KEY_PASSWORD)
                v=$(printf '%s' "$v" | tr -d '\r')
                eval ": \"\${$k:=\$v}\""
                ;;
        esac
    done < "${SCRIPT_DIR}/.env"
fi

STORE_PASS="${KEYSTORE_PASSWORD:-directstreamer}"
ALIAS="${KEY_ALIAS:-directstreamer}"
KEY_PASS="${KEY_PASSWORD:-$STORE_PASS}"

if [ -f "$KEYSTORE_FILE" ]; then
    echo "✅ Keystore already exists at ${KEYSTORE_FILE}"
    echo "   Refusing to overwrite so existing installs keep matching signatures."
    exit 0
fi

mkdir -p "$KEYSTORE_DIR"

if command -v keytool >/dev/null 2>&1; then
    echo "🔐 Generating private signing keystore using local keytool..."
    keytool -genkeypair -v \
        -storetype PKCS12 \
        -keystore "$KEYSTORE_FILE" \
        -storepass "$STORE_PASS" \
        -alias "$ALIAS" \
        -keypass "$KEY_PASS" \
        -keyalg RSA \
        -keysize 2048 \
        -validity 10000 \
        -dname "CN=DirectStreamer, O=DirectStreamer, C=NO"
elif command -v docker >/dev/null 2>&1; then
    echo "🔐 Local keytool not found; generating keystore via Docker..."
    docker run --rm \
        -u "$(id -u):$(id -g)" \
        -v "${KEYSTORE_DIR}:/ds-store" \
        ghcr.io/cirruslabs/android-sdk:36 \
        keytool -genkeypair -v \
        -storetype PKCS12 \
        -keystore /ds-store/signing.keystore \
        -storepass "$STORE_PASS" \
        -alias "$ALIAS" \
        -keypass "$KEY_PASS" \
        -keyalg RSA \
        -keysize 2048 \
        -validity 10000 \
        -dname "CN=DirectStreamer, O=DirectStreamer, C=NO"
else
    echo "❌ Neither keytool nor docker is available. Install openjdk or docker and retry." >&2
    exit 1
fi

chmod 600 "$KEYSTORE_FILE"
echo "✅ Private keystore created at ${KEYSTORE_FILE}"
echo "👉 Rebuild with: docker compose up -d --build"
echo "   (Uninstall any previously installed APK signed with a different key once; future Update APK installs will upgrade in-place.)"
