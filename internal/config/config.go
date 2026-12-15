package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Node     NodeConfig     `yaml:"node" json:"node"`
	Network  NetworkConfig  `yaml:"network" json:"network"`
	Protocol ProtocolConfig `yaml:"protocol" json:"protocol"`
	Timing   TimingConfig   `yaml:"timing" json:"timing"`
	Sync     SyncConfig     `yaml:"sync" json:"sync"`
	Storage  StorageConfig  `yaml:"storage" json:"storage"`
	API      APIConfig      `yaml:"api" json:"api"`
	Logging  LoggingConfig  `yaml:"logging" json:"logging"`
	Daemon   DaemonConfig   `yaml:"daemon" json:"daemon"`

	LoadedFrom string `yaml:"-" json:"-"`
}

type NodeConfig struct {
	Callsign string `yaml:"callsign" json:"callsign"`
	SSID     int    `yaml:"ssid" json:"ssid"`
}

type NetworkConfig struct {
	KISSHost          string `yaml:"kiss_host" json:"kiss_host"`
	KISSPort          int    `yaml:"kiss_port" json:"kiss_port"`
	ReconnectInterval int    `yaml:"reconnect_interval" json:"reconnect_interval"`
	OfflineMode       bool   `yaml:"offline_mode" json:"offline_mode"`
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
	SyncInterval     int `yaml:"sync_interval" json:"sync_interval"`
	MaxInterval      int `yaml:"sync_interval_max" json:"sync_interval_max"`
	FullSyncInterval int `yaml:"full_sync_interval" json:"full_sync_interval"`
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
	MaxSize     int    `yaml:"max_size" json:"max_size"` // in bytes
	BackupCount int    `yaml:"backup_count" json:"backup_count"`
}

// MaxSizeBytes returns the max log file size in bytes.
func (c *LoggingConfig) MaxSizeBytes() int64 {
	return int64(c.MaxSize)
}

type DaemonConfig struct {
	PushRetryBase      time.Duration `yaml:"-" default:"2m"`
	PushRetryMax       time.Duration `yaml:"-" default:"15m"`
	PushCheckInterval  time.Duration `yaml:"-" default:"60s"`
	MaxPushPerRound    int           `yaml:"-" default:"3"`
	BacklogPushDelay   time.Duration `yaml:"-" default:"15s"`
	BacklogPushSpacing time.Duration `yaml:"-" default:"30s"`
	LiveMessageJitter  time.Duration `yaml:"-" default:"10s"`
	RebroadcastJitter  time.Duration `yaml:"-" default:"20s"`
	ChannelGuardTime   time.Duration `yaml:"-" default:"9s"`
	MaxDeferTime       time.Duration `yaml:"-" default:"30s"`
	TxFrameTime        time.Duration `yaml:"-" default:"7s"`
	StartupJitter      time.Duration `yaml:"-" default:"30s"`
	StaleNodeWindow    time.Duration `yaml:"-" default:"6h"`
	DefaultFilterSize  int           `yaml:"-" default:"1024"`
	EmptyFilterSize    int           `yaml:"-" default:"16"`
}

func (c *DaemonConfig) SetDefaults() {
	if c.PushRetryBase == 0 {
		c.PushRetryBase = 2 * time.Minute
	}
	if c.PushRetryMax == 0 {
		c.PushRetryMax = 15 * time.Minute
	}
	if c.PushCheckInterval == 0 {
		c.PushCheckInterval = 60 * time.Second
	}
	if c.MaxPushPerRound == 0 {
		c.MaxPushPerRound = 3
	}
	if c.BacklogPushDelay == 0 {
		c.BacklogPushDelay = 15 * time.Second
	}
	if c.BacklogPushSpacing == 0 {
		c.BacklogPushSpacing = 30 * time.Second
	}
	if c.LiveMessageJitter == 0 {
		c.LiveMessageJitter = 10 * time.Second
	}
	if c.RebroadcastJitter == 0 {
		c.RebroadcastJitter = 20 * time.Second
	}
	if c.ChannelGuardTime == 0 {
		c.ChannelGuardTime = 9 * time.Second
	}
	if c.MaxDeferTime == 0 {
		c.MaxDeferTime = 30 * time.Second
	}
	if c.TxFrameTime == 0 {
		c.TxFrameTime = 7 * time.Second
	}
	if c.StartupJitter == 0 {
		c.StartupJitter = 30 * time.Second
	}
	if c.StaleNodeWindow == 0 {
		c.StaleNodeWindow = 6 * time.Hour
	}
	if c.DefaultFilterSize == 0 {
		c.DefaultFilterSize = 1024
	}
	if c.EmptyFilterSize == 0 {
		c.EmptyFilterSize = 16
	}
}

func DefaultConfig() *Config {
	return &Config{
		Node: NodeConfig{
			Callsign: "N0CALL",
			SSID:     0,
		},
		Network: NetworkConfig{
			KISSHost:          "127.0.0.1",
			KISSPort:          8001,
			ReconnectInterval: 5,
			OfflineMode:       false,
		},
		Protocol: ProtocolConfig{
			FragmentThreshold: 800,
			PayloadEncoding:   "randomxor",
		},
		Timing: TimingConfig{
			BaseDelay: 0.2,
			Jitter:    0.4,
		},
		Sync: SyncConfig{
			SyncInterval: 60,
			MaxInterval:  120, // 2 minutes max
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
			MaxSize:     10485760, // 10 MB
			BackupCount: 5,
		},
		Daemon: DaemonConfig{},
	}
}

// Load loads configuration from the given path. If path is empty, it searches
// default locations: ./config.yaml, ~/.config/rfmpd/config.yaml, /etc/rfmpd/config.yaml.
// If no config file is found, returns defaults.
func Load(path string) (*Config, error) {
	return LoadWithSearchPaths(path, true)
}

// LoadWithSearchPaths loads configuration with optional search path behavior.
// If searchPaths is false and path is empty, returns defaults without searching.
func LoadWithSearchPaths(path string, searchPaths bool) (*Config, error) {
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
	} else if searchPaths {
		paths := []string{
			"config.yaml",
			ExpandPath("~/.config/rfmpd/config.yaml"),
			"/etc/rfmpd/config.yaml",
		}
		for _, p := range paths {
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
