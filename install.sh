#!/bin/bash
# rfmpd Installation Script (Separated Architecture)
# Usage: curl -fsSL https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
#    or: wget -qO- https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
#
# Installs rfmpd binary directly and manages Direwolf as a separate host process.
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

# ---------- detect OS & package manager ----------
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

detect_package_manager() {
  if command -v apt-get >/dev/null 2>&1; then
    PKG_MGR="apt"
    PKG_INSTALL="apt-get update && apt-get install -y"
    PKG_DIREWOLF="direwolf"
  elif command -v apk >/dev/null 2>&1; then
    PKG_MGR="apk"
    PKG_INSTALL="apk add"
    PKG_DIREWOLF="direwolf"
  elif command -v dnf >/dev/null 2>&1; then
    PKG_MGR="dnf"
    PKG_INSTALL="dnf install -y"
    PKG_DIREWOLF="direwolf"
  elif command -v yum >/dev/null 2>&1; then
    PKG_MGR="yum"
    PKG_INSTALL="yum install -y"
    PKG_DIREWOLF="direwolf"
  elif command -v pacman >/dev/null 2>&1; then
    PKG_MGR="pacman"
    PKG_INSTALL="pacman -S --noconfirm"
    PKG_DIREWOLF="direwolf"
  else
    PKG_MGR="unknown"
    PKG_INSTALL=""
    PKG_DIREWOLF="direwolf"
  fi
  if [[ "$PKG_MGR" != "unknown" ]]; then
    log_info "Package manager: $PKG_MGR"
  else
    log_warn "Could not detect package manager. You'll need to install Direwolf manually."
  fi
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

# ---------- state ----------
AUDIO_CARD=""
AUDIO_DEVICE=""
PKG_MGR=""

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

  # Strip leading 'v' from version for filename
  local version_for_filename="${latest_tag#v}"
  local url="https://github.com/${repo}/releases/download/${latest_tag}/rfmpd-${version_for_filename}-linux-${platform}.tar.gz"
  log_info "Downloading rfmpd from $url"
  local tmp; tmp="$(mktemp -d)"
  if ! curl -fsSL "$url" -o "$tmp/rfmpd.tar.gz"; then
    log_error "Failed to download $url"
    rm -rf "$tmp"; return 1
  fi
  tar -xzf "$tmp/rfmpd.tar.gz" -C "$tmp"
  local ok=1
  # Release archives use arch-suffixed names (e.g. rfmpd-arm64)
  # Install rfmpd binary (release archives use arch-suffixed names)
  if [[ -f "$tmp/rfmpd-${platform}" ]]; then
    install -m 0755 "$tmp/rfmpd-${platform}" "$BIN_DIR/rfmpd"
    log_success "Installed rfmpd to $BIN_DIR/rfmpd"
  else
    log_error "rfmpd binary not found in release archive"
    ok=0
  fi
  # Install rfmp-display binary (release archives use arch-suffixed names)
  if [[ -f "$tmp/rfmp-display-${platform}" ]]; then
    install -m 0755 "$tmp/rfmp-display-${platform}" "$BIN_DIR/rfmp-display"
    log_success "Installed rfmp-display to $BIN_DIR/rfmp-display"
  else
    log_error "rfmp-display binary not found in release archive"
    ok=0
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

detect_audio() {
  if ! command -v arecord >/dev/null 2>&1; then
    log_warn "arecord not found (alsa-utils); skipping audio detection."
    return 1
  fi
  local out
  out=$(arecord -l 2>/dev/null | grep -E '^card [0-9]+:' || true)
  [[ -z "$out" ]] && { log_warn "arecord reported no capture devices."; return 1; }
  echo
  log_info "Audio capture devices:"
  echo "$out" | nl -ba
  echo
  local n choice
  n=$(echo "$out" | grep -cE '^card [0-9]+:')
  ask "Select device (1-$n) or Enter to skip: " choice ""
  [[ -z "$choice" ]] && { log_info "Skipping audio selection."; return 1; }
  if [[ "$choice" =~ ^[0-9]+$ ]] && (( choice >= 1 && choice <= n )); then
    local line card dev
    line=$(echo "$out" | grep -E '^card [0-9]+:' | sed -n "${choice}p")
    card=$(echo "$line" | sed -n 's/.*card \([0-9]\+\):.*/\1/p')
    dev=$(echo "$line" | sed -n 's/.*device \([0-9]\+\):.*/\1/p')
    if [[ -n "$card" && -n "$dev" ]]; then
      AUDIO_CARD="$card"; AUDIO_DEVICE="$dev"
      log_success "Selected audio: card $AUDIO_CARD, device $AUDIO_DEVICE"
      return 0
    fi
  fi
  log_error "Invalid selection."; return 1
}

check_direwolf() {
  if command -v direwolf >/dev/null 2>&1; then
    log_success "Direwolf found: $(direwolf -v 2>&1 | head -1)"
    return 0
  fi
  log_warn "Direwolf not found in PATH."
  return 1
}

prompt_direwolf_install() {
  check_direwolf && return 0
  echo
  log_info "Direwolf is required for radio operation."
  if [[ "$PKG_MGR" != "unknown" ]]; then
    ask "Install Direwolf now via $PKG_MGR? (Y/n): " yn "Y"
    if [[ "$yn" =~ ^[Yy]$ ]]; then
      log_info "Installing Direwolf..."
      if [[ "$IS_ROOT" == "true" ]]; then
        eval "$PKG_INSTALL $PKG_DIREWOLF"
      else
        eval "sudo $PKG_INSTALL $PKG_DIREWOLF"
      fi
      if check_direwolf; then
        log_success "Direwolf installed successfully."
        return 0
      else
        log_error "Direwolf installation failed."
        return 1
      fi
    fi
  else
    log_info "Please install Direwolf manually (e.g., 'apt install direwolf' or 'apk add direwolf')."
  fi
  return 1
}

# ---------- device groups ----------
# Adds the invoking (or target) user to the groups needed to access serial
# ports (dialout/tty) and audio devices (audio), so Direwolf can open
# /dev/ttyACM0 for PTT and ALSA capture cards without "Permission denied".
# Prints a warning if group membership changed and the user must re-login.
ensure_device_groups() {
  local target_user="${1:-$USER}"
  local groups=()

  # Serial ports for PTT/Hamlib/wfview (ttyACM, ttyUSB, ...)
  if ls /dev/ttyACM* /dev/ttyUSB* >/dev/null 2>&1; then
    groups+=(dialout tty)
  fi
  # Audio capture for the modem (arecord)
  if command -v arecord >/dev/null 2>&1; then
    groups+=(audio)
  fi

  [[ ${#groups[@]} -eq 0 ]] && return 0

  local missing=()
  local g
  for g in "${groups[@]}"; do
    getent group "$g" >/dev/null 2>&1 || continue
    if id -nG "$target_user" 2>/dev/null | tr ' ' '\n' | grep -qx "$g"; then
      :
    else
      missing+=("$g")
    fi
  done

  [[ ${#missing[@]} -eq 0 ]] && { log_info "User '$target_user' is already in all required device groups."; return 0; }

  log_info "User '$target_user' needs to be added to: ${missing[*]}"
  if [[ "$IS_ROOT" == "true" ]]; then
    for g in "${missing[@]}"; do
      usermod -a -G "$g" "$target_user" 2>/dev/null || true
    done
    log_success "Added '$target_user' to groups: ${missing[*]}"
    log_warn "Log out and back in (or run 'newgrp ${missing[0]}') for group changes to take effect."
  elif command -v sudo >/dev/null 2>&1; then
    ask "Add '$target_user' to ${missing[*]} via sudo? (Y/n): " yn "Y"
    if [[ "$yn" =~ ^[Yy]$ ]]; then
      for g in "${missing[@]}"; do
        sudo usermod -a -G "$g" "$target_user" 2>/dev/null || true
      done
      log_success "Added '$target_user' to groups: ${missing[*]}"
      log_warn "Log out and back in (or run 'newgrp ${missing[0]}') for group changes to take effect."
    else
      log_warn "Skipped. Direwolf may fail to open serial/audio devices (Permission denied)."
    fi
  else
    log_warn "Cannot modify groups without sudo. Ask your admin to run:"
    log_warn "  sudo usermod -a -G ${missing[*]} $target_user"
    log_warn "Then log out and back in for the change to take effect."
  fi
}

ensure_user() {
  if [[ "$IS_ROOT" != "true" ]]; then
    log_info "Running as non-root user '$USER'. rfmpd will run as this user."
    ensure_device_groups "$USER"
    return
  fi
  if id "$RFMPD_USER" >/dev/null 2>&1; then
    log_info "User '$RFMPD_USER' exists."
  else
    log_info "Creating system user '$RFMPD_USER'..."
    useradd --system --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$RFMPD_USER" 2>/dev/null \
      || useradd --system --home-dir "$DATA_DIR" "$RFMPD_USER"
    log_success "Created user '$RFMPD_USER'."
  fi
  for g in audio dialout tty plugdev; do
    getent group "$g" >/dev/null 2>&1 && usermod -a -G "$g" "$RFMPD_USER" 2>/dev/null || true
  done
  log_info "Ensured user '$RFMPD_USER' is in audio, dialout, tty, plugdev groups."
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

# Install Modem73 binary (optional). The Modem73 binary is published in the
# dougsko/modem73-image repo. Set MODEM73_IMAGE_REPO (e.g. "dougsko/modem73-image")
# to enable this step; otherwise it is skipped.
install_modem73_binary() {
  if [[ -z "${MODEM73_IMAGE_REPO:-}" ]]; then
    log_info "Modem73 binary install skipped (MODEM73_IMAGE_REPO not set)."
    return 0
  fi
  echo
  ask "Install the optional Modem73 modem binary from ${MODEM73_IMAGE_REPO}? (y/N): " yn "N"
  [[ "$yn" != "y" && "$yn" != "Y" ]] && { log_info "Skipping Modem73 binary."; return 0; }

  local arch platform
  arch="$(uname -m)"
  case "$arch" in
    x86_64|amd64)  platform="amd64" ;;
    aarch64|arm64) platform="arm64" ;;
    armv7l|armv6l) platform="armv7" ;;
    *) log_error "Unsupported architecture for Modem73: $arch"; return 1 ;;
  esac

  local tmp; tmp="$(mktemp -d)"
  local installed=0

  # Try a release asset first, then fall back to a raw binary on the main branch.
  local tag=""
  tag=$(curl -fsSL "https://api.github.com/repos/${MODEM73_IMAGE_REPO}/releases/latest" 2>/dev/null \
    | python3 -c "import sys,json; print(json.load(sys.stdin).get('tag_name',''))" 2>/dev/null || true)

  local urls=()
  if [[ -n "$tag" ]]; then
    urls+=("https://github.com/${MODEM73_IMAGE_REPO}/releases/download/${tag}/modem73-${platform}")
  fi
  urls+=("https://raw.githubusercontent.com/${MODEM73_IMAGE_REPO}/main/bin/modem73-${platform}")

  local url
  for url in "${urls[@]}"; do
    log_info "Trying $url"
    if curl -fsSL "$url" -o "$tmp/modem73" 2>/dev/null && [[ -s "$tmp/modem73" ]]; then
      if install -m 0755 "$tmp/modem73" "$BIN_DIR/modem73"; then
        installed=1
        break
      fi
    fi
  done

  rm -rf "$tmp"

  if [[ $installed -eq 1 ]]; then
    log_success "Installed Modem73 binary to $BIN_DIR/modem73"
    # Point rfmpd at the installed binary when we can.
    if [[ -f "$CONFIG_DIR/config.yaml" ]]; then
      if ! grep -q "modem73_binary_path" "$CONFIG_DIR/config.yaml"; then
        sed -i "/^network:/a\\  modem73_binary_path: \"$BIN_DIR/modem73\"" "$CONFIG_DIR/config.yaml" 2>/dev/null || true
      fi
    fi
    return 0
  fi

  log_warn "Could not install the Modem73 binary automatically."
  log_info "You can install it manually and set network.modem73_binary_path in the config."
  return 1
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
  direwolf_host: "127.0.0.1"
  direwolf_port: 8001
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
  sync_interval_min: 30
  sync_interval_max: 600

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

direwolf:
  config_path: ""
  restart_on_config_change: true
EOF
  if [[ "$IS_ROOT" == "true" ]]; then
    chown "$RFMPD_USER:$RFMPD_USER" "$cfg" 2>/dev/null || true
  fi
  log_success "Wrote $cfg"
}

find_or_create_direwolf_config() {
  local candidates=(
    "$HOME/direwolf-7300.conf"
    "$HOME/direwolf.conf"
    "$HOME/.config/direwolf.conf"
    "$HOME/config/direwolf.conf"
    "$HOME/config/direwolf/direwolf.conf"
  )
  local c
  for c in "${candidates[@]}"; do
    [[ -f "$c" ]] && { log_info "Using direwolf config: $c"; echo "$c"; return 0; }
  done
  local target="$HOME/direwolf.conf"
  cat > "$target" <<'EOF'
# Direwolf configuration (generated by install.sh) -- edit for your radio.

# Sound card (ALSA). Example: ADEVICE=plughw:2,0
# ADEVICE=plughw:2,0

# KISS TCP server (rfmpd connects here).
KISSPORT=8001

# Modem baud rate.
MODEM=1200

# Callsign.
MYCALL=N0CALL

# PTT via Hamlib/wfview on localhost:4533.
# PTT=...

# Forward error correction.
FX25TX
EOF
  if [[ -n "$AUDIO_CARD" && -n "$AUDIO_DEVICE" ]]; then
    sed -i "s|^# ADEVICE=plughw:2,0|ADEVICE=plughw:$AUDIO_CARD,$AUDIO_DEVICE|" "$target"
  fi
  log_success "Created direwolf config: $target"
  echo "$target"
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
  echo "         (Separated Architecture - No Containers)"
  echo "=============================================================="
  echo
  detect_os
  detect_package_manager
  echo
  if [[ "$IS_ROOT" == "true" ]]; then
    log_info "Mode: system (root)."
  else
    log_info "Mode: user-local (as '$USER')."
  fi

  # 1. Check/install Direwolf
  log_info "Step 1/6: Checking for Direwolf..."
  prompt_direwolf_install || true
  echo

  # 2. Audio device
  log_info "Step 2/6: Audio device detection..."
  detect_audio || true
  echo

  # 3. User & directories
  log_info "Step 3/6: Setting up user and directories..."
  ensure_user
  create_dirs
  echo

  # 4. Install rfmpd binary
  log_info "Step 4/6: Installing rfmpd binary..."
  install_rfmpd_binary
  echo

  # 4.5. Install Modem73 binary (optional)
  log_info "Step 4.5/6: Installing Modem73 binary (optional)..."
  install_modem73_binary
  echo

  # 5. Write config
  log_info "Step 5/6: Writing configuration..."
  write_rfmpd_config
  find_or_create_direwolf_config
  echo

  # 6. Install systemd service (optional)
  log_info "Step 6/6: Systemd service (optional)..."
  install_systemd_service
  echo

  echo "============================================================"
  echo "                    Installation Complete"
  echo "============================================================"
  echo
  log_info "Next steps:"
  echo "  1. Edit config:        $CONFIG_DIR/config.yaml  (set node.callsign)"
  echo "  2. Edit direwolf.conf: the path printed above (set ADEVICE, MYCALL, PTT)"
  echo "  3. Start rfmpd:"
  if [[ "$IS_ROOT" == "true" ]]; then
    echo "       systemctl start rfmpd"
  else
    echo "       systemctl --user start rfmpd"
    echo "       # or run manually: $BIN_DIR/rfmpd -c $CONFIG_DIR/config.yaml"
  fi
  echo "  4. Open http://localhost:8080 and use Settings -> Direwolf to"
  echo "     start/stop/restart Direwolf, edit its config, and watch logs (SSE)."
  echo
  log_info "Direwolf is managed by rfmpd as a separate host process."
  echo
}

main "$@"