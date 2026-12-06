package api

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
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

// ============ UNIFIED MODEM ENDPOINTS ============

// handleModemStatus returns the current modem status.
func (s *Server) handleModemStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	status := s.daemon.ModemStatus()
	writeJSON(w, 200, status)
}

// handleModemConfig returns the current modem configuration.
func (s *Server) handleModemConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	config, err := s.daemon.ModemConfig()
	if err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}
	writeJSON(w, 200, config)
}

// handleModemStart starts the modem process.
func (s *Server) handleModemStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	if err := s.daemon.ModemStart(); err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "started"})
}

// handleModemStop stops the modem process.
func (s *Server) handleModemStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	if err := s.daemon.ModemStop(); err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "stopped"})
}

// handleModemRestart restarts the modem process.
func (s *Server) handleModemRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}
	if err := s.daemon.ModemRestart(); err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "restarted"})
}

// handleModemLogs returns the SSE log stream for the modem.
func (s *Server) handleModemLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	logChan := s.daemon.ModemLogChannel()
	if logChan == nil {
		writeJSON(w, 503, map[string]string{"detail": "modem logs not available"})
		return
	}

	// SSE setup
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"detail": "streaming not supported"})
		return
	}

	// Send initial connected event
	fmt.Fprintf(w, "event: connected\ndata: {}\n\n")
	flusher.Flush()

	clientGone := r.Context().Done()
	for {
		select {
		case <-clientGone:
			return
		case line, ok := <-logChan:
			if !ok {
				return
			}
			// Escape newlines for SSE
			escaped := strings.ReplaceAll(line, "\n", "\\n")
			fmt.Fprintf(w, "event: log\ndata: {\"line\": %q}\n\n", escaped)
			flusher.Flush()
		}
	}
}
