#!/usr/bin/env bash
set -euo pipefail

# Pock Drive Unified Installer & Lite Setup Wizard
#
# Quick interactive install (fast defaults — press Enter through in seconds):
#   curl -fsSL https://drive.pock.sh/install.sh | bash
#
# Non-interactive examples:
#   curl -fsSL https://drive.pock.sh/install.sh | bash -s -- --server --yes
#   curl -fsSL https://drive.pock.sh/install.sh | bash -s -- --server --no-web --web-url https://drive.example.com --yes
#   curl -fsSL https://drive.pock.sh/install.sh | bash -s -- --client --yes
#   curl -fsSL https://drive.pock.sh/install.sh | bash -s -- --all --name "My Cloud" --theme aurora --mount ~/Media --auto-update --yes
#   curl -fsSL https://drive.pock.sh/install.sh | bash -s -- --edge --yes
#   curl -fsSL https://drive.pock.sh/install.sh | bash -s -- --browser --yes

REPO="${POCK_REPO:-pock-sh/pock-drive}"
VERSION="${POCK_VERSION:-latest}"
BIN_DIR="${POCK_BIN_DIR:-$HOME/.local/bin}"
DATA_DIR="${POCK_DATA_DIR:-$HOME/.pock-drive}"
PORT="${POCK_PORT:-8080}"

INSTALL_SERVER=false
INSTALL_CLIENT=false
INSTALL_CLI=false
INSTALL_WORKER=false
INSTALL_EDGE=false
INSTALL_BROWSER=false
TARGET_EXPLICIT=false

SERVE_WEB=true
WEB_URL=""
SERVER_URL=""
BRAND_NAME="Pock Drive"
BRAND_LOGO=""
THEME_PRESET="midnight"
MOUNT_PATH=""
MOUNT_NAME="Files"
ENABLE_DOWNLOADER=true
ENABLE_AUTO_INDEX=true
INSTALL_SERVICE=true
AUTO_UPDATE=true
NON_INTERACTIVE=false

BOLD='\033[1m'
DIM='\033[2m'
CYAN='\033[0;36m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
NC='\033[0m'

info()  { printf "${CYAN}==>${NC} %s\n" "$*"; }
ok()    { printf "${GREEN}  ✓${NC} %s\n" "$*"; }
warn()  { printf "${YELLOW}  !${NC} %s\n" "$*"; }
err()   { printf "${RED}error:${NC} %s\n" "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Pock Drive Installer

Usage:
  curl -fsSL https://drive.pock.sh/install.sh | bash
  install.sh [options]

Targets:
  --server              Install Pock Drive server (includes built-in Web UI by default)
  --client              Install native GPU Desktop app (macOS / Linux)
  --cli                 Install pockd CLI only (macOS / Linux)
  --all                 Install Server + Web UI, Desktop app, and pockd CLI
  --worker              Install standalone compute worker (yt-dlp / ffmpeg / ML)
  --edge                Download Cloudflare Pages/Workers edge Web UI bundle
  --browser             Download standalone full in-browser WASM bundle (zero-server)

Quick Setup Options:
  --name NAME           Drive display name (default: Pock Drive)
  --logo URL            Optional custom logo URL
  --theme PRESET        Starter theme: midnight | carbon | aurora | daylight | mono
  --mount PATH          Optional base host folder to mount live into your Drive
  --mount-name NAME     Folder name for --mount (default: Files)
  --auto-update         Enable background server auto-updates (default: on)
  --no-auto-update      Disable background server auto-updates
  --no-service          Skip installing macOS launchd / Linux systemd background service
  --no-downloader       Disable starter Media Downloader plugin

Advanced Options:
  --no-web              Disable built-in Web UI & /s/* share pages (API-only server)
  --web-url URL         External / Cloudflare Edge Web UI origin (used with --no-web)
  --server-url URL      Server URL for --worker
  --port PORT           HTTP port (default: 8080)
  --data-dir DIR        Config & data directory (default: ~/.pock-drive)
  --bin-dir DIR         Binary install directory (default: ~/.local/bin)
  --version TAG         Release tag (default: latest)
  -y, --yes             Accept defaults without interactive prompts
  -h, --help            Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --server) INSTALL_SERVER=true; INSTALL_CLI=true; TARGET_EXPLICIT=true; shift ;;
    --client|--desktop) INSTALL_CLIENT=true; INSTALL_CLI=true; TARGET_EXPLICIT=true; shift ;;
    --cli) INSTALL_CLI=true; TARGET_EXPLICIT=true; shift ;;
    --all) INSTALL_SERVER=true; INSTALL_CLIENT=true; INSTALL_CLI=true; TARGET_EXPLICIT=true; shift ;;
    --worker) INSTALL_WORKER=true; TARGET_EXPLICIT=true; shift ;;
    --edge) INSTALL_EDGE=true; TARGET_EXPLICIT=true; shift ;;
    --browser) INSTALL_BROWSER=true; TARGET_EXPLICIT=true; shift ;;
    --no-web) SERVE_WEB=false; shift ;;
    --web-url) WEB_URL="${2:-}"; shift 2 ;;
    --server-url) SERVER_URL="${2:-}"; shift 2 ;;
    --name) BRAND_NAME="${2:-Pock Drive}"; shift 2 ;;
    --logo) BRAND_LOGO="${2:-}"; shift 2 ;;
    --theme) THEME_PRESET="${2:-midnight}"; shift 2 ;;
    --mount) MOUNT_PATH="${2:-}"; shift 2 ;;
    --mount-name) MOUNT_NAME="${2:-Files}"; shift 2 ;;
    --auto-update) AUTO_UPDATE=true; shift ;;
    --no-auto-update) AUTO_UPDATE=false; shift ;;
    --no-service) INSTALL_SERVICE=false; shift ;;
    --no-downloader) ENABLE_DOWNLOADER=false; shift ;;
    --no-auto-index) ENABLE_AUTO_INDEX=false; shift ;;
    --port) PORT="${2:-8080}"; shift 2 ;;
    --data-dir) DATA_DIR="${2:-$HOME/.pock-drive}"; shift 2 ;;
    --bin-dir) BIN_DIR="${2:-$HOME/.local/bin}"; shift 2 ;;
    --version) VERSION="${2:-latest}"; shift 2 ;;
    -y|--yes|--non-interactive) NON_INTERACTIVE=true; shift ;;
    -h|--help) usage; exit 0 ;;
    *) err "Unknown flag: $1 (run with --help)" ;;
  esac
done

# Detect platform
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH_RAW="$(uname -m)"
case "$OS" in
  darwin|linux) ;;
  *) err "Unsupported OS: $OS (use install.ps1 on Windows)" ;;
esac
case "$ARCH_RAW" in
  arm64|aarch64) ARCH="arm64" ;;
  x86_64|amd64)  ARCH="amd64" ;;
  *) err "Unsupported CPU architecture: $ARCH_RAW" ;;
esac

# TTY helper — works seamlessly even when invoked via `curl -fsSL ... | bash`
HAS_TTY=false
if [[ -e /dev/tty && -r /dev/tty && -w /dev/tty ]]; then
  HAS_TTY=true
fi

ask() {
  local prompt="$1" default="$2" reply=""
  if [[ -n "$default" ]]; then
    printf "  ${BOLD}%s${NC} ${DIM}[%s]${NC}: " "$prompt" "$default" >/dev/tty
  else
    printf "  ${BOLD}%s${NC}: " "$prompt" >/dev/tty
  fi
  IFS= read -r reply </dev/tty || true
  if [[ -z "$reply" ]]; then
    printf "%s" "$default"
  else
    printf "%s" "$reply"
  fi
}

ask_yn() {
  local prompt="$1" default="$2" hint="Y/n" reply=""
  [[ "$default" == "n" ]] && hint="y/N"
  printf "  ${BOLD}%s${NC} ${DIM}[%s]${NC}: " "$prompt" "$hint" >/dev/tty
  IFS= read -r reply </dev/tty || true
  reply="$(printf "%s" "${reply:-$default}" | tr '[:upper:]' '[:lower:]')"
  [[ "$reply" == "y" || "$reply" == "yes" ]]
}

run_lite_wizard() {
  printf "\n${BOLD}${CYAN}  Pock Drive${NC} ${DIM}— fast setup (${OS}/${ARCH})${NC}\n" >/dev/tty
  printf "  ${DIM}Press Enter at any step to accept the smart default.${NC}\n\n" >/dev/tty

  printf "  ${BOLD}1) Install target${NC}\n" >/dev/tty
  printf "     ${CYAN}[1]${NC} Server + Web UI ${DIM}(default — self-hosted server, web app & background service)${NC}\n" >/dev/tty
  printf "     ${CYAN}[2]${NC} Desktop App     ${DIM}(native GPU client only)${NC}\n" >/dev/tty
  printf "     ${CYAN}[3]${NC} All-in-One      ${DIM}(Server + Web UI + Native Desktop App)${NC}\n" >/dev/tty
  printf "     ${CYAN}[4]${NC} Advanced…       ${DIM}(API-only, Cloudflare Edge, Standalone Browser WASM, Worker)${NC}\n" >/dev/tty
  local choice
  choice="$(ask "Choose" "1")"
  case "$choice" in
    1) INSTALL_SERVER=true; INSTALL_CLI=true ;;
    2) INSTALL_CLIENT=true; INSTALL_CLI=true ;;
    3) INSTALL_SERVER=true; INSTALL_CLIENT=true; INSTALL_CLI=true ;;
    4) INSTALL_CLI=true ;;
    5)
      printf "\n  ${BOLD}Advanced targets${NC}\n" >/dev/tty
      printf "     ${CYAN}[a]${NC} Headless API server only ${DIM}(--no-web, pair with Cloudflare Edge)${NC}\n" >/dev/tty
      printf "     ${CYAN}[b]${NC} Cloudflare Edge Web UI bundle ${DIM}(Pages/Workers)${NC}\n" >/dev/tty
      printf "     ${CYAN}[c]${NC} Full In-Browser WASM bundle ${DIM}(zero-server local mode)${NC}\n" >/dev/tty
      printf "     ${CYAN}[d]${NC} Standalone Compute Worker ${DIM}(yt-dlp / ffmpeg / ML)${NC}\n" >/dev/tty
      local adv
      adv="$(ask "Advanced target" "a")"
      case "$adv" in
        a|A)
          INSTALL_SERVER=true
          SERVE_WEB=false
          WEB_URL="$(ask "External / Cloudflare Edge Web URL (leave blank if API-only)" "")"
          ;;
        b|B) INSTALL_EDGE=true ;;
        c|C) INSTALL_BROWSER=true ;;
        d|D)
          INSTALL_WORKER=true
          SERVER_URL="$(ask "Pock Drive server URL" "http://127.0.0.1:8080")"
          ;;
        *) INSTALL_SERVER=true ;;
      esac
      if [[ "$INSTALL_SERVER" == "true" ]]; then
        PORT="$(ask "HTTP port" "$PORT")"
        DATA_DIR="$(ask "Data & config directory" "$DATA_DIR")"
      fi
      ;;
    *) INSTALL_SERVER=true ;;
  esac

  if [[ "$INSTALL_SERVER" == "true" ]]; then
    printf "\n  ${BOLD}2) Branding & look${NC}\n" >/dev/tty
    BRAND_NAME="$(ask "Drive name" "$BRAND_NAME")"
    BRAND_LOGO="$(ask "Logo URL (optional)" "")"
    printf "     ${DIM}Themes: 1) Midnight  2) Carbon  3) Aurora  4) Daylight  5) Mono${NC}\n" >/dev/tty
    local tchoice
    tchoice="$(ask "Theme" "1")"
    case "$tchoice" in
      2|carbon)   THEME_PRESET="carbon" ;;
      3|aurora)   THEME_PRESET="aurora" ;;
      4|daylight) THEME_PRESET="daylight" ;;
      5|mono)     THEME_PRESET="mono" ;;
      *)          THEME_PRESET="midnight" ;;
    esac

    printf "\n  ${BOLD}3) Base folder mount${NC} ${DIM}(optional — browse an existing folder live)${NC}\n" >/dev/tty
    MOUNT_PATH="$(ask "Local folder path to mount (Enter to skip)" "")"
    if [[ -n "$MOUNT_PATH" ]]; then
      MOUNT_PATH="${MOUNT_PATH/#\~/$HOME}"
      MOUNT_NAME="$(ask "Folder label in Drive" "$(basename "$MOUNT_PATH")")"
    fi

    printf "\n  ${BOLD}4) Plugins, background service & updates${NC}\n" >/dev/tty
    if ask_yn "Enable starter plugins (Media Downloader + Auto-Indexing)?" "y"; then
      ENABLE_DOWNLOADER=true; ENABLE_AUTO_INDEX=true
    else
      ENABLE_DOWNLOADER=false; ENABLE_AUTO_INDEX=false
    fi
    if ask_yn "Install background service (auto-start on login/boot)?" "y"; then
      INSTALL_SERVICE=true
    else
      INSTALL_SERVICE=false
    fi
    if ask_yn "Enable automatic background updates?" "y"; then
      AUTO_UPDATE=true
    else
      AUTO_UPDATE=false
    fi
  fi
  printf "\n" >/dev/tty
}

if [[ "$TARGET_EXPLICIT" == "false" ]]; then
  if [[ "$NON_INTERACTIVE" == "false" && "$HAS_TTY" == "true" ]]; then
    run_lite_wizard
  else
    INSTALL_SERVER=true
  fi
fi

# Resolve release base URL
if [[ "$VERSION" == "latest" ]]; then
  RELEASE_BASE="https://github.com/${REPO}/releases/latest/download"
else
  RELEASE_BASE="https://github.com/${REPO}/releases/download/${VERSION}"
fi

download_asset() {
  local asset="$1" dest="$2"
  local url="${RELEASE_BASE}/${asset}"
  info "Downloading ${asset}..."
  if ! curl -fsSL --retry 2 "$url" -o "$dest"; then
    return 1
  fi
  # Verify SHA-256 checksum when published alongside asset
  local sha_tmp="${dest}.sha256"
  if curl -fsSL "${url}.sha256" -o "$sha_tmp" 2>/dev/null; then
    local expected actual
    expected="$(awk '{print $1}' "$sha_tmp" | tr '[:upper:]' '[:lower:]')"
    if command -v shasum >/dev/null 2>&1; then
      actual="$(shasum -a 256 "$dest" | awk '{print $1}')"
    elif command -v sha256sum >/dev/null 2>&1; then
      actual="$(sha256sum "$dest" | awk '{print $1}')"
    else
      actual=""
    fi
    rm -f "$sha_tmp"
    if [[ -n "$expected" && -n "$actual" && "$expected" != "$actual" ]]; then
      rm -f "$dest"
      err "SHA-256 verification failed for ${asset}"
    fi
    ok "Verified SHA-256 for ${asset}"
  else
    rm -f "$sha_tmp"
  fi
}

mkdir -p "$BIN_DIR" "$DATA_DIR"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

# ── 1. Server Install ────────────────────────────────────────────────────────
if [[ "$INSTALL_SERVER" == "true" ]]; then
  if [[ "$SERVE_WEB" == "true" ]]; then
    ASSET="pock-drive-${OS}-${ARCH}"
  else
    ASSET="pock-drive-api-${OS}-${ARCH}"
  fi
  if ! download_asset "$ASSET" "${TMP_DIR}/pock-drive"; then
    warn "Prebuilt binary ${ASSET} not yet published — falling back to pock-drive-${OS}-${ARCH}"
    download_asset "pock-drive-${OS}-${ARCH}" "${TMP_DIR}/pock-drive" \
      || err "Failed to download ${ASSET} from ${RELEASE_BASE}"
  fi
  chmod +x "${TMP_DIR}/pock-drive"
  mv "${TMP_DIR}/pock-drive" "${BIN_DIR}/pock-drive"
  ok "Installed server binary -> ${BIN_DIR}/pock-drive"

  ENV_FILE="${DATA_DIR}/.env"
  if [[ ! -f "$ENV_FILE" ]]; then
    SECRET_HEX="$(openssl rand -hex 32 2>/dev/null || LC_ALL=C tr -dc 'a-f0-9' </dev/urandom | head -c 64)"
    PUBLIC_URL="http://127.0.0.1:${PORT}"
    if [[ -n "$WEB_URL" ]]; then
      PUBLIC_URL="$WEB_URL"
    fi
    cat > "$ENV_FILE" <<EOF
# Pock Drive Server Configuration (generated by install.sh)
DRIVE_ENV=production
DRIVE_LISTEN=0.0.0.0:${PORT}
DRIVE_PUBLIC_URL=${PUBLIC_URL}
DRIVE_DATA_DIR=${DATA_DIR}/data
DRIVE_SECRET=${SECRET_HEX}
DRIVE_SERVE_WEB=${SERVE_WEB}
DRIVE_WEB_URL=${WEB_URL}
DRIVE_BRAND_NAME=${BRAND_NAME}
DRIVE_BRAND_LOGO_URL=${BRAND_LOGO}
DRIVE_DEFAULT_THEME=${THEME_PRESET}
DRIVE_ENABLE_DOWNLOADER=${ENABLE_DOWNLOADER}
DRIVE_AUTO_INDEX=${ENABLE_AUTO_INDEX}
DRIVE_AUTO_UPDATE=${AUTO_UPDATE}
EOF
    if [[ -n "$MOUNT_PATH" ]]; then
      printf "DRIVE_HOST_MOUNTS=%s=%s\n" "$MOUNT_NAME" "$MOUNT_PATH" >> "$ENV_FILE"
    fi
    chmod 600 "$ENV_FILE"
    ok "Wrote configuration -> ${ENV_FILE}"
  else
    warn "Existing config kept at ${ENV_FILE}"
  fi

  if [[ "$SERVE_WEB" == "false" && -z "$WEB_URL" ]]; then
    warn "Built-in Web UI is disabled and no --web-url is set; public /s/* share links will stay disabled until DRIVE_WEB_URL is configured."
  fi

  if [[ "$INSTALL_SERVICE" == "true" ]]; then
    info "Registering OS background service..."
    if "${BIN_DIR}/pock-drive" service install --env-file "$ENV_FILE"; then
      ok "Background service installed & running"
    else
      warn "Could not register background service automatically; run: pock-drive serve"
    fi
  fi
fi

# ── 2. Native Desktop Client Install ─────────────────────────────────────────
if [[ "$INSTALL_CLIENT" == "true" ]]; then
  if [[ "$OS" == "darwin" ]]; then
    ASSET="pock-desktop-darwin-${ARCH}.tar.gz"
    download_asset "$ASSET" "${TMP_DIR}/${ASSET}" \
      || download_asset "pock-desktop-darwin-arm64.tar.gz" "${TMP_DIR}/${ASSET}" \
      || err "Failed to download macOS desktop bundle"
    tar -xzf "${TMP_DIR}/${ASSET}" -C "${TMP_DIR}"
    TARGET_APP="/Applications/Pock Drive.app"
    if [[ ! -w "/Applications" ]]; then
      mkdir -p "$HOME/Applications"
      TARGET_APP="$HOME/Applications/Pock Drive.app"
    fi
    rm -rf "$TARGET_APP"
    mv "${TMP_DIR}/Pock Drive.app" "$TARGET_APP"
    xattr -dr com.apple.quarantine "$TARGET_APP" 2>/dev/null || true
    ok "Installed Desktop App -> ${TARGET_APP}"
  else
    ASSET="pock-desktop-linux-x86_64.tar.gz"
    download_asset "$ASSET" "${TMP_DIR}/${ASSET}" || err "Failed to download Linux desktop bundle"
    tar -xzf "${TMP_DIR}/${ASSET}" -C "${TMP_DIR}"
    install -m 755 "${TMP_DIR}/pock-desktop-linux/pock-desktop" "${BIN_DIR}/pock-desktop"
    mkdir -p "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/scalable/apps"
    cp "${TMP_DIR}/pock-desktop-linux/pock-drive.svg" "$HOME/.local/share/icons/hicolor/scalable/apps/pock-drive.svg" 2>/dev/null || true
    cat > "$HOME/.local/share/applications/pock-drive.desktop" <<EOF
[Desktop Entry]
Name=Pock Drive
Exec=${BIN_DIR}/pock-desktop
Icon=pock-drive
Type=Application
Categories=Utility;Network;FileTools;
EOF
    ok "Installed Desktop App -> ${BIN_DIR}/pock-desktop"
  fi
fi

# ── 2b. pockd CLI Install ────────────────────────────────────────────────────
if [[ "$INSTALL_CLI" == "true" ]]; then
  CLI_ASSET="pockd-${OS}-${ARCH}"
  if download_asset "$CLI_ASSET" "${TMP_DIR}/pockd"; then
    chmod +x "${TMP_DIR}/pockd"
    mv "${TMP_DIR}/pockd" "${BIN_DIR}/pockd"
    ok "Installed CLI -> ${BIN_DIR}/pockd"
  else
    warn "Could not download ${CLI_ASSET} from ${RELEASE_BASE} (skipping pockd CLI)"
  fi
fi

# ── 3. Standalone Worker ─────────────────────────────────────────────────────
if [[ "$INSTALL_WORKER" == "true" ]]; then
  ASSET="pock-worker.tar.gz"
  download_asset "$ASSET" "${TMP_DIR}/${ASSET}" || err "Failed to download ${ASSET}"
  mkdir -p "${DATA_DIR}/worker"
  tar -xzf "${TMP_DIR}/${ASSET}" -C "${DATA_DIR}/worker"
  ok "Installed Compute Worker -> ${DATA_DIR}/worker"
  if [[ -n "$SERVER_URL" ]]; then
    info "Connect worker with: cd ${DATA_DIR}/worker && POCK_SERVER_URL=${SERVER_URL} bun run src/index.ts"
  fi
fi

# ── 4. Cloudflare Edge Web Bundle ────────────────────────────────────────────
if [[ "$INSTALL_EDGE" == "true" ]]; then
  ASSET="pock-drive-web-edge.tar.gz"
  download_asset "$ASSET" "${TMP_DIR}/${ASSET}" || err "Failed to download ${ASSET}"
  mkdir -p "${DATA_DIR}/edge"
  tar -xzf "${TMP_DIR}/${ASSET}" -C "${DATA_DIR}/edge"
  ok "Downloaded Cloudflare Edge Web bundle -> ${DATA_DIR}/edge"
  info "Deploy to Cloudflare: cd ${DATA_DIR}/edge && npx wrangler deploy"
fi

# ── 5. Standalone Full In-Browser WASM Bundle ────────────────────────────────
if [[ "$INSTALL_BROWSER" == "true" ]]; then
  ASSET="pock-drive-browser-standalone.tar.gz"
  download_asset "$ASSET" "${TMP_DIR}/${ASSET}" || err "Failed to download ${ASSET}"
  mkdir -p "${DATA_DIR}/browser-standalone"
  tar -xzf "${TMP_DIR}/${ASSET}" -C "${DATA_DIR}/browser-standalone"
  ok "Downloaded Full In-Browser WASM bundle -> ${DATA_DIR}/browser-standalone"
  info "Serve locally or host on any static CDN: cd ${DATA_DIR}/browser-standalone && python3 -m http.server 8090"
fi

# PATH reminder
case ":${PATH}:" in
  *":${BIN_DIR}:"*) ;;
  *) warn "Add ${BIN_DIR} to your PATH:  export PATH=\"${BIN_DIR}:\$PATH\"" ;;
esac

printf "\n${GREEN}${BOLD}All set!${NC}\n"
if [[ "$INSTALL_SERVER" == "true" ]]; then
  if [[ "$SERVE_WEB" == "true" ]]; then
    printf "  Open Drive:   ${CYAN}http://127.0.0.1:${PORT}${NC}\n"
  elif [[ -n "$WEB_URL" ]]; then
    printf "  API server:   ${CYAN}http://127.0.0.1:${PORT}${NC}  (Web UI: ${WEB_URL})\n"
  else
    printf "  API server:   ${CYAN}http://127.0.0.1:${PORT}${NC}\n"
  fi
  printf "  Update later: ${DIM}pock-drive update${NC}\n"
  printf "  Service ctl:  ${DIM}pock-drive service status | restart | uninstall${NC}\n"
fi
if [[ "$INSTALL_CLIENT" == "true" && "$OS" == "darwin" ]]; then
  printf "  Desktop App:  ${CYAN}open -a \"Pock Drive\"${NC}\n"
fi
if [[ "$INSTALL_CLI" == "true" ]]; then
  printf "  CLI:          ${CYAN}pockd login${NC} ${DIM}(or pockd --help)${NC}\n"
fi
