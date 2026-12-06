package daemon

import (
	"github.com/dougsko/rfmpd/internal/config"
)

// Use config package types
type ModemConfig = config.ModemConfig
type DirewolfModemConfig = config.DirewolfModemConfig
type Modem73ModemConfig = config.Modem73ModemConfig
type ModemStatus = config.ModemStatus

// ModemManager is the interface that all modem managers must implement.
// This allows the daemon to manage any modem (Direwolf, Modem73, future)
// through a single unified API.
type ModemManager interface {
	// Lifecycle
	Start() error
	Stop() error
	Restart() error
	IsRunning() bool

	// Configuration
	SetConfig(config ModemConfig) error
	GetConfig() ModemConfig

	// Status & Logs
	GetStatus() ModemStatus
	LogChannel() <-chan string

	// Process info
	RestartCount() int
	LastExitCode() (int, bool)
}