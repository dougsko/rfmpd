package network

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"
)

// Modem73Client implements the NetworkClient interface by connecting to
// a Modem73 instance over TCP (KISS protocol, port 8001 by default).
//
// It re-uses the shared KISSProtocol for framing, so the rest of
// rfmpd (frame encoding/decoding, UI handling) stays unchanged.
//
// It also provides a control connection to Modem73's control port (8073)
// which uses a JSON protocol with 4-byte big-endian length prefix.
type Modem73Client struct {
	Host             string
	Port             int // KISS data port (default 8001)
	ControlPort      int // Control/status port (default 8073)
	Callsign         string
	SSID             int
	conn             net.Conn // KISS data connection
	controlConn      net.Conn // Control connection
	connected        bool     // KISS connection state
	controlConnected bool     // Control connection state
	mu               sync.Mutex
	kiss             *KISSProtocol
	logger           *slog.Logger

	OnFrame        func([]byte)
	OnControlResp  func([]byte)         // Callback for incoming control messages (raw JSON)
	OnControlEvent func(string, []byte) // Callback for control events (event type, JSON payload)

	// Request/response tracking
	controlRequestCh chan []byte // Receives response JSON when request is sent
	requestIDCounter uint64
	requestID        string
}

// Modem73ControlCommand represents a command sent to the Modem73 control port.
type Modem73ControlCommand struct {
	Cmd string `json:"cmd"`
	// Additional fields depend on command type
	Command  string `json:"command,omitempty"`   // for rigctl
	Data     string `json:"data,omitempty"`      // for tx (base64)
	OperMode int    `json:"oper_mode,omitempty"` // for tx
	Limit    int    `json:"limit,omitempty"`     // for rx_frame_history
	SinceSeq uint64 `json:"since_seq,omitempty"` // for rx_frame_history
	// For set_config - arbitrary fields
	ModemType            int     `json:"modem_type,omitempty"`
	RobustMode           int     `json:"robust_mode,omitempty"`
	MFSKMode             int     `json:"mfsk_mode,omitempty"`
	Modulation           string  `json:"modulation,omitempty"`
	CodeRate             string  `json:"code_rate,omitempty"`
	Postamble            bool    `json:"postamble,omitempty"`
	ShortFrame           bool    `json:"short_frame,omitempty"`
	CSMAEnabled          bool    `json:"csma_enabled,omitempty"`
	CSMASyncOnly         bool    `json:"csma_sync_only,omitempty"`
	CSMARanked           bool    `json:"csma_ranked,omitempty"`
	BeaconIntervalS      int     `json:"beacon_interval_s,omitempty"`
	CSMAFastFloor        bool    `json:"csma_fast_floor,omitempty"`
	CSMABand             int     `json:"csma_band,omitempty"`
	CSMAQuietMS          int     `json:"csma_quiet_ms,omitempty"`
	CSMACW               int     `json:"csma_cw,omitempty"`
	CSMAResponderDither  int     `json:"csma_responder_dither,omitempty"`
	CSMABurst            int     `json:"csma_burst,omitempty"`
	TXLeadTone           bool    `json:"tx_lead_tone,omitempty"`
	CarrierThresholdDB   float64 `json:"carrier_threshold_db,omitempty"`
	SlotTimeMS           int     `json:"slot_time_ms,omitempty"`
	TXDrive              float64 `json:"tx_drive,omitempty"`
	TXBlankingEnabled    bool    `json:"tx_blanking_enabled,omitempty"`
	FragmentationEnabled bool    `json:"fragmentation_enabled,omitempty"`
}

// Modem73Status represents the status response from get_status.
type Modem73Status struct {
	ChannelState    string  `json:"channel_state"`
	PTTOn           bool    `json:"ptt_on"`
	RXFrameCount    int     `json:"rx_frame_count"`
	TXFrameCount    int     `json:"tx_frame_count"`
	RXErrorCount    int     `json:"rx_error_count"`
	SyncCount       int     `json:"sync_count"`
	PreambleErrors  int     `json:"preamble_errors"`
	SymbolErrors    int     `json:"symbol_errors"`
	CRCErrors       int     `json:"crc_errors"`
	LastSNR         float64 `json:"last_snr"`
	LastBER         float64 `json:"last_ber"`
	BEREMA          float64 `json:"ber_ema"`
	ClientCount     int     `json:"client_count"`
	RigctlConnected bool    `json:"rigctl_connected"`
	AudioConnected  bool    `json:"audio_connected"`
	Population      int     `json:"population"`
	OccupancyPct    int     `json:"occupancy_pct"`
}

// Modem73Config represents the config response from get_config.
type Modem73Config struct {
	Callsign             string  `json:"callsign"`
	ModemType            int     `json:"modem_type"`
	RobustMode           int     `json:"robust_mode"`
	MFSKMode             int     `json:"mfsk_mode"`
	Modulation           string  `json:"modulation"`
	CodeRate             string  `json:"code_rate"`
	Postamble            bool    `json:"postamble"`
	ShortFrame           bool    `json:"short_frame"`
	PayloadSize          int     `json:"payload_size"`
	CSMAEnabled          bool    `json:"csma_enabled"`
	CSMASyncOnly         bool    `json:"csma_sync_only"`
	CSMARanked           bool    `json:"csma_ranked"`
	BeaconIntervalS      int     `json:"beacon_interval_s"`
	CSMAFastFloor        bool    `json:"csma_fast_floor"`
	CSMABand             int     `json:"csma_band"`
	CSMAQuietMS          int     `json:"csma_quiet_ms"`
	CSMACW               int     `json:"csma_cw"`
	CSMAResponderDither  int     `json:"csma_responder_dither"`
	CSMABurst            int     `json:"csma_burst"`
	TXLeadTone           bool    `json:"tx_lead_tone"`
	CarrierThresholdDB   float64 `json:"carrier_threshold_db"`
	SlotTimeMS           int     `json:"slot_time_ms"`
	TXDrive              float64 `json:"tx_drive"`
	TXBlankingEnabled    bool    `json:"tx_blanking_enabled"`
	FragmentationEnabled bool    `json:"fragmentation_enabled"`
}

// NewModem73Client creates a Modem73Client that will connect to the given
// host:port when Connect() is called. The default port is 8001 (the
// standard KISS TCP port used by both Direwolf and Modem73).
func NewModem73Client(host string, port int, callsign string, ssid int, logger *slog.Logger) *Modem73Client {
	if port <= 0 {
		port = 8001
	}
	return &Modem73Client{
		Host:             host,
		Port:             port,
		ControlPort:      8073, // Modem73 default control port
		Callsign:         callsign,
		SSID:             ssid,
		kiss:             NewKISSProtocol(0),
		logger:           logger,
		controlRequestCh: make(chan []byte, 10), // Buffer for responses
	}
}

// IsConnected reports whether the client currently has an active TCP
// connection to the modem.
func (m *Modem73Client) IsConnected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connected
}

func (m *Modem73Client) IsControlConnected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.controlConnected
}

// ControlPortNumber returns the control port configured on the client.
func (m *Modem73Client) ControlPortNumber() int {
	return m.ControlPort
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

// ControlConnect opens a TCP connection to the Modem73 control port.
func (m *Modem73Client) ControlConnect(ctx context.Context) error {
	m.mu.Lock()
	if m.controlConn != nil {
		m.mu.Unlock()
		return fmt.Errorf("already connected to control port")
	}

	addr := fmt.Sprintf("%s:%d", m.Host, m.ControlPort)
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("dial control %s: %w", addr, err)
	}

	m.controlConn = conn
	m.controlConnected = true
	m.mu.Unlock()

	m.logger.Info("Connected to Modem73 control", "addr", addr)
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
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue // read timed out, but connection is still alive
			}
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

// ControlRun reads messages from the control connection.
// Messages are: 4-byte big-endian length prefix + JSON payload.
// Events have an "event" field; responses have "cmd" or "ok" fields.
func (m *Modem73Client) ControlRun(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			m.CloseControl()
			return
		default:
		}

		m.mu.Lock()
		conn := m.controlConn
		connected := m.controlConnected
		m.mu.Unlock()
		if conn == nil || !connected {
			return
		}

		// Read 4-byte length prefix
		lenBuf := make([]byte, 4)
		if _, err := readFull(conn, lenBuf); err != nil {
			m.mu.Lock()
			if m.controlConn == conn {
				m.controlConnected = false
				m.controlConn = nil
			}
			m.mu.Unlock()
			m.logger.Warn("Modem73 control connection lost (read len)", "err", err)
			return
		}

		msgLen := binary.BigEndian.Uint32(lenBuf)
		if msgLen == 0 || msgLen > 1024*1024 {
			m.logger.Warn("Invalid control message length", "len", msgLen)
			continue
		}

		// Read JSON payload
		payload := make([]byte, msgLen)
		if _, err := readFull(conn, payload); err != nil {
			m.mu.Lock()
			if m.controlConn == conn {
				m.controlConnected = false
				m.controlConn = nil
			}
			m.mu.Unlock()
			m.logger.Warn("Modem73 control connection lost (read payload)", "err", err)
			return
		}

		// Parse JSON
		var msg map[string]interface{}
		if err := json.Unmarshal(payload, &msg); err != nil {
			m.logger.Warn("Failed to parse control message", "err", err, "payload", string(payload))
			continue
		}

		// Check if it's an event
		if eventType, ok := msg["event"].(string); ok {
			if m.OnControlEvent != nil {
				m.OnControlEvent(eventType, payload)
			}
			continue
		}

		// Otherwise it's a response to a command
		if m.OnControlResp != nil {
			m.OnControlResp(payload)
		}
		// Also send to request channel for synchronous requests
		select {
		case m.controlRequestCh <- payload:
		default:
			// Channel full or no one listening
		}
	}
}

// readFull reads exactly len(buf) bytes from conn.
func readFull(conn net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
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

func (m *Modem73Client) CloseControl() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.controlConn != nil {
		m.controlConn.Close()
		m.controlConn = nil
	}
	m.controlConnected = false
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

// ControlSendCommand sends a command to the Modem73 control port.
// The command is sent as 4-byte big-endian length prefix + JSON payload.
func (m *Modem73Client) ControlSendCommand(cmd interface{}) error {
	c, ok := cmd.(*Modem73ControlCommand)
	if !ok {
		return fmt.Errorf("invalid control command type %T", cmd)
	}
	m.mu.Lock()
	conn := m.controlConn
	connected := m.controlConnected
	m.mu.Unlock()
	if conn == nil || !connected {
		return fmt.Errorf("not connected to control port")
	}

	jsonBytes, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("failed to marshal command: %w", err)
	}

	// Write 4-byte big-endian length prefix + JSON
	lenBuf := make([]byte, 4)
	binary.BigEndian.PutUint32(lenBuf, uint32(len(jsonBytes)))

	if _, err := conn.Write(lenBuf); err != nil {
		return err
	}
	if _, err := conn.Write(jsonBytes); err != nil {
		return err
	}

	return nil
}

func (m *Modem73Client) fullCallsign() string {
	if m.SSID == 0 {
		return m.Callsign
	}
	return fmt.Sprintf("%s-%d", m.Callsign, m.SSID)
}

// ControlSendRawCommand sends a raw JSON command (for commands not covered by struct).
// ControlRequest sends a command and waits for a response with a timeout.
func (m *Modem73Client) ControlRequest(cmd interface{}, timeout time.Duration) ([]byte, error) {
	c, ok := cmd.(*Modem73ControlCommand)
	if !ok {
		return nil, fmt.Errorf("invalid control command type %T", cmd)
	}
	// Send the command first
	if err := m.ControlSendCommand(c); err != nil {
		return nil, err
	}

	// Wait for the response on the shared channel
	select {
	case resp := <-m.controlRequestCh:
		return resp, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("timeout waiting for control response")
	}
}

// SetOnFrame sets the callback that will be invoked with each decoded
// AX.25 UI frame's info payload.
func (m *Modem73Client) SetOnFrame(cb func([]byte)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OnFrame = cb
}

func (m *Modem73Client) SetOnControlResponse(cb func([]byte)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OnControlResp = cb
}

func (m *Modem73Client) SetOnControlEvent(cb func(string, []byte)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OnControlEvent = cb
}

// Compile-time interface check
var _ NetworkClient = (*Modem73Client)(nil)
