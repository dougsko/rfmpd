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

type DirewolfManager struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	process     *os.Process
	logFile     *os.File
	logFilePath string
	logChannel  chan string
	doneChan    chan struct{}
	logPipe     *io.PipeWriter
}

// NewDirewolfManager creates a new DirewolfManager.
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
// Unlike ValidateConfig which reads from a file, this validates the raw content.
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

// StartDirewolf starts Direwolf with the given config file.
// Uses Go's exec.Command for process management with stdout/stderr to log file.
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

	// Close our copy of the write end. The child still holds its inherited
	// copy, so when the child exits the reader will see EOF.
	// NOTE: Do NOT close pw here - the child needs it open. Close it in waitForProcess.
	// pw.Close()  // REMOVED - this causes SIGPIPE in child

	m.cmd = cmd
	m.process = cmd.Process
	m.logPipe = pw // store to close during StopDirewolf
	m.doneChan = make(chan struct{})

	// Start goroutine to wait for process and handle cleanup (Go's built-in Wait)
	go m.waitForProcess()

	// Stream pipe output to the log file and SSE channel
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
// Wait() reaps the child process, preventing zombies.
func (m *DirewolfManager) waitForProcess() {
	defer close(m.doneChan)

	err := m.cmd.Wait()

	// Close log file when process exits
	if m.logFile != nil {
		m.logFile.Close()
		m.logFile = nil
	}

	// Close pipe write end when process exits naturally
	if m.logPipe != nil {
		m.logPipe.Close()
		m.logPipe = nil
	}

	m.mu.Lock()
	m.cmd = nil
	m.process = nil
	m.mu.Unlock()

	if err != nil {
		m.logChannel <- fmt.Sprintf("Direwolf exited with error: %v", err)
	} else {
		m.logChannel <- "Direwolf exited"
	}
}

// StopDirewolf stops the running Direwolf process using Go's signal handling.
func (m *DirewolfManager) StopDirewolf() error {
	m.mu.Lock()
	if m.process == nil {
		m.mu.Unlock()
		return nil
	}

	// Close the pipe write end to signal EOF to the reader goroutine
	if m.logPipe != nil {
		m.logPipe.Close()
		m.logPipe = nil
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
	case <-time.After(5 * time.Second):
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

	// Give the process time to fully exit
	time.Sleep(500 * time.Millisecond)

	_, err := m.StartDirewolf(configPath)
	return err
}

// IsRunning returns true if Direwolf is currently running.
func (m *DirewolfManager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.process != nil && m.cmd != nil && m.cmd.ProcessState == nil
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


