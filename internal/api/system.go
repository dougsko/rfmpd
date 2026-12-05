package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/dougsko/rfmpd/internal/network"
)

// systemAudioDevice represents a discovered audio device.
type systemAudioDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// systemSerialPort represents a discovered serial port.
type systemSerialPort struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// systemRigModel represents a discovered Hamlib rig model.
type systemRigModel struct {
	Model int    `json:"model"`
	Name  string `json:"name"`
	Mfg   string `json:"mfg"`
}

// handleSystemAudioDevices returns available audio devices.
func (s *Server) handleSystemAudioDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	out, err := exec.Command("arecord", "-l").CombinedOutput()
	if err != nil {
		// arecord not available (e.g. no ALSA). Return an empty list so the
		// frontend can still render without crashing.
		writeJSON(w, 200, map[string]interface{}{
			"devices": []systemAudioDevice{},
		})
		return
	}

	devices := parseArecordOutput(string(out))
	writeJSON(w, 200, map[string]interface{}{
		"devices": devices,
	})
}

// parseArecordOutput parses `arecord -l` output and extracts device IDs.
func parseArecordOutput(output string) []systemAudioDevice {
	var devices []systemAudioDevice
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, "card ") {
			continue
		}
		var card, device = -1, -1
		for _, field := range strings.Fields(line) {
			if strings.HasPrefix(field, "card") {
				rest := strings.TrimPrefix(field, "card")
				if idx := strings.Index(rest, ":"); idx >= 0 {
					if v, ok := atoi(rest[:idx]); ok {
						card = v
					}
				}
			}
			if strings.HasPrefix(field, "device") {
				rest := strings.TrimPrefix(field, "device")
				if idx := strings.Index(rest, ":"); idx >= 0 {
					if v, ok := atoi(rest[:idx]); ok {
						device = v
					}
				}
			}
		}
		if card >= 0 && device >= 0 {
			id := fmt.Sprintf("plughw:%d,%d", card, device)
			devices = append(devices, systemAudioDevice{ID: id, Name: strings.TrimSpace(line)})
		}
	}
	return devices
}

// handleSystemSerialPorts returns available serial ports.
func (s *Server) handleSystemSerialPorts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	writeJSON(w, 200, map[string]interface{}{
		"ports": scanSerialPorts(),
	})
}

func scanSerialPorts() []systemSerialPort {
	var ports []systemSerialPort
	entries, err := os.ReadDir("/dev")
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "ttyUSB") || strings.HasPrefix(name, "ttyACM") || strings.HasPrefix(name, "ttyS") {
			ports = append(ports, systemSerialPort{ID: name, Name: name})
		}
	}
	return ports
}

// handleSystemRigModels returns supported Hamlib rig models.
func (s *Server) handleSystemRigModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	out, err := exec.Command("rigctl", "-l").CombinedOutput()
	if err != nil {
		// rigctl not available (e.g. not installed). Return empty list gracefully.
		writeJSON(w, 200, map[string]interface{}{
			"models": []systemRigModel{},
		})
		return
	}

	models := parseRigctlModels(string(out))
	writeJSON(w, 200, map[string]interface{}{
		"models": models,
	})
}

func parseRigctlModels(output string) []systemRigModel {
	var models []systemRigModel
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 1 {
			continue
		}
		model, ok := atoi(fields[0])
		if !ok || model <= 0 {
			continue
		}
		name := ""
		mfg := ""
		if len(fields) >= 2 {
			name = fields[1]
		}
		if len(fields) >= 3 {
			mfg = fields[2]
		}
		models = append(models, systemRigModel{Model: model, Name: name, Mfg: mfg})
	}
	return models
}

// handleSystemRigProbe checks if a rigctld is reachable on common ports.
func (s *Server) handleSystemRigProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	result := map[string]interface{}{
		"reachable": false,
		"ports":     []int{},
	}
	for _, port := range []int{4532, 4533} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("localhost", itoa(port)), 500*time.Millisecond)
		if err == nil {
			conn.Close()
			result["reachable"] = true
			result["ports"] = append(result["ports"].([]int), port)
		}
	}
	writeJSON(w, 200, result)
}

// handleSystemModem73Status returns Modem73 connection status.
func (s *Server) handleSystemModem73Status(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	// Get status from daemon
	connected, _ := s.daemon.Modem73Status()

	// Return status information
	writeJSON(w, 200, map[string]interface{}{
		"kiss_port":         s.daemon.GetFullConfig().Network.Modem73Port,
		"control_port":      s.daemon.GetFullConfig().Network.Modem73ControlPort,
		"kiss_connected":    false,
		"control_connected": connected,
	})
}

// handleSystemModem73Config returns Modem73 configuration info.
func (s *Server) handleSystemModem73Config(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	// Return config information
	writeJSON(w, 200, map[string]interface{}{
		"control_port": s.daemon.GetFullConfig().Network.Modem73ControlPort,
	})
}

// handleSystemModem73Control sends a command to Modem73 via the control port.
func (s *Server) handleSystemModem73Control(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	// Parse command from body
	var cmdJSON map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&cmdJSON); err != nil {
		writeJSON(w, 400, map[string]string{"detail": "invalid request body"})
		return
	}

	var cmd network.Modem73ControlCommand
	if cmdJSON["cmd"] != nil {
		cmd.Cmd = cmdJSON["cmd"].(string)
	} else if cmdJSON["command"] != nil {
		cmd.Cmd = cmdJSON["command"].(string)
	}

	// Pass through all set_config fields so frontend can configure decoders
	if v, ok := cmdJSON["modem_type"]; ok {
		switch val := v.(type) {
		case float64:
			cmd.ModemType = int(val)
		case string:
			cmd.ModemType = 0 // fallthrough - handled as string by modem73
			_ = val
		}
	}
	if v, ok := cmdJSON["robust_mode"]; ok {
		switch val := v.(type) {
		case float64:
			cmd.RobustMode = int(val)
		}
	}
	if v, ok := cmdJSON["mfsk_mode"]; ok {
		switch val := v.(type) {
		case float64:
			cmd.MFSKMode = int(val)
		}
	}
	if v, ok := cmdJSON["modulation"]; ok {
		switch val := v.(type) {
		case string:
			cmd.Modulation = val
		}
	}
	if v, ok := cmdJSON["code_rate"]; ok {
		switch val := v.(type) {
		case string:
			cmd.CodeRate = val
		}
	}

	connConnected, connPort := s.daemon.Modem73Status()
	if !connConnected {
		writeJSON(w, 400, map[string]string{"detail": "control port not connected"})
		return
	}

	if err := s.daemon.SendModem73Command(cmd); err != nil {
		writeJSON(w, 500, map[string]string{"detail": "failed to send control command: " + err.Error()})
		return
	}

	writeJSON(w, 200, map[string]interface{}{
		"status":       "sent",
		"control_port": connPort,
		"command":      cmd.Cmd,
	})
}

func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var s []byte
	for n > 0 {
		s = append([]byte{byte('0' + n%10)}, s...)
		n /= 10
	}
	return string(s)
}
