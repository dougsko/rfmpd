# RFMP Daemon Deployment

This document describes how rfmpd is installed and deployed. rfmpd runs as a single binary and connects to a KISS TNC (Direwolf, modem73, soundmodem, kissattach, etc.) over TCP. The TNC is managed separately by the user.

---

## 1. System Overview

```
┌──────────────────────────────────────────────────────────────────────┐
│                    Linux host (Orange Pi Zero 2W, RPi, x86, etc.)      │
│                                                                       │
│  ┌─────────────┐       TCP :8001        ┌──────────────────────┐     │
│  │  KISS TNC   │◄─────── KISS ─────────►│       rfmpd          │     │
│  │ (Direwolf,  │    AX.25 UI frames     │  (RFMP daemon)       │     │
│  │  modem73,   │                         │                      │     │
│  │  soundmodem,│                         │                      │     │
│  │  kissattach)│                         │                      │     │
│  └──────┬──────┘                         └──────────┬───────────┘     │
│         │ audio + PTT                               │ HTTP :8080      │     │
│  ┌──────┴──────┐                         ┌──────────┴───────────┐     │
│  │  Sound card │                         │   Web UI / API       │     │
│  │  (Digirig,  │                         │   (vanilla JS +      │     │
│  │   QMX, etc.)│                         │    WebSocket)        │     │
│  └────────────┘                         └──────────────────────┘     │
└────────────────────────────────────────────────────────────────────────┘
                              │ RF
                         ┌────┴────┐
                         │  Radio  │
                         └─────────┘
```

**rfmpd** connects to a KISS TNC over TCP KISS (default `127.0.0.1:8001`).
The TNC handles sound card I/O, modem (1200/300 baud), PTT, and KISS framing.
rfmpd handles RFMP protocol logic, storage, sync, and the web interface.

**rfmpd does NOT manage the TNC process.** You must start/stop/configure your TNC separately.

---

## 2. Installation (Direct Binary)

The recommended installation method uses the install script:

```bash
# One-line install (user-local, no root required)
curl -fsSL https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash

# Or with wget
wget -qO- https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
```

The install script:
1. Detects your OS
2. Creates user-local directories (`~/.local/bin`, `~/.config/rfmpd`, `~/.local/share/rfmpd`)
3. Installs `rfmpd` and `rfmp-display` binaries
4. Generates initial `config.yaml` with your callsign
5. Installs a systemd user service (or system service if run as root)

**The install script does NOT install or configure a KISS TNC.** You must set that up separately.

---

## 3. File Locations

The installer supports two modes. Document both rather than assuming only home-directory paths:

| Mode | Binaries | Service Unit | Config to Preserve | Data/Logs to Preserve |
|------|----------|--------------|-------------------|----------------------|
| **User** | `~/.local/bin/rfmpd`, `~/.local/bin/rfmp-display` | `~/.config/systemd/user/rfmpd.service` | `~/.config/rfmpd/` | `~/.local/share/rfmpd/` (DB, SQLite sidecars, `logs/`) |
| **Root/System** | `/usr/local/bin/rfmpd`, `/usr/local/bin/rfmp-display` | `/etc/systemd/system/rfmpd.service` | `/etc/rfmpd/` | `/var/lib/rfmpd/` and `/var/log/rfmpd/` |

---

## 4. KISS TNC Configuration

rfmpd connects to a KISS TNC over TCP. Configure in `~/.config/rfmpd/config.yaml`:

```yaml
network:
  kiss_host: "127.0.0.1"   # TNC host (where KISS TCP server listens)
  kiss_port: 8001          # KISS TCP port
  reconnect_interval: 5    # Seconds between reconnection attempts
  offline_mode: false      # Set true to run without a TNC
```

### Supported KISS TNCs

| TNC | Description | KISS Port Config |
|-----|-------------|------------------|
| **Direwolf** | Software TNC, sound card modem | `KISSPORT=8001` in `direwolf.conf` |
| **modem73** | Icom IC-7300/9700 integrated modem | Typically port 8001 |
| **soundmodem** | Linux kernel soundmodem | `kissattach` or `smctl` |
| **kissattach** | Linux kernel AX.25/KISS | `kissattach /dev/ttyUSB0` |
| **Mobilinkd TNC3** | Hardware TNC, Bluetooth | Configured via app |

### Direwolf Example (`~/direwolf.conf`)

```ini
ADEVICE=plughw:2,0          # Your sound card (find with: arecord -l)
KISSPORT=8001               # KISS TCP port rfmpd connects to
MODEM=1200                  # Modem speed (1200 baud VHF, 300 baud HF)
MYCALL=N0CALL               # Your callsign
PTT RIG 2 localhost:4533    # PTT via wfview/Hamlib on localhost:4533
FX25TX                      # Forward error correction
```

---

## 5. Starting rfmpd

### As user (systemd user service):

```bash
# Start
systemctl --user start rfmpd

# Enable on boot (requires linger)
loginctl enable-linger $USER
systemctl --user enable rfmpd

# View logs
journalctl --user -u rfmpd -f
```

### As root (system service):

```bash
systemctl start rfmpd
systemctl enable rfmpd
journalctl -u rfmpd -f
```

### Manual (foreground):

```bash
rfmpd -c ~/.config/rfmpd/config.yaml
```

---

## 6. Web UI

Open `http://<host>:8080` in a browser.

The Settings page shows:
- **Session**: Nickname, callsign, SSID
- **Network**: KISS host/port
- **Sync**: Base/max sync intervals
- **Storage**: Database path
- **Protocol**: Fragment threshold
- **Timing**: Base delay, jitter
- **Logging**: Level, file rotation
- **Payload Encoding**: 15 encodings
- **Appearance**: Light/dark theme

**No TNC management tab** — you manage your KISS TNC externally.

---

## 7. Hardware Profiles (for reference)

| Device | USB ID | ALSA Device | PTT Method |
|--------|--------|-------------|------------|
| Digirig | `10c4:ea60` | `plughw:CARD=CODEC,DEV=0` | Serial RTS |
| Digirig Lite | `0d8c:0012` (CM108) | `plughw:CARD=CODEC,DEV=0` | CM108 GPIO |
| QMX | `0483:a34c` | `plughw:CARD=QMX,DEV=0` | Hamlib CAT |
| IC-7300 | `0483:a34c` | `plughw:CARD=IC-7300,DEV=0` | CAT (modem73) |

Find your device:
```bash
arecord -l
# Example output:
# card 2: CODEC [USB Audio CODEC], device 0: USB Audio [USB Audio]
# → ADEVICE=plughw:2,0
```

---

## 8. Troubleshooting

| Symptom | Cause | Fix |
|---------|-------|-----|
| rfmpd says "connecting to KISS TNC..." | TNC not running or wrong port | Start your TNC; verify `kiss_host`/`kiss_port` in config |
| "Permission denied" on sound device | User not in audio group | `sudo usermod -aG audio $USER` then re-login |
| TNC fails to start | Wrong ALSA device in TNC config | Run `arecord -l`, update TNC config |
| Port 8080 in use | Another process using port | Kill conflicting process or change API port |
| "Failed to connect to KISS TNC" | TNC not running | Start TNC first, then rfmpd |
| No messages syncing | TNC not on same frequency | Verify both nodes on same RF frequency |

---

## 9. Multi-Node Testing

To test RFMP sync between two machines:

1. Install rfmpd on both machines using install.sh
2. Configure different callsigns in `~/.config/rfmpd/config.yaml` (e.g., `N0CALL-1`, `N0CALL-2`)
3. Configure identical KISS TNC settings on both (same frequency, baud rate)
4. Start TNC on both machines
5. Start rfmpd on both machines
6. Use the web UI or API to send messages from one node
7. Messages will sync via RFMP over the radio link (AX.25 KISS)

Note: RFMP sync happens over the radio link (KISS/AX.25), not over IP.
Both nodes must be on the same frequency and able to hear each other.

---

## 10. Uninstalling

The installer has two modes. **Document both** rather than assuming only home-directory paths.

### Preserve Config/Data (Safe Removal)

This procedure stops the daemon and removes only the binary and service unit. It does NOT remove configuration, message database, logs, or their parent directories.

#### User-mode install:
```bash
# Stop and disable service
systemctl --user stop rfmpd
systemctl --user disable rfmpd
systemctl --user daemon-reload

# Remove binaries and service unit ONLY
rm -f ~/.local/bin/rfmpd ~/.local/bin/rfmp-display
rm -f ~/.config/systemd/user/rfmpd.service
```

#### System/root-mode install:
```bash
# Stop and disable service
sudo systemctl stop rfmpd
sudo systemctl disable rfmpd
sudo systemctl daemon-reload

# Remove binaries and service unit ONLY
sudo rm -f /usr/local/bin/rfmpd /usr/local/bin/rfmp-display
sudo rm -f /etc/systemd/system/rfmpd.service
```

**The above commands do NOT remove:**
- Config directory (`~/.config/rfmpd/` or `/etc/rfmpd/`)
- Data directory (`~/.local/share/rfmpd/` or `/var/lib/rfmpd/`)
- Logs (`~/.local/share/rfmpd/logs/` or `/var/log/rfmpd/`)
- Any custom paths specified via `-c` flag — inspect `storage.database_path` and `logging.file` before cleanup

---

### Full Removal (Permanent Deletion)

**⚠️ THIS DELETES ALL MESSAGES, SETTINGS, AND LOGS.** Run the safe removal first, then:

#### User-mode install:
```bash
rm -rf ~/.config/rfmpd ~/.local/share/rfmpd
```

#### System/root-mode install:
```bash
sudo rm -rf /etc/rfmpd /var/lib/rfmpd /var/log/rfmpd
```

If you used a custom config path (`-c /path/to/config.yaml`), also remove the directories containing `storage.database_path` and `logging.file` from that config.

**The installer does not create a service account.** Do not delete a service account as part of these instructions.

---

## 11. Project Structure

(See the project structure section in the main README for the full directory layout)

---

## 12. License

MIT License