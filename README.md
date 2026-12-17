# RFMP Daemon (rfmpd)

[![Go Version](https://img.shields.io/badge/go-1.24+-blue.svg)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/dougsko/rfmpd)](https://github.com/dougsko/rfmpd/releases)

**RFMP Daemon** is a radio frequency mesh protocol daemon for amateur packet radio. It implements the **RF Microblog Protocol (RFMP)** — a decentralized, append-only messaging protocol for half-duplex AX.25 networks — with a web-based UI for configuration, process management, and monitoring.

---

## Architecture

```
┌────────────────────────────────────────────────────────────────────────────┐
│                         Linux Host (Pi, Orange Pi, x86, etc.)               │
│                                                                            │
│  ┌──────────────┐       TCP :8001 (KISS)       ┌─────────────────────┐    │
│  │   KISS TNC   │◄────────────────────────────►│       rfmpd         │    │
│  │ (Direwolf,   │    AX.25 UI frames           │  (RFMP daemon)      │    │
│  │  modem73,    │                               │                     │    │
│  │  soundmodem, │                               │                     │    │
│  │  kissattach) │                               │                     │    │
│  └──────┬───────┘                               └──────────┬──────────┘    │
│         │ audio + PTT                                     │ HTTP :8080    │    │
│  ┌──────┴───────┐                               ┌─────────┴──────────┐    │
│  │  Sound card  │                               │   Web UI / API    │    │
│  │  (Digirig,   │                               │ (vanilla JS +     │    │
│  │   QMX, etc.) │                               │  WebSocket)       │    │
│  └──────────────┘                               └───────────────────┘    │
└────────────────────────────────────────────────────────────────────────────┘
                              │ RF (VHF/UHF/HF)
                         ┌────┴────┐
                         │  Radio  │
                         └─────────┘
```

- **rfmpd**: Single Go binary. Handles RFMP protocol, message storage (SQLite), state-vector synchronization with bloom filters, fragmentation/reassembly, timing, REST API, WebSocket updates, and an embedded vanilla JavaScript web UI.
- **KISS TNC**: External process (Direwolf, modem73, soundmodem, kissattach, etc.). Handles sound card I/O, modem (1200/300 baud), PTT, KISS framing. **Managed separately by user** — rfmpd only connects via TCP KISS.
- **Web UI**: Served from embedded static files. Real-time message updates via WebSocket. No external frontend dependencies at runtime.

---

## Features

### Protocol (RFMP)
- **Binary wire format**: Protocol Buffers (proto3) — 30–50% smaller than text-based v0.3
- **Frame types**: `MSG` (messages), `FRAG` (fragmented frames), `SVEC` (state vectors with bloom filters), `REQ` (sync requests)
- **Message IDs**: Deterministic SHA-256 (48-bit) from `sender + timestamp + body` — enables deduplication
- **Per-node sequence numbers**: Monotonic counters for synchronization
- **Fragmentation**: Automatic splitting of frames > threshold (default 800 bytes) with reassembly timeout (5 min)
- **Sync**: Periodic SVEC broadcasts with **bloom filter synchronization** (full + incremental delta filters)
- **Delta sync**: Incremental bloom filters with sequence tracking, gap detection, and REQ fallback
- **Adaptive bloom sizing**: Filter size scales with message count per node
- **Linear backoff**: SVEC interval backs off linearly (base, 2×base, 3×base… up to max) when no inbound traffic heard

### Daemon Capabilities
- **SQLite storage**: Messages, fragments, nodes, channels, users, vector clock, transmission queue
- **Transmission queue**: SQLite-backed with delayed scheduling; stale pending entries are discarded at startup
- **Payload encoding**: 15 built-in encodings (none, gzip, deflate, zlib, lzw, base64, base32, hex, xor, reverse, shift, nibbleswap, bitrotate, randomxor, polynomial) with single-byte wire ID prefix
- **Offline mode**: Run without a KISS TNC for development/testing
- **RF simulator**: Built-in KISS broker (`cmd/rf-sim`) for multi-node CI testing with packet loss, latency, baud-rate limiting
- **Hardware display**: Optional `rfmp-display` binary for small LCD/OLED screens (keyboard/LED/framebuffer)

### Web UI (vanilla JavaScript, embedded)
- **Messages timeline**: Channel-filtered, infinite scroll, reply threading, author badges
- **Channel management**: Create/delete channels, per-channel message counts
- **Node list**: Active nodes with last-seen, message/sync/req counts
- **Settings** (all persisted to `config.yaml`):
  - Session: nickname, callsign, SSID
  - Network: KISS host/port
  - Sync: base/max sync intervals
  - Storage: database path
  - Protocol: fragment threshold
  - Timing: base delay and jitter
  - Logging: level, file, max size, backup count
  - Payload Encoding: all 15 encodings
  - Appearance: light/dark theme
- **System**: Version check, GitHub release auto-update (downloads + replaces binary, restarts service)
- **Theme**: Light/dark toggle (persisted in localStorage)
- **Responsive**: Mobile-first, works on phone browsers

### API (REST + WebSocket)
| Method | Path | Description |
|--------|------|-------------|
| GET | `/health` | Health check |
| GET | `/messages` | List messages (query: `limit`, `channel`, `from_node`, `before`) |
| POST | `/messages` | Send message (`channel`, `body`, `reply_to?`, `author?`) — returns **201** |
| GET | `/messages/:id` | Get single message |
| GET | `/nodes` | Active nodes (query: `active_hours`) |
| GET | `/channels` | List channels |
| POST | `/channels` | Create channel — returns **201** |
| DELETE | `/channels/:name` | Delete channel (if empty) |
| GET | `/status` | Daemon status (version, uptime, connected, callsign, stats) |
| GET | `/version` | Version/commit information |
| GET | `/config/callsign` | Get current callsign/SSID |
| POST | `/config/callsign` | Set callsign/SSID (persists) |
| GET | `/config` | Full config (for UI settings form) |
| PUT | `/config` | Update config (merged, validated, persisted) |
| GET | `/config/encoding` | Current + available payload encodings |
| PUT | `/config/encoding` | Change payload encoding (persists) |
| GET | `/stream` | WebSocket: real-time message updates |
| GET | `/update/check` | Check GitHub for latest release |
| POST | `/update/install` | Download & install latest release (restarts service) |
| POST | `/shutdown` | Shutdown host (requires root) |

---

## Quick Start

### One-line install (user-local, no root)
```bash
curl -fsSL https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
```
The script:
1. Detects your OS
2. Creates `~/.local/bin`, `~/.config/rfmpd`, `~/.local/share/rfmpd`
3. Downloads latest `rfmpd` + `rfmp-display` binaries for your arch (amd64/arm64/armv7)
4. Prompts for your callsign, writes `~/.config/rfmpd/config.yaml`
5. Installs systemd **user** service (`systemctl --user enable rfmpd`)

**You must install and configure a KISS TNC (Direwolf, modem73, etc.) separately.**

### Manual binary install
Current releases provide the daemon as a standalone Linux binary for amd64 and
arm64; no archive extraction is needed.
```bash
ARCH=amd64  # or arm64
TMP=$(mktemp)
curl -fsSL "https://github.com/dougsko/rfmpd/releases/latest/download/rfmpd-linux-${ARCH}" -o "$TMP"
sudo install -m 0755 "$TMP" /usr/local/bin/rfmpd
rm -f "$TMP"
```
Build from source below if you also need `rfmp-display` or another architecture.

### Build from source
```bash
git clone https://github.com/dougsko/rfmpd
cd rfmpd
go build -ldflags="-s -w" -o rfmpd .
go build -ldflags="-s -w" -o rfmp-display ./cmd/rfmp-display
```

---

## Configuration

### rfmpd config (`~/.config/rfmpd/config.yaml` or `/etc/rfmpd/config.yaml`)
```yaml
node:
  callsign: "N0CALL"      # REQUIRED - your callsign
  ssid: 0                 # Optional SSID (0-15)

network:
  kiss_host: "127.0.0.1"   # KISS TNC TCP server host
  kiss_port: 8001          # KISS TNC TCP KISS port
  reconnect_interval: 5    # Seconds between reconnection attempts
  offline_mode: false      # true = run without a KISS TNC

protocol:
  fragment_threshold: 200  # bytes, messages larger are fragmented
  payload_encoding: none   # none, gzip, deflate, zlib, lzw, base64, base32, hex, xor, reverse, shift, nibbleswap, bitrotate, randomxor, polynomial

timing:
  base_delay: 0.2         # seconds
  jitter: 0.4             # seconds, random added to base

sync:
  sync_interval: 60       # base SVEC interval (seconds)
  sync_interval_max: 120  # max backoff cap (seconds)
  full_sync_interval: 60  # send full bloom filter every N SVECs

storage:
  database_path: "/var/lib/rfmpd/messages.db"

api:
  host: "0.0.0.0"
  port: 8080
  cors_origins: ["*"]

logging:
  level: "INFO"           # DEBUG, INFO, WARNING, ERROR
  file: "/var/log/rfmpd/rfmpd.log"
  max_size: 10485760      # 10 MB
  backup_count: 5
```

### KISS TNC Configuration

rfmpd connects to a KISS TNC over TCP. You must run a KISS TNC (Direwolf, modem73, soundmodem, kissattach, etc.) separately and configure it to listen on the TCP port specified by `kiss_port`.

**Direwolf example** (`~/direwolf.conf`):
```ini
# Sound card (ALSA) - REQUIRED, find with: arecord -l
ADEVICE=plughw:2,0

# KISS TCP server (rfmpd connects here)
KISSPORT=8001

# Modem speed
MODEM=1200

# Your callsign (must match rfmpd config)
MYCALL=N0CALL

# PTT via wfview/Hamlib on localhost:4533
PTT RIG 2 localhost:4533

# Forward error correction
FX25TX
```

**modem73 example**: Configure modem73 to expose a KISS TCP server on port 8001. See modem73 documentation.

---

## Running

### User service (installed by install.sh)
```bash
systemctl --user start rfmpd
systemctl --user enable rfmpd
loginctl enable-linger $USER  # persist across logout
journalctl --user -u rfmpd -f
```

### System service (root install)
```bash
sudo systemctl start rfmpd
sudo systemctl enable rfmpd
journalctl -u rfmpd -f
```

### Foreground (development)
```bash
rfmpd -c ~/.config/rfmpd/config.yaml
# Verbose: rfmpd -c ~/.config/rfmpd/config.yaml -v
# Simulator: rfmpd -c ~/.config/rfmpd/config.yaml --sim --sim-port 8055
```

### Web UI
Open `http://<host>:8080` in a browser.

---

## Testing & Simulation

### Unit and browser tests

```bash
# Go unit and integration tests
go test ./...

# Browser tests (desktop and mobile Chromium)
cd web
npm ci
npx playwright install chromium
npm test
```

### RF Simulator (multi-node, no radio needed)
```bash
# Build
go build -o rfmpd .
go build -o rf-sim ./cmd/rf-sim

# Run scenarios (starts broker + multiple rfmpd instances)
./rf-sim                          # all scenarios
./rf-sim -continuous -churn-duration 60s  # continuous churn test
./rf-sim -baud 1200              # simulate 1200 baud channel
./rf-sim -verbose                # show broker traffic
```

Scenarios include: basic messaging, late-joiner SVEC sync, crash recovery, partition heal, fragmentation stress, multi-client WebSocket, poor reception, large payloads, high volume, heavy loss (40%), rapid crash cycling, rapid churn.

### Bot (API load testing)
```bash
python3 bot.py --ip 192.168.1.6:8080 --delay 10
python3 bot.py  # defaults to two hardcoded test nodes
```

---

## Hardware

| Device | USB ID | ALSA Device | PTT Method |
|--------|--------|-------------|------------|
| Digirig | `10c4:ea60` | `plughw:CARD=CODEC,DEV=0` | Serial RTS |
| Digirig Lite | `0d8c:0012` (CM108) | `plughw:CARD=CODEC,DEV=0` | CM108 GPIO |
| QMX | `0483:a34c` | `plughw:CARD=QMX,DEV=0` | Hamlib CAT |

Find your device:
```bash
arecord -l
# Example output:
# card 2: CODEC [USB Audio CODEC], device 0: USB Audio [USB Audio]
#   Subdevices: 1/1
#   Subdevice #0: subdevice #0
# → ADEVICE=plughw:2,0
```

### Carrier HAT (KiCad)
`hardware/carrier-hat/` — PCB for Raspberry Pi Zero 2W / Orange Pi Zero 2W with:
- USB-C power + data
- Digirig/Digirig Lite / QMX footprint
- GPIO header for PTT/LED
- `generate_pcb.py` for parameterized fabrication

### Enclosure (OpenSCAD)
`hardware/enclosure/pager-enclosure.scad` — 3D printable pager-style case.

---

## Protocol Specification

- **PROTOCOL.md** — Implementation-focused spec with wire format, frame types, fragmentation, sync, AX.25/KISS framing, test vectors
- **rfmp-rfc.txt** — RFC-style informational memo
- **test_vectors.json** — **Legacy** conformance vectors (RFMP v0.4, vector-clock SVEC). Does NOT cover current bloom filters, REQ/DeltaGap, author field, uint64 timestamps, or generic frame fragmentation.

---

## Project Structure

```
rfmpd/
├── cmd/
│   ├── rf-sim/          # RF network simulator (broker + scenarios)
│   └── rfmp-display/    # Hardware display client (LCD/OLED)
├── docs/
│   ├── PROTOCOL.md      # Protocol specification
│   └── rfmp-rfc.txt     # RFC-style memo
├── hardware/
│   ├── carrier-hat/     # KiCad PCB (generate_pcb.py)
│   └── enclosure/       # OpenSCAD + STL
├── internal/
│   ├── api/             # REST API + WebSocket + embedded web UI
│   ├── config/          # YAML config with defaults & persistence
│   ├── daemon/          # Core daemon (run loops, frame handling, sync)
│   ├── encoding/        # 15 payload encodings + registry
│   ├── network/         # AX.25, KISS, KISS client
│   ├── protocol/        # RFMP frames (MSG/FRAG/SVEC/REQ), protobuf, parser
│   ├── storage/         # SQLite database (messages, nodes, channels, queue)
│   ├── sync/            # Bloom filters, timing/delay calculations
│   └── version/         # Version info
├── web/                 # Vanilla JavaScript web UI source (embedded at build)
│   ├── static/css/style.css
│   ├── static/js/app.js
│   └── index.html
├── bot.py               # Chatter bot for API testing
├── config.yaml.example  # Sample config
├── install.sh           # One-line installer
├── main.go              # Entry point
├── go.mod / go.sum
├── openapi.yaml         # OpenAPI 3.1 spec
├── test_vectors.json    # Legacy protocol conformance vectors
├── DEPLOYMENT.md        # Detailed deployment guide
├── LICENSE              # MIT
├── Makefile
└── VERSION
```

---

## License

MIT License — see [LICENSE](LICENSE).

---

## Links

- **GitHub**: https://github.com/dougsko/rfmpd
- **Releases**: https://github.com/dougsko/rfmpd/releases
- **Protocol Spec**: [docs/PROTOCOL.md](docs/PROTOCOL.md)
- **RFC**: [docs/rfmp-rfc.txt](docs/rfmp-rfc.txt)
- **Deployment Guide**: [DEPLOYMENT.md](DEPLOYMENT.md)