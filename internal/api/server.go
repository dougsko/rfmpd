package api

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/network"
	"github.com/gorilla/websocket"
)

type Server struct {
	mux         *http.ServeMux
	daemon      DaemonInterface
	logger      *slog.Logger
	upgrader    websocket.Upgrader
	wsClients   []*websocket.Conn
	wsMu        sync.Mutex
	corsOrigins []string
	webFS       fs.FS
	Version     string
}

type DaemonInterface interface {
	SendMessage(channel, body string, replyTo *string, author *string) (map[string]interface{}, error)
	GetStats() (map[string]interface{}, error)
	GetConfig() (string, int, string)
	GetFullConfig() *config.Config
	SaveConfig(cfg *config.Config) error
	SetCallsign(callsign string, ssid int) error
	SetPayloadEncoding(name string) error
	GetDB() interface{}
	IsConnected() bool
	// Direwolf management
	DirewolfStatus() map[string]interface{}
	DirewolfConfig() (string, string, error)
	DirewolfStart(configPath string) error
	DirewolfStop() error
	DirewolfRestart(configPath string) error
	DirewolfLogChannel() <-chan string
	DirewolfValidateConfig(configPath string) error
	DirewolfValidateConfigContent(content string) error
	DirewolfWriteConfig(configPath string, content string) error
	// Update management
	GetLatestRelease() *ReleaseInfo
	UpdateToLatestRelease() error
	// Modem73 management
	Modem73Status() (bool, int)                                                                      // Returns if control connection is established and control port number
	SendModem73Command(cmd network.Modem73ControlCommand) error                                      // Sends a control command to Modem73
	Modem73ControlRequest(cmd *network.Modem73ControlCommand, timeout time.Duration) ([]byte, error) // Sends a control command and returns the raw JSON response
}

// ReleaseInfo holds info about a GitHub release.
type ReleaseInfo struct {
	Version     string `json:"tag_name"`
	Name        string `json:"name"`
	Body        string `json:"body"`
	DownloadURL string `json:"browser_download_url"`
	PublishedAt string `json:"published_at"`
}

type DatabaseInterface interface {
	GetMessageForAPI(id string) (map[string]interface{}, error)
	GetRecentMessagesForAPI(limit int, channel, fromNode *string, before string) ([]map[string]interface{}, error)
	GetMessageCount() (int, error)
	GetActiveNodes(sinceSec int64) ([]map[string]interface{}, error)
	GetChannels() ([]map[string]interface{}, error)
	CreateChannel(name string) error
	DeleteChannel(name string) error
}

func NewServer(daemon DaemonInterface, corsOrigins []string, webFS fs.FS, logger *slog.Logger, version string) *Server {
	s := &Server{
		mux:         http.NewServeMux(),
		daemon:      daemon,
		logger:      logger,
		corsOrigins: corsOrigins,
		webFS:       webFS,
		Version:     version,
	}
	s.upgrader = websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			// Allow same-host connections (embedded UI served by this daemon)
			if r.Header.Get("Host") != "" && origin == "http://"+r.Host {
				return true
			}
			for _, o := range s.corsOrigins {
				if o == "*" || o == origin {
					return true
				}
			}
			return false
		},
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.corsMiddleware(s.mux)
}

func (s *Server) BroadcastMessage(data map[string]interface{}) {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()

	msg := map[string]interface{}{
		"type": "message",
		"data": data,
	}

	var disconnected []int
	for i, conn := range s.wsClients {
		if err := conn.WriteJSON(msg); err != nil {
			disconnected = append(disconnected, i)
		}
	}

	for i := len(disconnected) - 1; i >= 0; i-- {
		idx := disconnected[i]
		s.wsClients[idx].Close()
		s.wsClients = append(s.wsClients[:idx], s.wsClients[idx+1:]...)
	}
}

func (s *Server) registerRoutes() {
	// Static web UI
	staticFS, _ := fs.Sub(s.webFS, "static")

	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			data, _ := fs.ReadFile(s.webFS, "index.html")
			w.Header().Set("Content-Type", "text/html")
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	})
	s.mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))
	s.mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(s.webFS, "static/images/favicon.svg")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Write(data)
	})

	// API routes
	s.mux.HandleFunc("/health", s.handleHealth)
	s.mux.HandleFunc("/messages", s.handleMessages)
	s.mux.HandleFunc("/messages/", s.handleMessageByID)
	s.mux.HandleFunc("/nodes", s.handleNodes)
	s.mux.HandleFunc("/channels", s.handleChannels)
	s.mux.HandleFunc("/channels/", s.handleChannelByName)
	s.mux.HandleFunc("/status", s.handleStatus)
	s.mux.HandleFunc("/config/callsign", s.handleCallsign)
	s.mux.HandleFunc("/config", s.handleConfig)
	s.mux.HandleFunc("/config/encoding", s.handleEncoding)
	s.mux.HandleFunc("/shutdown", s.handleShutdown)
	s.mux.HandleFunc("/version", s.handleVersion)
	s.mux.HandleFunc("/update/check", s.handleUpdateCheck)
	s.mux.HandleFunc("/update/install", s.handleUpdateInstall)
	s.mux.HandleFunc("/stream", s.handleStream)
	// System information (generic, not modem-specific)
	s.mux.HandleFunc("/system/audio-devices", s.handleSystemAudioDevices)
	s.mux.HandleFunc("/system/serial-ports", s.handleSystemSerialPorts)
	s.mux.HandleFunc("/system/rig-models", s.handleSystemRigModels)
	s.mux.HandleFunc("/system/rig-probe", s.handleSystemRigProbe)
	s.mux.HandleFunc("/system/modem73-status", s.handleSystemModem73Status)
	s.mux.HandleFunc("/system/modem73-config", s.handleSystemModem73Config)
	s.mux.HandleFunc("/system/modem73-control", s.handleSystemModem73Control)
	// Direwolf management
	s.mux.HandleFunc("/direwolf/status", s.handleDirewolfStatus)
	s.mux.HandleFunc("/direwolf/config", s.handleDirewolfConfig)
	s.mux.HandleFunc("/direwolf/start", s.handleDirewolfStart)
	s.mux.HandleFunc("/direwolf/stop", s.handleDirewolfStop)
	s.mux.HandleFunc("/direwolf/restart", s.handleDirewolfRestart)
	s.mux.HandleFunc("/direwolf/logs", s.handleDirewolfLogs)
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := false
			for _, o := range s.corsOrigins {
				if o == "*" || o == origin {
					allowed = true
					break
				}
			}
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
				isWildcard := false
				for _, o := range s.corsOrigins {
					if o == "*" {
						isWildcard = true
						break
					}
				}
				if !isWildcard {
					w.Header().Set("Access-Control-Allow-Credentials", "true")
				}
			}
		}
		if r.Method == "OPTIONS" {
			w.WriteHeader(204)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ListenAndServe(ctx context.Context, host string, port int) error {
	addr := fmt.Sprintf("%s:%d", host, port)
	srv := &http.Server{
		Addr:    addr,
		Handler: s.Handler(),
	}

	s.logger.Info("API server starting", "addr", addr)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()

	err := srv.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func pathParam(path, prefix string) string {
	return strings.TrimPrefix(path, prefix)
}
