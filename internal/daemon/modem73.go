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
func (m *Modem73Manager) startWithConfig(modemConfig ModemConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process != nil {
		return fmt.Errorf("Modem73 already running")
	}

	if modemConfig.Modem73 == nil {
		return fmt.Errorf("Modem73 config is nil")
	}
	cfg := modemConfig.Modem73

	// Discover binary
	binary, err := DiscoverModem73Binary(cfg.Common.BinaryPath)
	if err != nil {
		return err
	}

	// Resolve config file path
	configPath := cfg.Common.ConfigPath
	if strings.TrimSpace(configPath) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		configPath = filepath.Join(home, ".config", "modem73", "settings")
	}

	// Expand tilde
	configPath = config.ExpandPath(configPath)

	// Apply common config (audio, PTT) to the modem73 config file
	if err := applyCommonConfigToModem73(configPath, &cfg.Common, cfg); err != nil {
		return fmt.Errorf("failed to apply common config: %w", err)
	}

	// Build args: --config <path> --headless --no-mfsk-rx --no-robust-rx --frag
	args := []string{binary, "--config", configPath, "--headless", "--no-mfsk-rx", "--no-robust-rx", "--frag"}
	if !cfg.Headless {
		// headless is already added by default, but keep the flag if explicitly set
	}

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

// applyCommonConfigToModem73 updates the Modem73 config file with common settings.
func applyCommonConfigToModem73(configPath string, common *config.ModemCommonConfig, cfg *Modem73ModemConfig) error {
	// Read existing config (modem73 uses key=value format)
	var lines []string
	data, err := os.ReadFile(configPath)
	if err != nil {
		// Create directory if it doesn't exist
		dir := filepath.Dir(configPath)
		if dir != "" && dir != "." {
			os.MkdirAll(dir, 0755)
		}
		lines = []string{"# Modem73 config (generated by rfmpd)\n"}
	} else {
		lines = strings.Split(string(data), "\n")
	}

	// Helper to update or add a key
	updateKey := func(key, value string) {
		found := false
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, key+"=") {
				lines[i] = key + "=" + value
				found = true
				break
			}
		}
		if !found && value != "" {
			lines = append(lines, key+"="+value)
		}
	}

	// Apply audio device (modem73 uses audio_input and audio_output)
	if common.AudioDevice != "" {
		updateKey("audio_input", common.AudioDevice)
		updateKey("audio_output", common.AudioDevice)
	}

	// Apply PTT settings (modem73 uses ptt_type with numeric values)
	// ptt_type: 0=none, 1=rigctl, 2=vox, 3=com, 4=cm108, 5=hamlib, 6=gpio
	switch common.PTTMethod {
	case "rigctl":
		if common.RigctlHost != "" && common.RigctlPort > 0 {
			updateKey("ptt_type", "1")
			updateKey("rigctl", fmt.Sprintf("%s:%d", common.RigctlHost, common.RigctlPort))
		}
	case "hamlib":
		updateKey("ptt_type", "5")
		if common.HamlibModel != "" {
			updateKey("hamlib_model", common.HamlibModel)
		}
		if common.HamlibDevice != "" {
			updateKey("hamlib_device", common.HamlibDevice)
		}
		if common.HamlibBaud > 0 {
			updateKey("hamlib_baud", fmt.Sprintf("%d", common.HamlibBaud))
		}
	case "vox":
		updateKey("ptt_type", "2")
		if common.VOXFreq > 0 {
			updateKey("vox_tone_freq", fmt.Sprintf("%d", common.VOXFreq))
		}
		if common.VOXLead > 0 {
			updateKey("vox_lead_ms", fmt.Sprintf("%d", common.VOXLead))
		}
		if common.VOXTail > 0 {
			updateKey("vox_tail_ms", fmt.Sprintf("%d", common.VOXTail))
		}
	default:
		// "none" - disable PTT
		updateKey("ptt_type", "0")
	}

	// Apply modem73-specific settings from structured config
	if cfg.Host != "" {
		updateKey("bind", cfg.Host)
	}
	if cfg.Port > 0 {
		updateKey("port", fmt.Sprintf("%d", cfg.Port))
	}
	if cfg.ControlPort > 0 {
		updateKey("control-port", fmt.Sprintf("%d", cfg.ControlPort))
	}
	if cfg.LANMode {
		updateKey("bind", "0.0.0.0")
	}
	if cfg.ModemType != "" && cfg.ModemType != "auto" {
		updateKey("modem", cfg.ModemType)
	}
	if cfg.Modulation != "" {
		updateKey("modulation", cfg.Modulation)
	}
	if cfg.CodeRate != "" {
		updateKey("rate", cfg.CodeRate)
	}
	if cfg.RobustMode != 0 {
		updateKey("robust-mode", fmt.Sprintf("%d", cfg.RobustMode))
	}
	if cfg.MFSKMode != 0 {
		updateKey("mfsk-mode", fmt.Sprintf("%d", cfg.MFSKMode))
	}

	// RX Decoders
	if cfg.MFskRx {
		updateKey("mfsk-rx", "true")
	} else {
		updateKey("no-mfsk-rx", "true")
	}
	if cfg.OfdmRx {
		updateKey("ofdm-rx", "true")
	} else {
		updateKey("no-ofdm-rx", "true")
	}
	if cfg.RobustRx {
		updateKey("robust-rx", "true")
	} else {
		updateKey("no-robust-rx", "true")
	}

	// Fragmentation
	if cfg.Frag {
		updateKey("frag", "true")
	} else {
		updateKey("no-frag", "true")
	}

	// Advanced
	if cfg.Headless {
		updateKey("headless", "true")
	}

	// Extra args are passed via CLI, not config file
	// They're handled in Start() if needed

	// Write back
	newContent := strings.Join(lines, "\n")
	return os.WriteFile(configPath, []byte(newContent), 0644)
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

// ReadConfig returns the contents of the current Modem73 config file.
func (m *Modem73Manager) ReadConfig() (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(home, ".config", "modem73", "settings")

	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}

	return path, string(data), nil
}

// WriteConfig writes content to the Modem73 config file.
func (m *Modem73Manager) WriteConfig(path, content string) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		os.MkdirAll(dir, 0755)
	}
	return os.WriteFile(path, []byte(content), 0644)
}

// Compile-time interface check
var _ ModemManager = (*Modem73Manager)(nil)