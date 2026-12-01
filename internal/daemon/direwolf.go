package daemon

import (
	"bufio"
	"fmt"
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
}

// NewDirewolfManager creates a new DirewolfManager.
func NewDirewolfManager() *DirewolfManager {
	return &DirewolfManager{
		logChannel: make(chan string, 1024),
	}
}

// DiscoverConfigFile finds the Direwolf config file in standard locations.
func DiscoverConfigFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	candidates := []string{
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

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Basic validation: line should not contain null bytes or control chars
		for _, r := range line {
			if r < 32 && r != '\t' {
				return fmt.Errorf("invalid character at line %d", lineNum)
			}
		}
	}

	return scanner.Err()
}

// StartDirewolf starts Direwolf with the given config file.
// stdout/stderr are redirected to a log file in the user's home directory.
func (m *DirewolfManager) StartDirewolf(configPath string) (*os.Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process != nil {
		return nil, fmt.Errorf("Direwolf already running")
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

	// Use an os.Pipe: the child writes to pw; the parent reads pr, writes
	// each line to the persistent log file, and pushes it to the log
	// channel for SSE streaming. This keeps the child's stdout/stderr fds
	// valid (closing them early kills direwolf) while still persisting logs.
	pr, pw, err := os.Pipe()
	if err != nil {
		f.Close()
		return nil, err
	}

	cmd := exec.Command("direwolf", "-t", "0", "-c", configPath)
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		pw.Close()
		pr.Close()
		f.Close()
		return nil, err
	}

	// Parent no longer needs its copy of the write end; the child has its own.
	pw.Close()

	m.cmd = cmd
	m.process = cmd.Process

	// Start goroutine to tee pipe output to the log file and log channel.
	go m.pumpLogs(pr, f)

	return m.process, nil
}

func (m *DirewolfManager) pumpLogs(pr *os.File, f *os.File) {
	defer pr.Close()

	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		// Write to persistent log file (append)
		if _, err := f.WriteString(line + "\n"); err != nil {
			// In production this would be logged elsewhere
		}
		// Push to channel for SSE streaming
		select {
		case m.logChannel <- line:
		case <-time.After(50 * time.Millisecond):
			continue
		default:
			// Channel full, drop oldest line to keep up
			select {
			case <-m.logChannel:
			}
			m.logChannel <- line
		}
	}

	if err := scanner.Err(); err != nil {
		m.logChannel <- fmt.Sprintf("ERROR: scanner error: %v", err)
	}
}

// StopDirewolf stops the running Direwolf process.
func (m *DirewolfManager) StopDirewolf() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.process == nil {
		m.cmd = nil
		return nil
	}

	if err := m.process.Signal(os.Interrupt); err != nil {
		// Try kill if interrupt doesn't work
		m.process.Kill()
	}

	// Wait for process to exit
	err := m.cmd.Wait()
	m.cmd = nil
	m.process = nil

	if m.logFile != nil {
		m.logFile.Close()
		m.logFile = nil
	}

	return err
}

// RestartDirewolf stops and starts Direwolf with the given config.
func (m *DirewolfManager) RestartDirewolf(configPath string) error {
	if err := m.StopDirewolf(); err != nil {
		return err
	}

	time.Sleep(500 * time.Millisecond)

	_, err := m.StartDirewolf(configPath)
	return err
}

// IsRunning returns true if Direwolf is currently running.
func (m *DirewolfManager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.process != nil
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
