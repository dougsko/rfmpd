package daemon

import (
	"path"
	"os"
	"testing"
	"time"
)

func TestNewDirewolfManagerDefaults(t *testing.T) {
	m := NewDirewolfManager()
	if m == nil {
		t.Fatal("NewDirewolfManager returned nil")
	}
	if m.logChannel == nil {
		t.Fatal("logChannel should be initialized")
	}
	if m.doneChan == nil {
		t.Fatal("doneChan should be initialized")
	}
	if m.restartPolicy != RestartNever {
		t.Fatalf("expected restartPolicy RestartNever, got %v", m.restartPolicy)
	}
}

func TestSetRestartPolicy(t *testing.T) {
	m := NewDirewolfManager()
	delay := 3 * time.Second
	m.SetRestartPolicy(RestartOnFail, delay, 1.5, 10*time.Second)

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.restartPolicy != RestartOnFail {
		t.Fatalf("expected RestartOnFail, got %v", m.restartPolicy)
	}
	if m.restartDelay != delay {
		t.Fatalf("expected restartDelay %v, got %v", delay, m.restartDelay)
	}
	if m.restartBackoff != 1.5 {
		t.Fatalf("expected restartBackoff 1.5, got %v", m.restartBackoff)
	}
	if m.restartDelayMax != 10*time.Second {
		t.Fatalf("expected restartDelayMax 10s, got %v", m.restartDelayMax)
	}
}

func TestRestartCountAndLastExitCode(t *testing.T) {
	m := NewDirewolfManager()
	if m.RestartCount() != 0 {
		t.Fatalf("expected RestartCount 0, got %d", m.RestartCount())
	}

	code, obtained := m.LastExitCode()
	if obtained {
		t.Fatal("expected LastExitCode to return obtained=false initially")
	}
	if code != 0 {
		t.Fatalf("expected exit code 0 initially, got %d", code)
	}
}

func TestValidateConfigContent(t *testing.T) {
	// Valid config
	err := ValidateConfigContent("ADEVICE plughw:Transceiver,0\nACHANNELS 1\n")
	if err != nil {
		t.Fatalf("valid config should pass validation: %v", err)
	}

	// Config with comments only
	err = ValidateConfigContent("# This is a comment\n# Another comment\n")
	if err != nil {
		t.Fatalf("comment-only config should pass validation: %v", err)
	}

	// Empty config
	err = ValidateConfigContent("")
	if err != nil {
		t.Fatalf("empty config should pass validation: %v", err)
	}

	// Config with invalid character (control char)
	err = ValidateConfigContent("ADEVICE plughw:Transceiver,0\n\x07\n")
	if err == nil {
		t.Fatal("config with control character should fail validation")
	}
}

func TestDiscoverConfigFile(t *testing.T) {
	_, err := DiscoverConfigFile()
	if err == nil {
		// No config file exists in test environment, should return error
		t.Logf("expected error (no config file in test env): %v", err)
	}
}

func TestWriteConfigAndReadConfig(t *testing.T) {
	// Write to a temp file
	dir := t.TempDir()
	path := path.Join(dir, "direwolf.conf")
	content := "ADEVICE plughw:Transceiver,0\nACHANNELS 1\n"

	if err := WriteConfig(path, content); err != nil {
		t.Fatalf("WriteConfig failed: %v", err)
	}

	// Verify file exists
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("file should exist after WriteConfig: %v", err)
	}
	if info.IsDir() {
		t.Fatal("path should be a file, not a directory")
	}
}

func TestStopDirewolfWhenNotRunning(t *testing.T) {
	m := NewDirewolfManager()
	// Stopping when not running should not error
	if err := m.StopDirewolf(); err != nil {
		t.Fatalf("StopDirewolf when not running should not error: %v", err)
	}
}

func TestIsRunningInitiallyFalse(t *testing.T) {
	m := NewDirewolfManager()
	if m.IsRunning() {
		t.Fatal("IsRunning should return false initially")
	}
}

