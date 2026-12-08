#!/bin/bash
# rfmpd Installation Script
# Usage: curl -fsSL https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
#    or: wget -qO- https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
#
# Installs rfmpd binary. You must run a KISS TNC (Direwolf, modem73, soundmodem, kissattach, etc.)
# separately and configure rfmpd to connect to it via the kiss_host/kiss_port settings.
# No containers, no packages - just a single binary.

set -euo pipefail

# ---------- output ----------
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; BLUE='\033[0;34m'; NC='\033[0m'
log_info()    { echo -e "${BLUE}[INFO]${NC} $*"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $*"; }
log_warn()    { echo -e "${YELLOW}[WARN]${NC} $*"; }
log_error()   { echo -e "${RED}[ERROR]${NC} $*"; }

# Prompt that works when stdin is a pipe (curl|bash): read from /dev/tty if available, otherwise use default.
ask() {
  local prompt="$1" var="$2" default="${3:-}" reply=""
  if [[ -t 0 && -t 1 ]]; then
    read -rp "$prompt" reply
  elif { true < /dev/tty; } 2>/dev/null; then
    read -r -p "$prompt" reply </dev/tty
  else
    reply="$default"
  fi
  [[ -z "$reply" && -n "$default" ]] && reply="$default"
  eval "$var=\"\$reply\""
}

# ---------- detect OS ----------
detect_os() {
  if [[ -f /etc/os-release ]]; then
    . /etc/os-release
    OS_ID="${ID}"
    OS_VERSION="${VERSION_ID:-}"
    OS_NAME="${PRETTY_NAME:-$ID}"
  else
    OS_ID="unknown"
    OS_VERSION=""
    OS_NAME="Unknown"
  fi
  log_info "Detected OS: $OS_NAME ($OS_ID $OS_VERSION)"
}

# ---------- mode & paths ----------
IS_ROOT=false
[[ $EUID -eq 0 ]] && IS_ROOT=true

# Default paths for the invoking user (non-root).
BIN_DIR="$HOME/.local/bin"
CONFIG_DIR="$HOME/.config/rfmpd"
DATA_DIR="$HOME/.local/share/rfmpd"
LOG_DIR="$HOME/.local/share/rfmpd/logs"
SYSTEMD_USER_DIR="$HOME/.config/systemd/user"
RFMPD_USER="$USER"

# System paths when root.
if [[ "$IS_ROOT" == "true" ]]; then
  BIN_DIR="/usr/local/bin"
  CONFIG_DIR="/etc/rfmpd"
  DATA_DIR="/var/lib/rfmpd"
  LOG_DIR="/var/log/rfmpd"
  SYSTEMD_USER_DIR=""  # not used for system services
  RFMPD_USER="rfmpd"
fi

# ---------- download from GitHub Releases ----------
download_github_release() {
  local repo="dougsko/rfmpd"
  local latest_tag
  latest_tag=$(curl -fsSL "https://api.github.com/repos/${repo}/releases/latest" 2>/dev/null \
    | python3 -c "import sys,json; print(json.load(sys.stdin)['tag_name'])" 2>/dev/null || true)
  if [[ -z "$latest_tag" ]]; then
    log_error "Could not determine latest release tag from GitHub."
    return 1
  fi
  log_info "Latest release: $latest_tag"

  local arch platform
  arch="$(uname -m)"
  case "$arch" in
    x86_64|amd64)  platform="amd64" ;;
    aarch64|arm64) platform="arm64" ;;
    armv7l|armv6l) platform="armv7" ;;
    *) log_error "Unsupported architecture: $arch"; return 1 ;;
  esac

  local url="https://github.com/${repo}/releases/download/${latest_tag}/rfmpd-${latest_tag}-linux-${platform}.tar.gz"
  log_info "Downloading rfmpd from $url"
  local tmp; tmp="$(mktemp -d)"
  if ! curl -fsSL "$url" -o "$tmp/rfmpd.tar.gz"; then
    log_error "Failed to download $url"
    rm -rf "$tmp"; return 1
  fi
  tar -xzf "$tmp/rfmpd.tar.gz" -C "$tmp"
  local ok=1
  if [[ -f "$tmp/rfmpd" ]]; then
    install -m 0755 "$tmp/rfmpd" "$BIN_DIR/rfmpd"
    log_success "Installed rfmpd to $BIN_DIR/rfmpd"
  else
    log_error "rfmpd binary not found in release archive"
    ok=0
  fi
  if [[ -f "$tmp/rfmp-display" ]]; then
    install -m 0755 "$tmp/rfmp-display" "$BIN_DIR/rfmp-display"
    log_success "Installed rfmp-display to $BIN_DIR/rfmp-display"
  fi
  rm -rf "$tmp"
  [[ $ok -eq 1 ]]
}

# ---------- steps ----------
require_go() {
  if ! command -v go >/dev/null 2>&1; then
    log_warn "Go is not installed. Will download prebuilt binary instead."
    return 1
  fi
  log_success "Go found: $(go version 2>/dev/null | awk '{print $3}')"
  return 0
}

create_dirs() {
  mkdir -p "$BIN_DIR" "$CONFIG_DIR" "$DATA_DIR" "$LOG_DIR"
  if [[ "$IS_ROOT" != "true" ]]; then
    mkdir -p "$SYSTEMD_USER_DIR"
  fi
  log_info "Ensured directories: $BIN_DIR, $CONFIG_DIR, $DATA_DIR, $LOG_DIR"
}

install_rfmpd_binary() {
  local script_dir
  script_dir="$(cd "$(dirname "$0")" 2>/dev/null && pwd || echo ".")"

  if [[ -f "$script_dir/rfmpd" && -x "$script_dir/rfmpd" ]]; then
    log_info "Using local rfmpd binary from $script_dir/rfmpd"
    install -m 0755 "$script_dir/rfmpd" "$BIN_DIR/rfmpd"
    [[ -f "$script_dir/rfmp-display" ]] && install -m 0755 "$script_dir/rfmp-display" "$BIN_DIR/rfmp-display"
  elif [[ -f "go.mod" && -f "main.go" ]]; then
    log_info "Building rfmpd from source..."
    require_go || { log_error "Go required to build from source."; return 1; }
    go build -ldflags="-s -w" -o "$BIN_DIR/rfmpd" . || { log_error "Build failed."; return 1; }
    go build -ldflags="-s -w" -o "$BIN_DIR/rfmp-display" ./cmd/rfmp-display || { log_error "Display build failed."; return 1; }
  else
    log_info "No local binary or source found; downloading latest release..."
    download_github_release || { log_error "Could not install rfmpd."; return 1; }
  fi

  if [[ "$IS_ROOT" == "true" ]]; then
    chown "$RFMPD_USER:$RFMPD_USER" "$BIN_DIR/rfmpd" "$BIN_DIR/rfmp-display" 2>/dev/null || true
  fi
  log_success "Installed rfmpd to $BIN_DIR/rfmpd"
}

write_rfmpd_config() {
  local cfg="$CONFIG_DIR/config.yaml"
  if [[ -f "$cfg" ]]; then
    log_info "Config exists: $cfg"
    ask "Overwrite? (y/N): " ow "N"
    [[ "$ow" != "y" && "$ow" != "Y" ]] && return 0
  fi
  ask "Callsign (default N0CALL): " CALLSIGN "N0CALL"
  cat > "$cfg" <<EOF
# RFMP Daemon Configuration (generated by install.sh)

node:
  callsign: "${CALLSIGN:-N0CALL}"
  ssid: 0

network:
  kiss_host: "127.0.0.1"
  kiss_port: 8001
  reconnect_interval: 5
  offline_mode: false

protocol:
  fragment_threshold: 200
  payload_encoding: none

timing:
  base_delay: 0.2
  jitter: 0.4

sync:
  sync_interval: 60
  sync_interval_max: 120
  full_sync_interval: 60

storage:
  database_path: "$DATA_DIR/messages.db"

api:
  host: "0.0.0.0"
  port: 8080
  cors_origins:
    - "*"

logging:
  level: "INFO"
  file: "$LOG_DIR/rfmpd.log"
  max_size: 10485760
  backup_count: 5
EOF
  if [[ "$IS_ROOT" == "true" ]]; then
    chown "$RFMPD_USER:$RFMPD_USER" "$cfg" 2>/dev/null || true
  fi
  log_success "Wrote $cfg"
}

install_systemd_service() {
  ask "Install a systemd service to run rfmpd automatically? (y/N): " yn "N"
  [[ "$yn" != "y" && "$yn" != "Y" ]] && { log_info "Skipping systemd service."; return 0; }

  if [[ "$IS_ROOT" == "true" ]]; then
    # System service
    local svc="/etc/systemd/system/rfmpd.service"
    if [[ -f "$svc" ]]; then
      log_info "Service exists: $svc"
      ask "Overwrite? (y/N): " ow "N"
      [[ "$ow" != "y" && "$ow" != "Y" ]] && return 0
    fi
    cat > "$svc" <<EOF
[Unit]
Description=RFMP Daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$RFMPD_USER
Group=$RFMPD_USER
ExecStart=$BIN_DIR/rfmpd -c $CONFIG_DIR/config.yaml
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload
    systemctl enable rfmpd.service
    log_success "Installed system service: $svc"
  else
    # User service
    local svc="$SYSTEMD_USER_DIR/rfmpd.service"
    if [[ -f "$svc" ]]; then
      log_info "Service exists: $svc"
      ask "Overwrite? (y/N): " ow "N"
      [[ "$ow" != "y" && "$ow" != "Y" ]] && return 0
    fi
    cat > "$svc" <<EOF
[Unit]
Description=RFMP Daemon
After=network-online.target

[Service]
Type=simple
ExecStart=$BIN_DIR/rfmpd -c $CONFIG_DIR/config.yaml
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=default.target
EOF
    if systemctl --user daemon-reload 2>/dev/null && systemctl --user enable rfmpd.service 2>/dev/null; then
      log_success "Installed user service: $svc"
      log_info "For persistence across logout: loginctl enable-linger $USER"
    else
      log_warn "Could not enable systemd user service (no D-Bus session)."
      log_warn "You can still start rfmpd manually with: $BIN_DIR/rfmpd -c $CONFIG_DIR/config.yaml"
    fi
  fi
}

# ---------- main ----------
main() {
  echo
  echo "=============================================================="
  echo "           RFMP Daemon (rfmpd) Installation"
  echo "=============================================================="
  echo
  detect_os
  echo
  if [[ "$IS_ROOT" == "true" ]]; then
    log_info "Mode: system (root)."
  else
    log_info "Mode: user-local (as '$USER')."
  fi

  # 1. User & directories
  log_info "Step 1/3: Setting up user and directories..."
  create_dirs
  echo

  # 2. Install rfmpd binary
  log_info "Step 2/3: Installing rfmpd binary..."
  install_rfmpd_binary
  echo

  # 3. Write config
  log_info "Step 3/3: Writing configuration..."
  write_rfmpd_config
  echo

  # 4. Install systemd service (optional)
  log_info "Step 4/4: Systemd service (optional)..."
  install_systemd_service
  echo

  echo "============================================================"
  echo "                    Installation Complete"
  echo "============================================================"
  echo
  log_info "Next steps:"
  echo "  1. Edit config:   $CONFIG_DIR/config.yaml  (set node.callsign, network.kiss_host, network.kiss_port)"
  echo "  2. Start your KISS TNC (Direwolf, modem73, soundmodem, kissattach, etc.)"
  echo "     Configure it to listen on TCP port 8001 (or set kiss_port in config)"
  echo "  3. Start rfmpd:"
  if [[ "$IS_ROOT" == "true" ]]; then
    echo "       systemctl start rfmpd"
  else
    echo "       systemctl --user start rfmpd"
    echo "       # or run manually: $BIN_DIR/rfmpd -c $CONFIG_DIR/config.yaml"
  fi
  echo "  4. Open http://localhost:8080"
  echo
  log_info "rfmpd connects to your KISS TNC over TCP. The TNC must be running separately."
  echo
}

main "$@"