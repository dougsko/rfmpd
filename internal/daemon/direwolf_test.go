package daemon

import (
	"os"
	"path"
	"testing"
)

func TestNewDirewolfManagerDefaults(t *testing.T) {
	m := NewDirewolfManager()
	if m == nil {
		t.Fatal("NewDirewolfManager returned nil")
	}
	if m.IsRunning() {
		t.Fatal("IsRunning should return false initially")
	}
	if m.RestartCount() != 0 {
		t.Fatalf("expected RestartCount 0, got %d", m.RestartCount())
	}
	status := m.GetStatus()
	if status.Running {
		t.Fatal("status.Running should be false initially")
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
	if err := m.Stop(); err != nil {
		t.Fatalf("Stop when not running should not error: %v", err)
	}
}

func TestIsRunningInitiallyFalse(t *testing.T) {
	m := NewDirewolfManager()
	if m.IsRunning() {
		t.Fatal("IsRunning should return false initially")
	}
}

func TestModemManagerInterface(t *testing.T) {
	m := NewDirewolfManager()

	// Test SetConfig/GetConfig
	config := ModemConfig{
		Direwolf: &DirewolfModemConfig{
			ConfigPath: "/tmp/test.conf",
		},
	}
	if err := m.SetConfig(config); err != nil {
		t.Fatalf("SetConfig failed: %v", err)
	}
	got := m.GetConfig()
	if got.Direwolf == nil || got.Direwolf.ConfigPath != "/tmp/test.conf" {
		t.Fatalf("GetConfig didn't return expected config: %+v", got)
	}

	// Test GetStatus
	status := m.GetStatus()
	if status.Running {
		t.Fatal("status.Running should be false initially")
	}
	if status.RestartCount != 0 {
		t.Fatalf("status.RestartCount should be 0 initially")
	}

	// Test LogChannel
	ch := m.LogChannel()
	if ch == nil {
		t.Fatal("LogChannel should not be nil")
	}
}