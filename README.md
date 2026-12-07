# RFMP Daemon (rfmpd) - README

## Overview

RFMP Daemon is a radio frequency management platform that handles RFMP protocol and Modem73 KISS connection management. This architecture allows for:

- **Modem Connection**: rfmpd connects to Modem73 via KISS TCP
- **Web UI Management**: Edit configs, control Modem73, and view status through a web interface
- **Direct Binary Installation**: No containers, no packages - just a single binary
- **Cross-Platform**: Supports amd64, arm64, and armv7 architectures

## Quick Start

### Installation (User-Local)

```bash
curl -fsSL https://raw.githubusercontent.com/dougsko/rfmpd/main/install.sh | bash
```

### Configuration

1. **rfmpd config**: `~/.config/rfmpd/config.yaml`
   - Node settings (callsign, SSID)
   - Network settings (kiss_host, kiss_port)
   - API settings (port 8080)

2. **Modem73 config**: `~/direwolf.conf` (or other locations)
   - Radio device (Audio device)
   - Callsign (Callsign)
   - PTT configuration
   - FX25TX settings

### Usage

1. Start rfmpd:
   ```bash
   systemctl --user start rfmpd
   ```
   
2. Access web UI: `http://localhost:8080`
   - Settings → Modem to manage Modem73
   - Logs tab to view live status

## Architecture

- **rfmpd**: Main daemon process (user/system service)
- **Modem73**: KISS-compatible modem software (separate process)
- **Web UI**: React frontend communicating via REST API and SSE
- **Protocol**: RFMP over AX.25 radio via KISS

## Features

- **Modem Configuration**: Modem73 settings via web UI
- **KISS Connection**: Connect to Modem73 via TCP KISS
- **Status Monitoring**: Real-time modem status
- **Multi-Node**: Each node operates independently but can exchange messages
- **Cross-Platform**: Works on x86_64, arm64, armv7

## Supported Platforms

- **Architectures**: linux/amd64, linux/arm64, linux/armv7
- **OS**: Linux (tested on Fedora, Debian/Ubuntu)

## Troubleshooting

- **Port 8080 in use**: `pkill -f rfmpd; systemctl --user restart rfmpd`
- **Direwolf not connecting**: Check `direwolf.conf` Audio device setting
- **Audio issues**: Run `arecord -l` to verify audio device
- **Modem73 config errors**: Check for invalid characters or missing directives# Trigger workflow
