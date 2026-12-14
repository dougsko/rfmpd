package network

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"
)

type KISSClient struct {
	Host              string
	Port              int
	ReconnectInterval time.Duration
	Callsign          string
	SSID              int

	conn       net.Conn
	connected  bool
	mu         sync.RWMutex
	kiss       *KISSProtocol
	logger     *slog.Logger
	frameCh    chan []byte
	frameChMu  sync.Mutex
}

func NewKISSClient(host string, port int, callsign string, ssid int, reconnectInterval time.Duration, logger *slog.Logger) *KISSClient {
	return &KISSClient{
		Host:              host,
		Port:              port,
		ReconnectInterval: reconnectInterval,
		Callsign:          callsign,
		SSID:              ssid,
		kiss:              NewKISSProtocol(0),
		logger:            logger,
	}
}

func (kc *KISSClient) IsConnected() bool {
	kc.mu.RLock()
	defer kc.mu.RUnlock()
	return kc.connected
}

func (kc *KISSClient) SetFrameChannel(ch chan []byte) {
	kc.frameChMu.Lock()
	defer kc.frameChMu.Unlock()
	kc.frameCh = ch
}

func (kc *KISSClient) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			kc.close()
			return
		default:
		}

		if err := kc.connect(ctx); err != nil {
			kc.logger.Warn("Failed to connect to KISS TNC", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(kc.ReconnectInterval):
				continue
			}
		}

		kc.receiveLoop(ctx)
	}
}

func (kc *KISSClient) connect(ctx context.Context) error {
	addr := net.JoinHostPort(kc.Host, fmt.Sprintf("%d", kc.Port))
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}

	kc.mu.Lock()
	kc.conn = conn
	kc.connected = true
	kc.mu.Unlock()

	kc.kiss.Reset()
	kc.logger.Info("Connected to KISS TNC", "addr", addr)
	return nil
}

func (kc *KISSClient) close() {
	kc.mu.Lock()
	defer kc.mu.Unlock()
	if kc.conn != nil {
		kc.conn.Close()
		kc.conn = nil
	}
	kc.connected = false
}

func (kc *KISSClient) receiveLoop(ctx context.Context) {
	buf := make([]byte, 4096)
	for {
		select {
		case <-ctx.Done():
			kc.close()
			return
		default:
		}

		kc.mu.RLock()
		conn := kc.conn
		kc.mu.RUnlock()
		if conn == nil {
			return
		}

		conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		n, err := conn.Read(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			kc.logger.Warn("KISS TNC connection lost", "error", err)
			kc.close()
			return
		}

		frames := kc.kiss.DecodeFrames(buf[:n])
		for _, frame := range frames {
			ax25Frame := DecodeAX25Frame(frame.Data)
			if ax25Frame != nil && ax25Frame.Control == 0x03 && ax25Frame.PID == 0xF0 {
				kc.frameChMu.Lock()
				ch := kc.frameCh
				kc.frameChMu.Unlock()
				if ch != nil {
					select {
					case ch <- ax25Frame.Info:
					case <-ctx.Done():
						return
					default:
						// channel full - log warning, drop frame
						kc.logger.Warn("KISS frame channel full, dropping frame")
					}
				}
			}
		}
	}
}

func (kc *KISSClient) SendFrame(info []byte) error {
	kc.mu.RLock()
	conn := kc.conn
	kc.mu.RUnlock()

	if conn == nil {
		return fmt.Errorf("not connected")
	}

	ax25Frame, err := CreateUIFrame(
		kc.fullCallsign(),
		"RFMP",
		info,
	)
	if err != nil {
		return err
	}

	ax25Bytes := ax25Frame.Encode()
	kissBytes := kc.kiss.EncodeData(ax25Bytes)

	_, err = conn.Write(kissBytes)
	return err
}

func (kc *KISSClient) fullCallsign() string {
	if kc.SSID == 0 {
		return kc.Callsign
	}
	return fmt.Sprintf("%s-%d", kc.Callsign, kc.SSID)
}
