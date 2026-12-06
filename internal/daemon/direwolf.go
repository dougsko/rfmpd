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

const (
	// defaultStopTimeout bounds waiting for graceful shutdown.
	defaultStopTimeout = 5 * time.Second
	// defaultRestartDelay is the delay before auto-restarting Direwolf.
	defaultRestartDelay = 2 * time.Second
	// defaultRestartBackoff multiplies restart delay after each restart.
	defaultRestartBackoff = 2
	// defaultRestartDelayMax caps the restart delay.
	defaultRestartDelayMax = 30 * time.Second
)

// DirewolfManager manages the Direwolf process lifecycle.
type DirewolfManager struct {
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

// NewDirewolfManager creates a new DirewolfManager with default settings.
func NewDirewolfManager() *DirewolfManager {
	return &DirewolfManager{
		logChannel: make(chan string, 1024),
		doneChan:   make(chan struct{}),
	}
}

// DiscoverConfigFile finds the Direwolf config file in standard locations.
func DiscoverConfigFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	candidates := []string{
		filepath.Join(home, "direwolf-7300.conf"),
		filepath.Join(home, "direwolf.conf"),
		filepath.Join(home, ".config", "direwolf.conf"),
		filepath.Join(home, "config", "direwolf.conf"),
		filepath.Join(home, "config", "direwolf", "direwolf.conf"),
		filepath.Join(".", "direwolf.conf"),
	}

	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}

	return "", fmt.Errorf("no Direwolf config file found")
}

// ValidateConfig performs basic syntax validation on a Direwolf config file.
func ValidateConfig(configPath string) error {
	f, err := os.Open(configPath)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		for _, r := range line {
			if r < 32 && r != '\t' {
				return fmt.Errorf("invalid character at line %d", lineNum)
			}
		}
	}

	return scanner.Err()
}

// ValidateConfigContent validates Direwolf config content as a string.
func ValidateConfigContent(content string) error {
	scanner := bufio.NewScanner(strings.NewReader(content))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		for _, r := range line {
			if r < 32 && r != '\t' {
				return fmt.Errorf("invalid character at line %d", lineNum)
			}
		}
	}

	return scanner.Err()
}

// SetConfig sets the modem configuration.
func (m *DirewolfManager) SetConfig(config ModemConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = config
	return nil
}

// GetConfig returns the current modem configuration.
func (m *DirewolfManager) GetConfig() ModemConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.config
}

// IsRunning returns true if Direwolf is currently running.
func (m *DirewolfManager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.process != nil && m.cmd != nil && m.cmd.ProcessState == nil
}

// RestartCount returns how many times Direwolf has been restarted.
func (m *DirewolfManager) RestartCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restartCount
}

// LastExitCode returns the last exit code and whether it has been obtained.
func (m *DirewolfManager) LastExitCode() (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastExitCode, m.lastExitCodeObtained
}

// GetStatus returns the current modem status.
func (m *DirewolfManager) GetStatus() ModemStatus {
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
func (m *DirewolfManager) LogChannel() <-chan string {
	return m.logChannel
}

// Start starts the Direwolf process using the configured config.
func (m *DirewolfManager) Start() error {
	m.mu.Lock()
	if m.process != nil {
		m.mu.Unlock()
		return fmt.Errorf("Direwolf already running")
	}
	config := m.config
	m.mu.Unlock()

	var configPath string
	if config.Direwolf != nil {
		configPath = config.Direwolf.Common.ConfigPath
	}

	return m.startWithConfig(configPath)
}

// startWithConfig is the internal start method with config path.
func (m *DirewolfManager) startWithConfig(configPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process != nil {
		return fmt.Errorf("Direwolf already running")
	}

	// Resolve config path: fall back to discovered default if empty
	if strings.TrimSpace(configPath) == "" {
		var err error
		configPath, err = DiscoverConfigFile()
		if err != nil {
			return fmt.Errorf("no Direwolf config file found: %w", err)
		}
	}

	// Apply common config (audio, PTT) to the config file
	if m.config.Direwolf != nil {
		common := m.config.Direwolf.Common
		configPath = common.ConfigPath
		if err := applyCommonConfigToDirewolf(configPath, &common); err != nil {
			return fmt.Errorf("failed to apply common config: %w", err)
		}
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
	m.logFilePath = filepath.Join(logDir, "direwolf.log")
	f, err := os.OpenFile(m.logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return err
	}
	m.logFile = f

	// Use an io.Pipe so Direwolf's stdout/stderr streams to both the log
	// file and the SSE log channel in real time.
	pr, pw := io.Pipe()

	cmd := exec.Command("direwolf", "-t", "0", "-c", configPath)
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		f.Close()
		pw.Close()
		return err
	}

	// Store the pipe writer. The child still holds its inherited copy,
	// so when the child exits the reader will see EOF.
	// CRITICAL: Do NOT close pw here - the child needs it open during
	// the entire process lifecycle. Close it in waitForProcess.
	m.logPipe = pw

	m.cmd = cmd
	m.process = cmd.Process
	m.doneChan = make(chan struct{})
	m.startedAt = time.Now()
	m.restartCount = 0

	// Start goroutine to wait for process and handle cleanup.
	// Wait() reaps the child process, preventing zombies.
	go m.waitForProcess()

	// Stream pipe output to the log file and SSE channel.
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

// waitForProcess waits for the process to exit using Go's built-in Wait().
// After the process exits, it handles pipe cleanup. No auto-restart (rfmpd owns lifecycle).
func (m *DirewolfManager) waitForProcess() {
	defer close(m.doneChan)

	// Wait for the process to exit
	err := m.cmd.Wait()

	// Obtain exit code after Wait reaps the process
	m.mu.Lock()
	m.lastExitCode = m.cmd.ProcessState.ExitCode()
	m.lastExitCodeObtained = true
	m.mu.Unlock()

	// Close log file when process exits
	if m.logFile != nil {
		m.logFile.Close()
		m.logFile = nil
	}

	// Close pipe write end when process exits naturally.
	// This signals the output reader goroutine that the child has exited.
	if m.logPipe != nil {
		closePipeRef := m.logPipe
		m.logPipe = nil
		if closePipeRef != nil {
			closePipeRef.Close()
		}
	}

	m.mu.Lock()
	// Reset cmd/process after cleanup
	m.cmd = nil
	m.process = nil
	m.mu.Unlock()

	// Log exit status
	if err != nil {
		m.logChannel <- fmt.Sprintf("Direwolf exited with error: %v", err)
	} else {
		m.logChannel <- fmt.Sprintf("Direwolf exited (exit code: %d)", m.lastExitCode)
	}
	// No auto-restart - rfmpd owns the lifecycle
}

// Stop stops the running Direwolf process.
func (m *DirewolfManager) Stop() error {
	m.mu.Lock()
	if m.process == nil {
		m.mu.Unlock()
		return nil
	}

	// Send SIGINT for graceful shutdown
	if err := m.process.Signal(os.Interrupt); err != nil {
		// Process may have already exited
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	// Wait for process to finish (with timeout)
	select {
	case <-m.doneChan:
		return nil
	case <-time.After(defaultStopTimeout):
		// Force kill if graceful shutdown doesn't work
		m.mu.Lock()
		if m.process != nil {
			m.process.Kill()
		}
		m.mu.Unlock()
		<-m.doneChan
		return nil
	}
}

// Restart stops and starts Direwolf with the current config.
func (m *DirewolfManager) Restart() error {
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

// ReadConfig returns the contents of the current Direwolf config file.
func ReadConfig() (string, string, error) {
	path, err := DiscoverConfigFile()
	if err != nil {
		return "", "", err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}

	return path, string(data), nil
}

// WriteConfig writes content to the Direwolf config file.
func WriteConfig(path, content string) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		os.MkdirAll(dir, 0755)
	}
	return os.WriteFile(path, []byte(content), 0644)
}

// Compile-time interface check
// applyCommonConfigToDirewolf updates the Direwolf config file with common settings.
func applyCommonConfigToDirewolf(configPath string, common *config.ModemCommonConfig) error {
	// Read existing config
	data, err := os.ReadFile(configPath)
	if err != nil {
		// If file doesn't exist, create with defaults
		data = []byte("# Direwolf config (generated by rfmpd)\n")
	}

	content := string(data)
	lines := strings.Split(content, "\n")

	// Helper to update or add a key
	updateKey := func(key, value string) {
		found := false
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, key+" ") || strings.HasPrefix(trimmed, key+"\t") {
				lines[i] = key + " " + value
				found = true
				break
			}
		}
		if !found && value != "" {
			lines = append(lines, key+" "+value)
		}
	}

	// Apply audio device
	if common.AudioDevice != "" {
		updateKey("ADEVICE", common.AudioDevice)
	}

	// Apply PTT settings
	switch common.PTTMethod {
	case "rigctl":
		if common.RigctlHost != "" && common.RigctlPort > 0 {
			updateKey("PTT", fmt.Sprintf("RIGCTL {%s:%d}", common.RigctlHost, common.RigctlPort))
		}
	case "hamlib":
		if common.HamlibModel != "" {
			device := common.HamlibDevice
			if device == "" {
				device = "/dev/ttyUSB0"
			}
			baud := common.HamlibBaud
			if baud > 0 {
				updateKey("PTT", fmt.Sprintf("HAMLIB {%s} %s %d", common.HamlibModel, device, baud))
			} else {
				updateKey("PTT", fmt.Sprintf("HAMLIB {%s} %s", common.HamlibModel, device))
			}
		}
	case "vox":
		updateKey("PTT", "VOX")
		// VOX parameters could be added here if needed
	default:
		// "none" - remove PTT line
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "PTT ") {
				lines[i] = "# " + line + " (disabled by rfmpd)"
			}
		}
	}

	// Write back
	newContent := strings.Join(lines, "\n")
	return os.WriteFile(configPath, []byte(newContent), 0644)
}

var _ ModemManager = (*DirewolfManager)(nil)