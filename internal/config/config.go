package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ModemConfig holds structured configuration for a modem.
// Both Direwolf and Modem73 use this; modem-specific fields are in sub-structs.
type ModemConfig struct {
	// Common fields
	BinaryPath string // Path to modem binary (empty = auto-discover)
	ExtraArgs  string // Extra CLI args appended verbatim

	// Modem-specific config (only one is non-nil)
	Direwolf *DirewolfModemConfig
	Modem73  *Modem73ModemConfig
}

// DirewolfModemConfig holds Direwolf-specific configuration.
// ModemCommonConfig holds settings common to both Direwolf and Modem73.
// These are exposed in the unified UI and override the modem's config file.
type ModemCommonConfig struct {
	// Audio - ALSA device (e.g., "plughw:1,0")
	AudioDevice string `yaml:"audio_device" json:"audio_device"`

	// PTT Method: "none", "rigctl", "hamlib", "vox"
	PTTMethod    string `yaml:"ptt_method" json:"ptt_method"`
	RigctlHost   string `yaml:"rigctl_host" json:"rigctl_host"`
	RigctlPort   int    `yaml:"rigctl_port" json:"rigctl_port"`
	HamlibModel  string `yaml:"hamlib_model" json:"hamlib_model"`
	HamlibDevice string `yaml:"hamlib_device" json:"hamlib_device"`
	HamlibBaud   int    `yaml:"hamlib_baud" json:"hamlib_baud"`
	VOXFreq      int    `yaml:"vox_freq" json:"vox_freq"`
	VOXLead      int    `yaml:"vox_lead" json:"vox_lead"`
	VOXTail      int    `yaml:"vox_tail" json:"vox_tail"`

	// Modem-specific config file path
	ConfigPath  string `yaml:"config_path" json:"config_path"`
	BinaryPath  string `yaml:"binary_path" json:"binary_path"` // For Modem73 binary override
}

type DirewolfModemConfig struct {
	// Common settings (overrides direwolf.conf)
	Common ModemCommonConfig `yaml:",inline" json:",inline"`
}

// Modem73ModemConfig holds Modem73-specific configuration.
// All fields map 1:1 to CLI args; no raw CLI string needed.
type Modem73ModemConfig struct {
	// Common settings (overrides modem73 config file)
	Common ModemCommonConfig `yaml:",inline" json:",inline"`

	// Connection
	Host        string // KISS TCP host (default 127.0.0.1)
	Port        int    // KISS TCP port (default 8001)
	ControlPort int    // Control port (default 8073)
	LANMode     bool   // Bind 0.0.0.0 instead of 127.0.0.1
	BinaryPath  string // Path to Modem73 binary (optional, defaults to discovery)

	// Decoder (sent via set_config on control port after start)
	ModemType  string // "auto", "ofdm", "robust", "mfsk"
	RobustMode int    // 0 or 1
	MFSKMode   int    // 0, 4, 8, 16, 32
	Modulation string // "bpsk", "qpsk", "8psk", "16qam"
	CodeRate   string // "1/2", "2/3", "3/4", "5/6"

	// RX Decoders
	MFskRx   bool // Enable MFSK RX decoder
	OfdmRx   bool // Enable OFDM RX decoder
	RobustRx bool // Enable ROBUST RX decoder

	// Fragmentation
	Frag bool // Enable packet fragmentation/reassembly

	// Advanced
	Headless   bool   // Run in headless mode
	ExtraArgs  string // Extra CLI args appended verbatim
}

// ModemStatus represents the current status of a modem process.
type ModemStatus struct {
	Running       bool
	PID           int
	Uptime        time.Duration
	RestartCount  int
	LastExitCode  int
	LastExitError string
	StartedAt     time.Time
}

type Config struct {
	Node     NodeConfig     `yaml:"node" json:"node"`
	Network  NetworkConfig  `yaml:"network" json:"network"`
	Protocol ProtocolConfig `yaml:"protocol" json:"protocol"`
	Timing   TimingConfig   `yaml:"timing" json:"timing"`
	Sync     SyncConfig     `yaml:"sync" json:"sync"`
	Storage  StorageConfig  `yaml:"storage" json:"storage"`
	API      APIConfig      `yaml:"api" json:"api"`
	Logging  LoggingConfig  `yaml:"logging" json:"logging"`
	Direwolf DirewolfConfig `yaml:"direwolf" json:"direwolf"`

	LoadedFrom string `yaml:"-" json:"-"`
}

type NodeConfig struct {
	Callsign string `yaml:"callsign" json:"callsign"`
	SSID     int    `yaml:"ssid" json:"ssid"`
}

type NetworkConfig struct {
	DirewolfHost      string `yaml:"direwolf_host" json:"direwolf_host"`
	DirewolfPort      int    `yaml:"direwolf_port" json:"direwolf_port"`
	ReconnectInterval int    `yaml:"reconnect_interval" json:"reconnect_interval"`
	OfflineMode       bool   `yaml:"offline_mode" json:"offline_mode"`
	// ModemType selects which modem rfmpd uses: "direwolf" (default) or "modem73"
	ModemType string `yaml:"modem_type" json:"modem_type,omitempty"`

	// Common modem settings (apply to both Direwolf and Modem73)
	// These override the respective modem's config file
	AudioDevice string `yaml:"audio_device" json:"audio_device,omitempty"`
	PTTMethod   string `yaml:"ptt_method" json:"ptt_method,omitempty"`   // "none", "rigctl", "hamlib", "vox"
	RigctlHost  string `yaml:"rigctl_host" json:"rigctl_host,omitempty"`
	RigctlPort  int    `yaml:"rigctl_port" json:"rigctl_port,omitempty"`
	HamlibModel string `yaml:"hamlib_model" json:"hamlib_model,omitempty"`
	HamlibDevice string `yaml:"hamlib_device" json:"hamlib_device,omitempty"`
	HamlibBaud  int    `yaml:"hamlib_baud" json:"hamlib_baud,omitempty"`
	VOXFreq     int    `yaml:"vox_freq" json:"vox_freq,omitempty"`
	VOXLead     int    `yaml:"vox_lead" json:"vox_lead,omitempty"`
	VOXTail     int    `yaml:"vox_tail" json:"vox_tail,omitempty"`

	// Modem-specific config file paths
	DirewolfConfigPath string `yaml:"direwolf_config_path" json:"direwolf_config_path,omitempty"`
	Modem73ConfigPath  string `yaml:"modem73_config_path" json:"modem73_config_path,omitempty"`

	// Modem73-specific settings (only used when modem_type is "modem73")
	// Connection
	Modem73Host        string `yaml:"modem73_host" json:"modem73_host,omitempty"`
	Modem73Port        int    `yaml:"modem73_port" json:"modem73_port,omitempty"`                 // KISS data port (default 8001)
	Modem73ControlPort int    `yaml:"modem73_control_port" json:"modem73_control_port,omitempty"` // Control port (default 8073)
	Modem73LANMode     bool   `yaml:"modem73_lan_mode" json:"modem73_lan_mode,omitempty"`
	Modem73BinaryPath  string `yaml:"modem73_binary_path" json:"modem73_binary_path,omitempty"`   // Path to the Modem73 binary (optional, defaults to discovery)

	// Decoder (sent via set_config on control port after start)
	Modem73ModemType   string `yaml:"modem73_modem_type" json:"modem73_modem_type,omitempty"`     // "auto", "ofdm", "robust", "mfsk"
	Modem73RobustMode  int    `yaml:"modem73_robust_mode" json:"modem73_robust_mode,omitempty"`   // 0 or 1
	Modem73MFSKMode    int    `yaml:"modem73_mfsk_mode" json:"modem73_mfsk_mode,omitempty"`       // 0, 4, 8, 16, 32
	Modem73Modulation  string `yaml:"modem73_modulation" json:"modem73_modulation,omitempty"`     // "bpsk", "qpsk", "8psk", "16qam"
	Modem73CodeRate    string `yaml:"modem73_code_rate" json:"modem73_code_rate,omitempty"`       // "1/2", "2/3", "3/4", "5/6"

	// RX Decoders
	Modem73MFskRx   bool `yaml:"modem73_mfsk_rx" json:"modem73_mfsk_rx,omitempty"`
	Modem73OfdmRx   bool `yaml:"modem73_ofdm_rx" json:"modem73_ofdm_rx,omitempty"`
	Modem73RobustRx bool `yaml:"modem73_robust_rx" json:"modem73_robust_rx,omitempty"`

	// Fragmentation
	Modem73Frag bool `yaml:"modem73_frag" json:"modem73_frag,omitempty"`

	// Advanced
	Modem73Headless   bool   `yaml:"modem73_headless" json:"modem73_headless,omitempty"`
	Modem73ExtraArgs  string `yaml:"modem73_extra_args" json:"modem73_extra_args,omitempty"`

	// Deprecated: use structured fields above
	Modem73CLIArgs string `yaml:"modem73_cli_args,omitempty" json:"modem73_cli_args,omitempty"`
}

type ProtocolConfig struct {
	FragmentThreshold int    `yaml:"fragment_threshold" json:"fragment_threshold"`
	PayloadEncoding   string `yaml:"payload_encoding" json:"payload_encoding"`
}

type TimingConfig struct {
	BaseDelay float64 `yaml:"base_delay" json:"base_delay"`
	Jitter    float64 `yaml:"jitter" json:"jitter"`
}

type SyncConfig struct {
	SyncInterval int `yaml:"sync_interval" json:"sync_interval"`
	MinInterval  int `yaml:"sync_interval_min" json:"sync_interval_min"`
	MaxInterval  int `yaml:"sync_interval_max" json:"sync_interval_max"`
}

type StorageConfig struct {
	DatabasePath string `yaml:"database_path" json:"database_path"`
}

type APIConfig struct {
	Host        string   `yaml:"host" json:"host"`
	Port        int      `yaml:"port" json:"port"`
	CORSOrigins []string `yaml:"cors_origins" json:"cors_origins"`
}

type LoggingConfig struct {
	Level       string `yaml:"level" json:"level"`
	File        string `yaml:"file" json:"file,omitempty"`
	MaxSize     int    `yaml:"max_size" json:"max_size"`
	BackupCount int    `yaml:"backup_count" json:"backup_count"`
}

type DirewolfConfig struct {
	ConfigPath            string `yaml:"config_path" json:"config_path"`
	RestartOnConfigChange bool   `yaml:"restart_on_config_change" json:"restart_on_config_change"`
}

func DefaultConfig() *Config {
	return &Config{
		Node: NodeConfig{
			Callsign: "N0CALL",
			SSID:     0,
		},
		Network: NetworkConfig{
			DirewolfHost:        "127.0.0.1",
			DirewolfPort:        8001,
			ReconnectInterval:   5,
			OfflineMode:         false,
			ModemType:           "direwolf",
			// Common modem settings
			AudioDevice:         "",
			PTTMethod:           "none",
			RigctlHost:          "localhost",
			RigctlPort:          4532,
			HamlibBaud:          0,
			VOXFreq:             1200,
			VOXLead:             550,
			VOXTail:             500,
			// Config file paths
			DirewolfConfigPath:  "",
			Modem73ConfigPath:   "",
			// Modem73-specific
			Modem73Host:         "127.0.0.1",
			Modem73Port:         8001,
			Modem73ControlPort:  8073,
			Modem73LANMode:      false,
			Modem73ModemType:    "auto",
			Modem73RobustMode:   0,
			Modem73MFSKMode:     0,
			Modem73Headless:     true,
		},
		Protocol: ProtocolConfig{
			FragmentThreshold: 200,
			PayloadEncoding:   "none",
		},
		Timing: TimingConfig{
			BaseDelay: 0.2,
			Jitter:    0.4,
		},
		Sync: SyncConfig{
			SyncInterval: 60,
			MinInterval:  30,
			MaxInterval:  600, // 10 minutes max
		},
		Storage: StorageConfig{
			DatabasePath: "/var/lib/rfmpd/messages.db",
		},
		API: APIConfig{
			Host: "0.0.0.0",
			Port: 8080,
			CORSOrigins: []string{
				"*",
			},
		},
		Logging: LoggingConfig{
			Level:       "INFO",
			MaxSize:     10485760,
			BackupCount: 5,
		},
		Direwolf: DirewolfConfig{
			ConfigPath:            "",
			RestartOnConfigChange: true,
		},
	}
}

// Load loads configuration from the given path. If path is empty, it searches
// default locations: ./config.yaml, ~/.config/rfmpd/config.yaml, /etc/rfmpd/config.yaml.
// If no config file is found, returns defaults.
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, err
		}
		cfg.LoadedFrom = path
	} else {
		searchPaths := []string{
			"config.yaml",
			ExpandPath("~/.config/rfmpd/config.yaml"),
			"/etc/rfmpd/config.yaml",
		}
		for _, p := range searchPaths {
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if err := yaml.Unmarshal(data, cfg); err != nil {
				return nil, err
			}
			cfg.LoadedFrom = p
			break
		}
	}

	cfg.Storage.DatabasePath = ExpandPath(cfg.Storage.DatabasePath)
	cfg.Logging.File = ExpandPath(cfg.Logging.File)

	return cfg, nil
}

// ExpandPath replaces a leading ~ with the user's home directory.
func ExpandPath(p string) string {
	if p == "" {
		return p
	}
	if strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return p
		}
		return filepath.Join(home, p[2:])
	}
	if p == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return p
		}
		return home
	}
	return p
}

func (c *Config) FullCallsign() string {
	if c.Node.SSID == 0 {
		return c.Node.Callsign
	}
	return fmt.Sprintf("%s-%d", c.Node.Callsign, c.Node.SSID)
}

// SaveToFile persists the current configuration to the given path.
func (c *Config) SaveToFile(path string) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		os.MkdirAll(dir, 0755)
	}
	return os.WriteFile(path, data, 0644)
}
