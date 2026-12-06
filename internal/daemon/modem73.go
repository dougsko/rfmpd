package daemon

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
)

// Modem73Manager manages the Modem73 process lifecycle.
type Modem73Manager struct {
	mu                   sync.Mutex
	cmd                  *exec.Cmd
	process              *os.Process
	logFile              *os.File
	logFilePath          string
	logChannel           chan string
	doneChan             chan struct{}
	logPipe              *io.PipeWriter
	restartCount         int
	lastExitCode         int
	lastExitCodeObtained bool
	startedAt            time.Time
	config               ModemConfig
}

// NewModem73Manager creates a new Modem73Manager with default settings.
func NewModem73Manager() *Modem73Manager {
	return &Modem73Manager{
		logChannel: make(chan string, 1024),
		doneChan:   make(chan struct{}),
	}
}

// DiscoverModem73Binary finds the Modem73 binary in standard locations.
// If explicitPath is non-empty, it is used directly (after expansion).
// RFMPD_MODEM73_BINARY_PATH environment variable can be used as an alternative
// to the config file for specifying the binary path.
// Supports both 'modem73' and 'modem73-{arch}' naming.
func DiscoverModem73Binary(explicitPath string) (string, error) {
	if explicitPath != "" {
		expanded := config.ExpandPath(explicitPath)
		if info, err := os.Stat(expanded); err == nil && !info.IsDir() {
			return expanded, nil
		}
		return "", fmt.Errorf("modem73 binary not found at configured path %q", expanded)
	}

	// Check environment variable for binary path (overrides defaults but not config)
	if binaryPath := os.Getenv("RFMPD_MODEM73_BINARY_PATH"); binaryPath != "" {
		expanded := config.ExpandPath(binaryPath)
		if info, err := os.Stat(expanded); err == nil && !info.IsDir() {
			return expanded, nil
		}
		return "", fmt.Errorf("modem73 binary not found at env path %q", binaryPath)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	// Support both 'modem73' and 'modem73-{arch}' naming
	arches := []string{"arm64", "amd64", "armv7", ""}
	var candidates []string
	for _, arch := range arches {
		suffix := ""
		if arch != "" {
			suffix = "-" + arch
		}
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "modem73"+suffix),
			filepath.Join(home, "bin", "modem73"+suffix),
			filepath.Join(home, "modem73"+suffix),
			filepath.Join(".", "modem73"+suffix),
		)
	}

	// Add system-wide paths
	candidates = append(candidates,
		"/usr/local/bin/modem73",
		"/usr/local/bin/modem73-arm64",
		"/usr/local/bin/modem73-amd64",
		"/usr/local/bin/modem73-armv7",
		"/usr/bin/modem73",
	)

	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}

	return "", fmt.Errorf("no Modem73 binary found in standard locations; " +
		"install it from https://github.com/dougsko/modem73-image or set network.modem73_binary_path")
}

// SetConfig sets the modem configuration.
func (m *Modem73Manager) SetConfig(config ModemConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = config
	return nil
}

// GetConfig returns the current modem configuration.
func (m *Modem73Manager) GetConfig() ModemConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config
}

// IsRunning returns true if Modem73 is currently running.
func (m *Modem73Manager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.process != nil && m.cmd != nil && m.cmd.ProcessState == nil
}

// RestartCount returns how many times Modem73 has been restarted.
func (m *Modem73Manager) RestartCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restartCount
}

// LastExitCode returns the last exit code and whether it has been obtained.
func (m *Modem73Manager) LastExitCode() (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastExitCode, m.lastExitCodeObtained
}

// GetStatus returns the current modem status.
func (m *Modem73Manager) GetStatus() ModemStatus {
	m.mu.Lock()
	defer m.mu.Unlock()

	status := ModemStatus{
		Running:       m.process != nil && m.cmd != nil && m.cmd.ProcessState == nil,
		RestartCount:  m.restartCount,
		LastExitCode:  m.lastExitCode,
		LastExitError: "",
	}
	if status.Running && m.process != nil {
		status.PID = m.process.Pid
	}
	if !m.startedAt.IsZero() {
		status.StartedAt = m.startedAt
		status.Uptime = time.Since(m.startedAt)
	}
	return status
}

// LogChannel returns the channel for log streaming.
func (m *Modem73Manager) LogChannel() <-chan string {
	return m.logChannel
}

// Start starts the Modem73 process using the configured config.
func (m *Modem73Manager) Start() error {
	m.mu.Lock()
	if m.process != nil {
		m.mu.Unlock()
		return fmt.Errorf("Modem73 already running")
	}
	config := m.config
	m.mu.Unlock()

	return m.startWithConfig(config)
}

// startWithConfig is the internal start method using structured config.
func (m *Modem73Manager) startWithConfig(config ModemConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process != nil {
		return fmt.Errorf("Modem73 already running")
	}

	if config.Modem73 == nil {
		return fmt.Errorf("Modem73 config is nil")
	}
	cfg := config.Modem73

	// Discover binary (or use the explicit path if configured)
	binary, err := DiscoverModem73Binary(cfg.BinaryPath)
	if err != nil {
		return err
	}

	// Build CLI args from structured config
	args := m.buildCLIArgs(binary, cfg)

	// Set up log file
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	logDir := filepath.Join(home, ".local", "share", "rfmpd")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return err
	}
	m.logFilePath = filepath.Join(logDir, "modem73.log")
	f, err := os.OpenFile(m.logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	m.logFile = f

	// Use an io.Pipe so Modem73's stdout/stderr streams to both the log
	// file and the SSE log channel in real time.
	pr, pw := io.Pipe()

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		f.Close()
		pw.Close()
		return err
	}

	m.logPipe = pw
	m.cmd = cmd
	m.process = cmd.Process
	m.doneChan = make(chan struct{})
	m.startedAt = time.Now()
	m.restartCount = 0

	// Wait for process
	go m.waitForProcess()

	// Stream pipe output to log file and SSE channel
	go func() {
		defer pr.Close()
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if _, werr := f.WriteString(line + "\n"); werr != nil {
				m.logChannel <- fmt.Sprintf("ERROR: log write error: %v", werr)
				break
			}
			select {
			case m.logChannel <- line:
			default:
				select {
				case <-m.logChannel:
				}
				m.logChannel <- line
			}
		}
		if err := scanner.Err(); err != nil {
			m.logChannel <- fmt.Sprintf("ERROR: scanner error: %v", err)
		}
	}()

	return nil
}

// buildCLIArgs constructs the Modem73 CLI arguments from structured config.
func (m *Modem73Manager) buildCLIArgs(binary string, cfg *Modem73ModemConfig) []string {
	var parts []string

	// Callsign is set via control port after connect, not CLI
	// We need it from the daemon config - for now use placeholder
	// The daemon will set callsign via control port

	// KISS port
	port := cfg.Port
	if port <= 0 {
		port = 8001
	}
	parts = append(parts, fmt.Sprintf("--port %d", port))

	// Control port
	controlPort := cfg.ControlPort
	if controlPort <= 0 {
		controlPort = 8073
	}
	parts = append(parts, fmt.Sprintf("--control-port %d", controlPort))

	// LAN mode
	if cfg.LANMode {
		parts = append(parts, "--bind 0.0.0.0")
	}

	// Audio device
	if cfg.AudioDevice != "" {
		parts = append(parts, fmt.Sprintf("--device %s", cfg.AudioDevice))
	}

	// PTT method
	switch cfg.PTTMethod {
	case "rigctl":
		host := cfg.RigctlHost
		if host == "" {
			host = "localhost"
		}
		port := cfg.RigctlPort
		if port <= 0 {
			port = 4532
		}
		parts = append(parts, fmt.Sprintf("--rigctl %s:%d", host, port))
	case "hamlib":
		if cfg.HamlibModel != "" {
			parts = append(parts, fmt.Sprintf("--ptt hamlib --hamlib-model %s", cfg.HamlibModel))
		}
		if cfg.HamlibDevice != "" {
			parts = append(parts, fmt.Sprintf("--hamlib-device %s", cfg.HamlibDevice))
		}
		if cfg.HamlibBaud > 0 {
			parts = append(parts, fmt.Sprintf("--hamlib-baud %d", cfg.HamlibBaud))
		}
	case "vox":
		parts = append(parts, "--ptt vox")
	// "none" = no PTT args
	}

	// Decoder settings (also sent via set_config on control port)
	if cfg.ModemType != "" && cfg.ModemType != "auto" {
		parts = append(parts, fmt.Sprintf("--decoder %s", cfg.ModemType))
	}
	if cfg.RobustMode != 0 {
		parts = append(parts, fmt.Sprintf("--robust-mode %d", cfg.RobustMode))
	}
	if cfg.MFSKMode > 0 {
		parts = append(parts, fmt.Sprintf("--mfsk-mode %d", cfg.MFSKMode))
	}
	if cfg.Modulation != "" {
		parts = append(parts, fmt.Sprintf("--modulation %s", cfg.Modulation))
	}
	if cfg.CodeRate != "" {
		parts = append(parts, fmt.Sprintf("--code-rate %s", cfg.CodeRate))
	}

	// Advanced
	if cfg.Headless {
		parts = append(parts, "--headless")
	}
	if cfg.ExtraArgs != "" {
		parts = append(parts, cfg.ExtraArgs)
	}

	fullArgs := append([]string{binary}, parts...)
	return fullArgs
}

// waitForProcess waits for the process to exit and handles cleanup.
// No auto-restart - rfmpd owns the lifecycle.
func (m *Modem73Manager) waitForProcess() {
	defer close(m.doneChan)

	err := m.cmd.Wait()

	m.mu.Lock()
	m.lastExitCode = m.cmd.ProcessState.ExitCode()
	m.lastExitCodeObtained = true
	m.mu.Unlock()

	if m.logFile != nil {
		m.logFile.Close()
		m.logFile = nil
	}

	if m.logPipe != nil {
		closePipeRef := m.logPipe
		m.logPipe = nil
		if closePipeRef != nil {
			closePipeRef.Close()
		}
	}

	m.mu.Lock()
	m.cmd = nil
	m.process = nil
	m.mu.Unlock()

	if err != nil {
		m.logChannel <- fmt.Sprintf("Modem73 exited with error: %v", err)
	} else {
		m.logChannel <- fmt.Sprintf("Modem73 exited (exit code: %d)", m.lastExitCode)
	}
	// No auto-restart - rfmpd owns the lifecycle
}

// Stop stops the running Modem73 process.
func (m *Modem73Manager) Stop() error {
	m.mu.Lock()
	if m.process == nil {
		m.mu.Unlock()
		return nil
	}

	if err := m.process.Signal(os.Interrupt); err != nil {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	select {
	case <-m.doneChan:
		return nil
	case <-time.After(5 * time.Second):
		m.mu.Lock()
		if m.process != nil {
			m.process.Kill()
		}
		m.mu.Unlock()
		<-m.doneChan
		return nil
	}
}

// Restart stops and starts Modem73 with the current config.
func (m *Modem73Manager) Restart() error {
	if err := m.Stop(); err != nil {
		return err
	}

	// Give the process time to fully exit and cleanup
	time.Sleep(500 * time.Millisecond)

	// Reset state for fresh start
	m.mu.Lock()
	m.process = nil
	m.cmd = nil
	m.logPipe = nil
	m.lastExitCode = 0
	m.lastExitCodeObtained = false
	m.restartCount = 0
	m.mu.Unlock()

	return m.Start()
}

// parseCLIArgs splits a command-line string into arguments, respecting quotes.
// Kept for backward compatibility but no longer used for Modem73.
func parseCLIArgs(s string) []string {
	var args []string
	var current strings.Builder
	inQuotes := false
	for _, r := range s {
		switch r {
		case '"':
			inQuotes = !inQuotes
		case ' ', '\t':
			if inQuotes {
				current.WriteRune(r)
			} else if current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(r)
		}
	}
	if current.Len() > 0 {
		args = append(args, current.String())
	}
	return args
}

// Compile-time interface check
var _ ModemManager = (*Modem73Manager)(nil)