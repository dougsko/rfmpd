# RFMP Daemon (rfmpd) - README

## Overview

RFMP Daemon is a radio frequency management platform that separates RFMP protocol handling from Direwolf configuration management. This architecture allows for:

- **Process Isolation**: rfmpd manages Direwolf as a separate host process
- **Web UI Management**: Edit configs, control processes, and view logs through a web interface
- **Direct Binary Installation**: No containers, no packages - just a single binary
- **Cross-Platform**: Supports amd64, arm64, and armv7 architectures

## Quick Start

### Installation (User-Local)

```bash
curl -fsSL https://raw.githubusercontent.com/dougsko/rfmpd/feature/direwolf-management/install.sh | bash
```

### Configuration

1. **rfmpd config**: `~/.config/rfmpd/config.yaml`
   - Node settings (callsign, SSID)
   - Network settings (direwolf_host, port)
   - API settings (port 8080)

2. **Direwolf config**: `~/direwolf.conf` (or other locations)
   - Radio device (ADEVICE)
   - Callsign (MYCALL)
   - PTT configuration
   - FX25TX settings

### Usage

1. Start rfmpd:
   ```bash
   systemctl --user start rfmpd
   ```
   
2. Access web UI: `http://localhost:8080`
   - Settings → Direwolf to manage process
   - Logs tab to view live logs (SSE)

## Architecture

- **rfmpd**: Main daemon process (user/system service)
- **Direwolf**: Separate process managed by rfmpd
- **Web UI**: React frontend communicating via REST API and SSE
- **Protocol**: RFMP over AX.25 radio

## Features

- **Config Validation**: Prevents invalid config syntax
- **Process Management**: Start/stop/restart Direwolf
- **Log Streaming**: Real-time log tailing via browser
- **Multi-Node**: Each node operates independently but can exchange messages
- **Cross-Platform**: Works on x86_64, arm64, armv7

## Supported Platforms

- **Architectures**: linux/amd64, linux/arm64, linux/armv7
- **OS**: Linux (tested on Fedora, Debian/Ubuntu)

## Troubleshooting

- **Port 8080 in use**: `pkill -f rfmpd; systemctl --user restart rfmpd`
- **Direwolf not connecting**: Check `direwolf.conf` ADEVICE setting
- **Audio issues**: Run `arecord -l` to verify audio device
- **Direwolf config errors**: Check for invalid characters or missing directives# Trigger workflow
