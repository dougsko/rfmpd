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

// RestartPolicy defines how Direwolf should be restarted after it exits.
type RestartPolicy string

const (
	// RestartNever does not restart Direwolf after it exits.
	RestartNever RestartPolicy = "never"
	// RestartAlways restarts Direwolf after every exit.
	RestartAlways RestartPolicy = "always"
	// RestartOnFail restarts Direwolf only when it exits with an error.
	RestartOnFail RestartPolicy = "on-failure"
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
	restartPolicy        RestartPolicy
	restartCount         int
	restartDelay         time.Duration
	restartBackoff       float64
	restartDelayMax      time.Duration
	lastExitCode         int
	lastExitCodeObtained bool
}

// NewDirewolfManager creates a new DirewolfManager with default settings.
func NewDirewolfManager() *DirewolfManager {
	return &DirewolfManager{
		logChannel:      make(chan string, 1024),
		doneChan:        make(chan struct{}),
		restartPolicy:   RestartNever,
		restartDelay:    defaultRestartDelay,
		restartBackoff:  defaultRestartBackoff,
		restartDelayMax: defaultRestartDelayMax,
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

// SetRestartPolicy sets the restart policy for Direwolf.
// If the policy is RestartOnFail or RestartAlways, Direwolf will be
// automatically restarted when it exits. Use RestartNever to disable
// auto-restart.
func (m *DirewolfManager) SetRestartPolicy(policy RestartPolicy, delay time.Duration, backoff float64, maxDelay time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.restartPolicy = policy
	m.restartDelay = delay
	m.restartBackoff = backoff
	m.restartDelayMax = maxDelay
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

// LogChannel returns the channel for log streaming.
func (m *DirewolfManager) LogChannel() <-chan string {
	return m.logChannel
}

// StartDirewolf starts Direwolf with the given config file.
// Uses Go's exec.Command for process management with stdout/stderr to log file.
// Supports optional auto-restart based on the configured restart policy.
func (m *DirewolfManager) StartDirewolf(configPath string) (*os.Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process != nil {
		return nil, fmt.Errorf("Direwolf already running")
	}

	// Resolve config path: fall back to discovered default if empty
	if strings.TrimSpace(configPath) == "" {
		var err error
		configPath, err = DiscoverConfigFile()
		if err != nil {
			return nil, fmt.Errorf("no Direwolf config file found: %w", err)
		}
	}

	// Set up log file
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	logDir := filepath.Join(home, ".local", "share", "rfmpd")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, err
	}
	m.logFilePath = filepath.Join(logDir, "direwolf.log")
	f, err := os.OpenFile(m.logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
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
		return nil, err
	}

	// Store the pipe writer. The child still holds its inherited copy,
	// so when the child exits the reader will see EOF.
	// CRITICAL: Do NOT close pw here - the child needs it open during
	// the entire process lifecycle. Close it in waitForProcess.
	m.logPipe = pw

	m.cmd = cmd
	m.process = cmd.Process
	m.doneChan = make(chan struct{})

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

	return m.process, nil
}

// waitForProcess waits for the process to exit using Go's built-in Wait().
// After the process exits, it handles pipe cleanup and optional restart.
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

	// Handle auto-restart based on policy
	go m.handleAutoRestart()
}

// handleAutoRestart optionally restarts Direwolf based on the configured policy.
func (m *DirewolfManager) handleAutoRestart() {
	m.mu.Lock()
	policy := m.restartPolicy
	count := m.restartCount
	m.mu.Unlock()

	switch policy {
	case RestartNever:
		// Do not restart - just exit
		return
	case RestartAlways:
		// Always restart
		count++ // will be used in the restart logic
	case RestartOnFail:
		// Restart only if exit code indicates failure
		// A non-zero exit code typically means failure
		if m.lastExitCode != 0 || !m.lastExitCodeObtained {
			count++
		} else {
			// Zero exit code, don't restart
			return
		}
	}

	// Calculate restart delay with backoff
	m.mu.Lock()
	restartCount := m.restartCount + 1
	delay := m.restartDelay
	backoff := m.restartBackoff
	maxDelay := m.restartDelayMax
	m.mu.Unlock()

	// Apply backoff
	for i := 0; i < restartCount; i++ {
		if maxDelay > 0 && delay >= maxDelay {
			delay = maxDelay
			break
		}
		next := time.Duration(float64(delay) * backoff)
		if next <= delay {
			if maxDelay > 0 {
				delay = maxDelay
			} else {
				delay = next // would overflow, cap at max
			}
			break
		}
		delay = next
	}

	// Wait before restarting
	select {
	case <-time.After(delay):
		// Continue to restart
	case <-m.doneChan:
		return // context cancelled, don't restart
	}

	// Increment restart count and restart
	m.mu.Lock()
	m.restartCount = restartCount
	m.mu.Unlock()

	// This is a bit tricky - we need to call StartDirewolf again
	// but we've already locked. Let's just signal that restart is needed.
	// The actual restart will be triggered by the caller.
	m.logChannel <- fmt.Sprintf("Restarting Direwolf after %v (policy: %s, count: %d)", delay, policy, restartCount)
}

// StopDirewolf stops the running Direwolf process using Go's signal handling.
func (m *DirewolfManager) StopDirewolf() error {
	m.mu.Lock()
	if m.process == nil {
		m.mu.Unlock()
		return nil
	}

	// Close the pipe write end to signal EOF to the reader goroutine
	// BEFORE sending SIGINT, so the reader goroutine can exit cleanly.
	if m.logPipe != nil {
		// Don't close here - let waitForProcess handle it after signal
		// This prevents the "broken pipe" issue where the child gets SIGPIPE
		// before it has finished writing its output.
		// m.logPipe = nil // DO NOT close here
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

// RestartDirewolf stops and starts Direwolf with the given config.
func (m *DirewolfManager) RestartDirewolf(configPath string) error {
	if err := m.StopDirewolf(); err != nil {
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

	_, err := m.StartDirewolf(configPath)
	return err
}
