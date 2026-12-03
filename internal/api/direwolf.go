package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// handleDirewolfStatus returns the current Direwolf process status.
func (s *Server) handleDirewolfStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	status := s.daemon.DirewolfStatus()
	writeJSON(w, 200, status)
}

// handleDirewolfConfig handles GET (read) and PUT (write) for the Direwolf
// config file.
func (s *Server) handleDirewolfConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		path, content, err := s.daemon.DirewolfConfig()
		if err != nil {
			writeJSON(w, 500, map[string]string{"detail": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]interface{}{
			"path":    path,
			"content": content,
		})
	case "PUT":
		var req struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 422, map[string]string{"detail": "invalid request"})
			return
		}

		// Validate the new config
		if err := s.daemon.DirewolfValidateConfigContent(req.Content); err != nil {
			writeJSON(w, 422, map[string]string{"detail": "validation failed: " + err.Error()})
			return
		}

		// Write the config
		// Get the discovered path and write
		path, _, _ := s.daemon.DirewolfConfig()
		if err := s.daemon.DirewolfWriteConfig(path, req.Content); err != nil {
			// Fallback: write to a temp location or error
			writeJSON(w, 500, map[string]string{"detail": "config write failed: " + err.Error()})
			return
		}

		writeJSON(w, 200, map[string]interface{}{
			"status": "saved",
		})
	default:
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
	}
}

// handleDirewolfStart starts the Direwolf process.
func (s *Server) handleDirewolfStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	var req struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 422, map[string]string{"detail": "invalid request"})
		return
	}

	if err := s.daemon.DirewolfStart(req.ConfigPath); err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}

	writeJSON(w, 200, map[string]interface{}{"status": "started"})
}

// handleDirewolfStop stops the Direwolf process.
func (s *Server) handleDirewolfStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	if err := s.daemon.DirewolfStop(); err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}

	writeJSON(w, 200, map[string]interface{}{"status": "stopped"})
}

// handleDirewolfRestart restarts the Direwolf process.
func (s *Server) handleDirewolfRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	var req struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 422, map[string]string{"detail": "invalid request"})
		return
	}

	if err := s.daemon.DirewolfRestart(req.ConfigPath); err != nil {
		writeJSON(w, 500, map[string]string{"detail": err.Error()})
		return
	}

	writeJSON(w, 200, map[string]interface{}{"status": "restarted"})
}

// handleDirewolfLogs streams Direwolf logs via Server-Sent Events.
func (s *Server) handleDirewolfLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]string{"detail": "method not allowed"})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"detail": "streaming not supported"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	logChan := s.daemon.DirewolfLogChannel()

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-logChan:
			fmt.Fprintf(w, "data: %s\n\n", line)
			flusher.Flush()
		case <-ticker.C:
			// Keep-alive ping
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
