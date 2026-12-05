package network

import (
	"context"
	"log/slog"
	"fmt"
	"net"
	"sync"
	"time"
)

// Modem73Client implements the NetworkClient interface by connecting to
// a Modem73 instance over TCP (KISS protocol, port 8001 by default).
//
// It re-uses the shared KISSProtocol for framing, so the rest of
// rfmpd (frame encoding/decoding, UI handling) stays unchanged.
type Modem73Client struct {
	Host         string
	Port         int
	Callsign     string
	SSID         int
	conn         net.Conn
	connected    bool
	mu           sync.Mutex
	kiss         *KISSProtocol
	logger       *slog.Logger

	OnFrame func([]byte)
}

// NewModem73Client creates a Modem73Client that will connect to the given
// host:port when Connect() is called. The default port is 8001 (the
// standard KISS TCP port used by both Direwolf and Modem73).
func NewModem73Client(host string, port int, callsign string, ssid int, logger *slog.Logger) *Modem73Client {
	if port <= 0 {
		port = 8001
	}
	return &Modem73Client{
		Host:   host,
		Port:   port,
		Callsign: callsign,
		SSID:   ssid,
		kiss:   NewKISSProtocol(0),
		logger: logger,
	}
}

// IsConnected reports whether the client currently has an active TCP
// connection to the modem.
func (m *Modem73Client) IsConnected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connected
}

// Connect opens a TCP connection to the modem's host:port, resets the
// KISS protocol, and starts the receiver loop via Run().
func (m *Modem73Client) Connect(ctx context.Context) error {
	m.mu.Lock()
	if m.connected {
		m.mu.Unlock()
		return fmt.Errorf("already connected")
	}

	addr := fmt.Sprintf("%s:%d", m.Host, m.Port)
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("dial %s: %w", addr, err)
	}

	m.conn = conn
	m.connected = true
	m.mu.Unlock()

	// Reset KISS framing
	m.kiss.Reset()

	m.logger.Info("Connected to Modem73", "addr", addr)
	return nil
}

// Run blocks in a loop reading from the TCP connection, decoding KISS
// data frames, and invoking OnFrame for each UI frame payload.
//
// It handles connection loss by closing and reporting the event.
func (m *Modem73Client) Run(ctx context.Context) {
	buf := make([]byte, 4096)
	for {
		select {
		case <-ctx.Done():
			m.Close()
			return
		default:
		}

		m.mu.Lock()
		conn := m.conn
		connected := m.connected
		m.mu.Unlock()
		if conn == nil || !connected {
			return
		}

		conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		n, err := conn.Read(buf)
		if err != nil {
			m.mu.Lock()
			if m.conn == conn {
				m.connected = false
				m.conn = nil
			}
			m.mu.Unlock()
			m.logger.Warn("Modem73 connection lost")
			return
		}

		frames := m.kiss.DecodeFrames(buf[:n])
		for _, frame := range frames {
			ax25Frame := DecodeAX25Frame(frame.Data)
			if ax25Frame != nil && ax25Frame.Control == 0x03 && ax25Frame.PID == 0xF0 && m.OnFrame != nil {
				m.OnFrame(ax25Frame.Info)
			}
		}
	}
}

// Close closes the TCP connection and marks the client as disconnected.
func (m *Modem73Client) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		m.conn.Close()
		m.conn = nil
	}
	m.connected = false
}

// SendFrame takes raw AX.25 payload bytes, encodes them as a KISS data
// frame, and writes them to the TCP connection.
func (m *Modem73Client) SendFrame(info []byte) error {
	m.mu.Lock()
	conn := m.conn
	connected := m.connected
	m.mu.Unlock()
	if conn == nil || !connected {
		return fmt.Errorf("not connected")
	}

	ax25Frame, err := CreateUIFrame(m.fullCallsign(), "RFMP", info)
	if err != nil {
		return err
	}
	ax25Bytes := ax25Frame.Encode()
	kissBytes := m.kiss.EncodeData(ax25Bytes)

	_, err = conn.Write(kissBytes)
	return err
}

func (m *Modem73Client) fullCallsign() string {
	if m.SSID == 0 {
		return m.Callsign
	}
	return fmt.Sprintf("%s-%d", m.Callsign, m.SSID)
}

// SetOnFrame sets the callback that will be invoked with each decoded
// AX.25 UI frame's info payload.
func (m *Modem73Client) SetOnFrame(cb func([]byte)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OnFrame = cb
}

// Compile-time interface check
var _ NetworkClient = (*Modem73Client)(nil)
