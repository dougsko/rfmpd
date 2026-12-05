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
	restartPolicy        RestartPolicy
	restartCount         int
	restartDelay         time.Duration
	restartBackoff       float64
	restartDelayMax      time.Duration
	lastExitCode         int
	lastExitCodeObtained bool
	cliArgs              string
	binaryPath           string
}

// NewModem73Manager creates a new Modem73Manager with default settings.
func NewModem73Manager() *Modem73Manager {
	return &Modem73Manager{
		logChannel:      make(chan string, 1024),
		doneChan:        make(chan struct{}),
		restartPolicy:   RestartNever,
		restartDelay:    defaultRestartDelay,
		restartBackoff:  defaultRestartBackoff,
		restartDelayMax: defaultRestartDelayMax,
	}
}

// DiscoverModem73Binary finds the Modem73 binary in standard locations.
// If explicitPath is non-empty, it is used directly (after expansion).
// RFMPD_MODEM73_BINARY_PATH environment variable can be used as an alternative
// to the config file for specifying the binary path.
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

	candidates := []string{
		filepath.Join(home, "bin", "modem73-arm64"),
		filepath.Join(home, "bin", "modem73-amd64"),
		filepath.Join(home, "modem73-arm64"),
		filepath.Join(home, "modem73-amd64"),
		filepath.Join(home, "bin", "modem73"),
		filepath.Join(home, "modem73"),
		filepath.Join(".", "modem73-arm64"),
		filepath.Join(".", "modem73-amd64"),
		filepath.Join(".", "modem73"),
	}

	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}

	return "", fmt.Errorf("no Modem73 binary found in standard locations; " +
		"install it from https://github.com/dougsko/modem73-image or set network.modem73_binary_path")
}

// SetRestartPolicy sets the restart policy for Modem73.
func (m *Modem73Manager) SetRestartPolicy(policy RestartPolicy, delay time.Duration, backoff float64, maxDelay time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.restartPolicy = policy
	m.restartDelay = delay
	m.restartBackoff = backoff
	m.restartDelayMax = maxDelay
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

// LogChannel returns the channel for log streaming.
func (m *Modem73Manager) LogChannel() <-chan string {
	return m.logChannel
}

// SetCLIArgs sets the command-line arguments for Modem73.
func (m *Modem73Manager) SetCLIArgs(args string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cliArgs = args
}

// SetBinaryPath sets an explicit path to the Modem73 binary. When empty,
// the binary is discovered in standard locations.
func (m *Modem73Manager) SetBinaryPath(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.binaryPath = path
}

// StartModem73 starts Modem73 with the configured CLI args.
func (m *Modem73Manager) StartModem73() (*os.Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process != nil {
		return nil, fmt.Errorf("Modem73 already running")
	}

	cliArgs := m.cliArgs
	binaryPath := m.binaryPath

	// Discover binary (or use the explicit path if configured)
	binary, err := DiscoverModem73Binary(binaryPath)
	if err != nil {
		return nil, err
	}

	// Parse CLI args into []string
	args := parseCLIArgs(cliArgs)
	fullArgs := append([]string{binary}, args...)

	// Set up log file
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	logDir := filepath.Join(home, ".local", "share", "rfmpd")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return nil, err
	}
	m.logFilePath = filepath.Join(logDir, "modem73.log")
	f, err := os.OpenFile(m.logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}
	m.logFile = f

	// Use an io.Pipe so Modem73's stdout/stderr streams to both the log
	// file and the SSE log channel in real time.
	pr, pw := io.Pipe()

	cmd := exec.Command(fullArgs[0], fullArgs[1:]...)
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		f.Close()
		pw.Close()
		return nil, err
	}

	m.logPipe = pw
	m.cmd = cmd
	m.process = cmd.Process
	m.doneChan = make(chan struct{})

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

	return m.process, nil
}

// waitForProcess waits for the process to exit and handles cleanup/restart.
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

	go m.handleAutoRestart()
}

// handleAutoRestart optionally restarts Modem73 based on policy.
func (m *Modem73Manager) handleAutoRestart() {
	m.mu.Lock()
	policy := m.restartPolicy
	count := m.restartCount
	m.mu.Unlock()

	switch policy {
	case RestartNever:
		return
	case RestartAlways:
		count++
	case RestartOnFail:
		if m.lastExitCode != 0 || !m.lastExitCodeObtained {
			count++
		} else {
			return
		}
	}

	m.mu.Lock()
	restartCount := m.restartCount + 1
	delay := m.restartDelay
	backoff := m.restartBackoff
	maxDelay := m.restartDelayMax
	m.mu.Unlock()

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
				delay = next
			}
			break
		}
		delay = next
	}

	select {
	case <-time.After(delay):
	case <-m.doneChan:
		return
	}

	m.mu.Lock()
	m.restartCount = restartCount
	m.mu.Unlock()

	m.logChannel <- fmt.Sprintf("Restarting Modem73 after %v (policy: %s, count: %d)", delay, policy, restartCount)

	// Actual restart would be triggered by caller
}

// StopModem73 stops the running Modem73 process.
func (m *Modem73Manager) StopModem73() error {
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
	case <-time.After(defaultStopTimeout):
		m.mu.Lock()
		if m.process != nil {
			m.process.Kill()
		}
		m.mu.Unlock()
		<-m.doneChan
		return nil
	}
}

// parseCLIArgs splits a command-line string into arguments, respecting quotes.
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
