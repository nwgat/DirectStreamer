#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="$SCRIPT_DIR/.env"

RECONFIGURE=false
NON_INTERACTIVE=false
NO_START=false

usage() {
    cat <<EOF
Usage: $(basename "$0") [OPTIONS]

First-time setup and launcher for DirectStreamer.
Reads an existing .env file or interactively creates one when missing,
then starts the stack with 'docker compose up -d'.

Options:
  -r, --reconfigure   Prompt to edit .env even if it already exists
  -y, --yes           Non-interactive mode (use existing .env or auto-detected defaults)
      --no-start      Create/check .env without running 'docker compose up -d'
  -h, --help          Show this help message
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        -r|--reconfigure)
            RECONFIGURE=true
            ;;
        -y|--yes)
            NON_INTERACTIVE=true
            ;;
        --no-start)
            NO_START=true
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Unknown option: $1" >&2
            usage >&2
            exit 1
            ;;
    esac
    shift
done

if [ ! -t 0 ]; then
    NON_INTERACTIVE=true
fi

detect_ip() {
    local ip=""
    if command -v ip >/dev/null 2>&1; then
        ip="$(ip route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") {print $(i+1); exit}}')"
    fi
    if [ -z "$ip" ] && command -v hostname >/dev/null 2>&1; then
        ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
    fi
    echo "${ip:-192.168.1.2}"
}

detect_tz() {
    local tz=""
    if [ -f /etc/timezone ]; then
        tz="$(tr -d ' \t\r\n' < /etc/timezone)"
    fi
    if [ -z "$tz" ] && [ -L /etc/localtime ]; then
        local target
        target="$(readlink -f /etc/localtime 2>/dev/null || true)"
        case "$target" in
            */zoneinfo/*)
                tz="${target#*/zoneinfo/}"
                ;;
        esac
    fi
    if [ -z "$tz" ] && command -v timedatectl >/dev/null 2>&1; then
        tz="$(timedatectl show -p Timezone --value 2>/dev/null || true)"
    fi
    echo "${tz:-Europe/Oslo}"
}

BACKEND_IP=""
BACKEND_PORT=""
HOST_PORT=""
RELEASE=""
MEDIA_VOLUME=""
TZ=""
KEYSTORE_PASSWORD=""
KEY_ALIAS=""
KEY_PASSWORD=""

load_env() {
    local file="$1"
    local line key val
    while IFS= read -r line || [ -n "$line" ]; do
        # Strip CR and leading/trailing whitespace
        line="${line%$'\r'}"
        case "$line" in
            ""|\#*) continue ;;
        esac
        if [[ "$line" != *=* ]]; then
            continue
        fi
        key="${line%%=*}"
        val="${line#*=}"
        # Trim whitespace around key
        key="$(printf '%s' "$key" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
        # Strip optional matching single or double quotes around value
        if [[ "$val" =~ ^\"(.*)\"$ ]]; then
            val="${BASH_REMATCH[1]}"
        elif [[ "$val" =~ ^\'(.*)\'$ ]]; then
            val="${BASH_REMATCH[1]}"
        fi
        case "$key" in
            BACKEND_IP)        BACKEND_IP="$val" ;;
            BACKEND_PORT)      BACKEND_PORT="$val" ;;
            HOST_PORT)         HOST_PORT="$val" ;;
            RELEASE)           RELEASE="$val" ;;
            MEDIA_VOLUME)      MEDIA_VOLUME="$val" ;;
            TZ)                TZ="$val" ;;
            KEYSTORE_PASSWORD) KEYSTORE_PASSWORD="$val" ;;
            KEY_ALIAS)         KEY_ALIAS="$val" ;;
            KEY_PASSWORD)      KEY_PASSWORD="$val" ;;
        esac
    done < "$file"
}

write_env() {
    local file="$1"
    cat > "$file" <<EOF
BACKEND_IP=${BACKEND_IP}
BACKEND_PORT=${BACKEND_PORT}
HOST_PORT=${HOST_PORT}
RELEASE=${RELEASE}
MEDIA_VOLUME=${MEDIA_VOLUME}
TZ=${TZ}
EOF
    [ -n "$KEYSTORE_PASSWORD" ] && echo "KEYSTORE_PASSWORD=${KEYSTORE_PASSWORD}" >> "$file"
    [ -n "$KEY_ALIAS" ] && echo "KEY_ALIAS=${KEY_ALIAS}" >> "$file"
    [ -n "$KEY_PASSWORD" ] && echo "KEY_PASSWORD=${KEY_PASSWORD}" >> "$file"
    echo "✅ Saved configuration to $file"
}

print_env() {
    echo "Current configuration:"
    echo "  BACKEND_IP   = ${BACKEND_IP}"
    echo "  BACKEND_PORT = ${BACKEND_PORT}"
    echo "  HOST_PORT    = ${HOST_PORT}"
    echo "  RELEASE      = ${RELEASE}"
    echo "  MEDIA_VOLUME = ${MEDIA_VOLUME}"
    echo "  TZ           = ${TZ}"
}

prompt_value() {
    local label="$1"
    local default_val="$2"
    local input=""
    if [ "$NON_INTERACTIVE" = true ]; then
        printf '%s' "$default_val"
        return
    fi
    read -r -p "${label} [${default_val}]: " input
    if [ -z "$input" ]; then
        printf '%s' "$default_val"
    else
        printf '%s' "$input"
    fi
}

prompt_port() {
    local label="$1"
    local default_val="$2"
    local val=""
    while true; do
        val="$(prompt_value "$label" "$default_val")"
        if [[ "$val" =~ ^[0-9]+$ ]] && [ "$val" -ge 1 ] && [ "$val" -le 65535 ]; then
            printf '%s' "$val"
            return
        fi
        echo "  Please enter a valid port number (1-65535)." >&2
        if [ "$NON_INTERACTIVE" = true ]; then
            printf '%s' "$default_val"
            return
        fi
    done
}

prompt_yes_no_value() {
    local label="$1"
    local default_val="$2"
    local val=""
    while true; do
        val="$(prompt_value "$label (yes/no)" "$default_val")"
        val="$(printf '%s' "$val" | tr '[:upper:]' '[:lower:]')"
        if [ "$val" = "yes" ] || [ "$val" = "no" ]; then
            printf '%s' "$val"
            return
        fi
        echo "  Please enter 'yes' or 'no'." >&2
        if [ "$NON_INTERACTIVE" = true ]; then
            printf '%s' "$default_val"
            return
        fi
    done
}

prompt_all_settings() {
    local default_ip default_port default_host_port default_release default_media default_tz

    default_ip="${BACKEND_IP:-$(detect_ip)}"
    default_port="${BACKEND_PORT:-8282}"
    default_release="${RELEASE:-yes}"
    default_media="${MEDIA_VOLUME:-/media}"
    default_tz="${TZ:-$(detect_tz)}"

    BACKEND_IP="$(prompt_value "Server LAN IP (BACKEND_IP)" "$default_ip")"
    BACKEND_PORT="$(prompt_port "Container backend port (BACKEND_PORT)" "$default_port")"
    default_host_port="${HOST_PORT:-$BACKEND_PORT}"
    HOST_PORT="$(prompt_port "Host port to expose (HOST_PORT)" "$default_host_port")"
    RELEASE="$(prompt_yes_no_value "Build release APK (RELEASE)" "$default_release")"

    while true; do
        MEDIA_VOLUME="$(prompt_value "Host media directory (MEDIA_VOLUME)" "$default_media")"
        if [ -d "$MEDIA_VOLUME" ] || [ "$NON_INTERACTIVE" = true ]; then
            if [ ! -d "$MEDIA_VOLUME" ]; then
                echo "⚠️  Warning: '$MEDIA_VOLUME' does not exist yet on this host." >&2
            fi
            break
        fi
        local confirm=""
        read -r -p "⚠️  Directory '$MEDIA_VOLUME' does not exist. Use it anyway? [y/N]: " confirm
        case "$confirm" in
            [yY]|[yY][eE][sS]) break ;;
            *) default_media="$MEDIA_VOLUME" ;;
        esac
    done

    TZ="$(prompt_value "Timezone (TZ)" "$default_tz")"
}

echo "=========================================="
echo " DirectStreamer Setup"
echo "=========================================="

ENV_UPDATED=false

if [ -f "$ENV_FILE" ]; then
    echo "📄 Found existing .env at $ENV_FILE"
    load_env "$ENV_FILE"

    MISSING=false
    for var_name in BACKEND_IP BACKEND_PORT HOST_PORT RELEASE MEDIA_VOLUME TZ; do
        if [ -z "${!var_name}" ]; then
            MISSING=true
            break
        fi
    done

    if [ "$MISSING" = true ]; then
        echo "⚠️  Some required settings are missing in .env. Completing setup..."
        prompt_all_settings
        write_env "$ENV_FILE"
        ENV_UPDATED=true
    elif [ "$RECONFIGURE" = true ]; then
        echo "🔧 Reconfiguring .env..."
        prompt_all_settings
        write_env "$ENV_FILE"
        ENV_UPDATED=true
    else
        print_env
        if [ "$NON_INTERACTIVE" = false ]; then
            echo ""
            read -r -p "Edit existing .env before starting? [y/N]: " edit_choice
            case "$edit_choice" in
                [yY]|[yY][eE][sS])
                    prompt_all_settings
                    write_env "$ENV_FILE"
                    ENV_UPDATED=true
                    ;;
                *)
                    echo "Using existing .env."
                    ;;
            esac
        fi
    fi
else
    echo "🆕 No .env file found. Starting first-time setup..."
    echo ""
    prompt_all_settings
    echo ""
    write_env "$ENV_FILE"
    ENV_UPDATED=true
fi

if [ "$ENV_UPDATED" = true ]; then
    echo ""
    print_env
fi
echo ""

if [ "$NO_START" = true ]; then
    echo "Skipping 'docker compose up -d' (--no-start)."
    exit 0
fi

if ! command -v docker >/dev/null 2>&1; then
    echo "❌ Error: 'docker' is not installed. Install it first (e.g. sudo apt-get install docker.io docker-compose-v2)." >&2
    exit 1
fi

COMPOSE_CMD=()
if docker compose version >/dev/null 2>&1; then
    COMPOSE_CMD=(docker compose)
elif command -v docker-compose >/dev/null 2>&1; then
    COMPOSE_CMD=(docker-compose)
else
    echo "❌ Error: Docker Compose is not installed. Install docker-compose-v2 (e.g. sudo apt-get install docker-compose-v2)." >&2
    exit 1
fi

if [ ! -f "$SCRIPT_DIR/ds-store/signing.keystore" ] && [ -x "$SCRIPT_DIR/gen-keystore.sh" ]; then
    "$SCRIPT_DIR/gen-keystore.sh"
    echo ""
fi

echo "🚀 Starting DirectStreamer with: ${COMPOSE_CMD[*]} up -d"
cd "$SCRIPT_DIR"
if [ -z "${GIT_COMMIT:-}" ] && command -v git >/dev/null 2>&1; then
    GIT_COMMIT="$(git rev-parse HEAD 2>/dev/null || echo unknown)"
    export GIT_COMMIT
fi
"${COMPOSE_CMD[@]}" up -d

echo ""
echo "✅ DirectStreamer is starting!"
echo "🌐 WebUI: http://${BACKEND_IP}:${HOST_PORT}"
echo "💡 Tip: Configure your Android TV IP (tv_ip) in the WebUI settings or ds-store/config.json."
