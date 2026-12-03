# RFMP Daemon Deployment

This document describes how rfmpd is installed and deployed using the separated architecture where rfmpd runs as a single binary and manages Direwolf as a separate host process.

---

## 1. System Overview

```
┌──────────────────────────────────────────────────────────────────────┐
│                    Linux host (Orange Pi Zero 2W, RPi, etc.)           │
│                                                                       │
│  ┌─────────────┐       TCP :8001        ┌──────────────────────┐     │
│  │  Direwolf   │◄─────── KISS ─────────►│       rfmpd          │     │
│  │  (TNC)      │                         │  (RFMP daemon)       │     │
│  └──────┬──────┘                         └──────────┬───────────┘     │
│         │ audio + PTT                               │ HTTP :8080      │     │
│  ┌──────┴──────┐                         ┌──────────┴───────────┐     │
│  │  Sound card │                         │   Web UI / API       │     │
│  │  (Digirig)  │                         │   (browser client)   │     │
│  └──────┴──────┘                         └──────────────────────┘     │
│                                                                        │
└────────────────────────────────────────────────────────────────────────┘
          │ RF
       ┌──┴──┐
       │Radio│
       └─────┘
```

**rfmpd** connects to Direwolf over TCP KISS (default `127.0.0.1:8001`).
Direwolf handles the sound card, modem, and PTT control. rfmpd handles
protocol logic, storage, sync, and the web interface.

rfmpd manages Direwolf as a child process using Go's `exec.Command`:
- Starts/stops/restarts Direwolf via the web UI or API
- Streams Direwolf logs via Server-Sent Events (SSE)
- Validates and edits Direwolf config file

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
1. Detects your OS and package manager
2. Prompts to install Direwolf if missing
3. Detects audio devices via `arecord -l`
4. Creates user-local directories (`~/.local/bin`, `~/.config/rfmpd`, `~/.local/share/rfmpd`)
5. Installs `rfmpd` and `rfmp-display` binaries
6. Generates initial `config.yaml` with your callsign
7. Creates a sample Direwolf config (`~/direwolf.conf`)
8. Installs a systemd user service (or system service if run as root)

---

## 3. File Locations (user-local install)

| Path | Contents |
|------|----------|
| `~/.local/bin/rfmpd` | Daemon binary |
| `~/.local/bin/rfmp-display` | Display simulator binary |
| `~/.config/rfmpd/config.yaml` | Daemon configuration |
| `~/.local/share/rfmpd/messages.db` | SQLite message database |
| `~/.local/share/rfmpd/logs/rfmpd.log` | Daemon log file |
| `~/.local/share/rfmpd/direwolf.log` | Direwolf log file |
| `~/direwolf.conf` | Direwolf config (auto-discovered) |
| `~/.config/systemd/user/rfmpd.service` | User systemd service |

If installed as root (system-wide):
- Binaries in `/usr/local/bin/`
- Config in `/etc/rfmpd/`
- Data in `/var/lib/rfmpd/`
- Logs in `/var/log/rfmpd/`
- System service in `/etc/systemd/system/rfmpd.service`

---

## 4. Direwolf Configuration

Direwolf config is auto-discovered from standard locations (first match):
1. `~/direwolf.conf`
2. `~/.config/direwolf.conf`
3. `~/config/direwolf.conf`
4. `~/config/direwolf/direwolf.conf`
5. `./direwolf.conf`

The install script creates a sample `~/direwolf.conf` with:
- `ADEVICE` - ALSA audio device (e.g., `plughw:2,0` for USB Audio CODEC)
- `KISSPORT=8001` - KISS TCP port rfmpd connects to
- `MODEM=1200` - Modem speed (1200 baud VHF, 300 baud HF)
- `MYCALL` - Callsign (from install prompt)
- `PTT` - Push-to-talk method (Hamlib/wfview on localhost:4533)
- `FX25TX` - Forward error correction

**Critical**: Edit `~/direwolf.conf` after install to set:
- `ADEVICE` to match your sound card (use `arecord -l` to find it)
- `MYCALL` to your actual callsign
- `PTT` for your radio (e.g., `PTT RIG 2 localhost:4533` for wfview)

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

## 6. Direwolf Management via Web UI

Open `http://<host>:8080` → Settings → **Direwolf** tab:

- **Status**: Shows running/stopped state
- **Start/Stop/Restart**: Controls the Direwolf process
- **Config Editor**: Edit `direwolf.conf` directly in browser
- **Live Logs**: SSE stream of Direwolf stdout/stderr

All actions are performed by rfmpd managing Direwolf as a child process -
no separate systemd unit for Direwolf needed.

---

## 6. Hardware Profiles (for reference)

| Device | USB ID | ALSA Device | PTT Method |
|--------|--------|-------------|------------|
| Digirig | `10c4:ea60` | `plughw:CARD=CODEC,DEV=0` | Serial RTS |
| Digirig Lite | `0d8c:0012` (CM108) | `plughw:CARD=CODEC,DEV=0` | CM108 GPIO |
| QMX | `0483:a34c` | `plughw:CARD=QMX,DEV=0` | Hamlib CAT |

Find your device with `arecord -l` and set `ADEVICE=plughw:X,Y` in
`~/direwolf.conf`.

For wfview/Hamlib PTT on port 4533:
```
PTT RIG 2 localhost:4533
```

---

## 7. Troubleshooting

| Symptom | Cause | Fix |
|---------|-------|-----|
| rfmpd says "connecting to Direwolf..." | Direwolf not running or wrong port | Check Direwolf status in web UI; verify `KISSPORT=8001` |
| "Permission denied" on sound device | User not in audio group | `sudo usermod -aG audio $USER` then re-login |
| Direwolf fails to start | Wrong ALSA device in config | Run `arecord -l`, update `ADEVICE` in config |
| Port 8080 in use | Another process using port | Kill conflicting process or change API port |
| "Failed to connect to Direwolf" | Direwolf not running | Start Direwolf first, then rfmpd |

---

## 8. Multi-Node Testing

To test RFMP sync between two machines:

1. Install rfmpd on both machines using install.sh
2. Configure different callsigns in `~/.config/rfmpd/config.yaml` (e.g., `N0CALL-1`, `N0CALL-2`)
3. Configure identical Direwolf settings on both (same frequency, baud rate)
4. Start rfmpd on both machines
5. Use the web UI or API to send messages from one node
6. Messages will sync via RFMP over the radio link (AX.25 KISS)

Note: RFMP sync happens over the radio link (KISS/AX.25), not over IP.
Both nodes must be on the same frequency and able to hear each other.

---

## 9. Uninstalling

```bash
# Keep config and data
sudo apt remove rfmpd

# Remove everything including config and data
sudo apt purge rfmpd

# For Alpine
sudo apk del rfmpd
```

To remove all traces including configuration files:
```bash
rm -rf ~/.local/bin/rfmpd ~/.local/bin/rfmp-display ~/.config/rfmpd ~/.local/share/rfmpd ~/direwolf.conf
```

---

## 10. Project Structure

(See the project structure section in the main README for the full directory layout)

---

## 11. License

MIT License