package network

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"time"
)

func startMockModem73(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	return ln, port
}

func TestNewModem73Client(t *testing.T) {
	logger := slog.Default()
	client := NewModem73Client("127.0.0.1", 8001, "N0CALL", 0, logger)
	if client.Host != "127.0.0.1" {
		t.Errorf("host: %s", client.Host)
	}
	if client.Port != 8001 {
		t.Errorf("port: %d", client.Port)
	}
	if client.Callsign != "N0CALL" {
		t.Errorf("callsign: %s", client.Callsign)
	}
	if client.SSID != 0 {
		t.Errorf("ssid: %d", client.SSID)
	}
	if client.IsConnected() {
		t.Error("should not be connected initially")
	}
	if client.fullCallsign() != "N0CALL" {
		t.Errorf("expected N0CALL, got %s", client.fullCallsign())
	}
}

func TestModem73Client_FullCallsign(t *testing.T) {
	logger := slog.Default()

	client := NewModem73Client("127.0.0.1", 8001, "W1AW", 5, logger)
	if client.fullCallsign() != "W1AW-5" {
		t.Errorf("expected W1AW-5, got %s", client.fullCallsign())
	}

	client2 := NewModem73Client("127.0.0.1", 8001, "N0CALL", 0, logger)
	if client2.fullCallsign() != "N0CALL" {
		t.Errorf("expected N0CALL, got %s", client2.fullCallsign())
	}
}

func TestModem73Client_ConnectAndRun(t *testing.T) {
	ln, port := startMockModem73(t)
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		time.Sleep(100 * time.Millisecond)
		conn.Write([]byte{0xC0, 0x00, 0xC0}) // KISS FEND frame
		time.Sleep(100 * time.Millisecond)
		conn.Close()
	}()

	logger := slog.Default()
	client := NewModem73Client("127.0.0.1", port, "N0CALL", 0, logger)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := client.Connect(ctx); err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	if !client.IsConnected() {
		t.Error("should be connected")
	}

	go client.Run(ctx)
	time.Sleep(200 * time.Millisecond) // let client start and connect
	cancel()

	time.Sleep(200 * time.Millisecond) // let client see ctx.Done and close
	if client.IsConnected() {
		t.Error("should be disconnected after context cancel")
	}
}

func TestModem73Client_SendFrame(t *testing.T) {
	ln, port := startMockModem73(t)
	defer ln.Close()

	var received []byte
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			n, _ := conn.Read(buf)
			received = buf[:n]
			conn.Close()
		}
	}()

	time.Sleep(100 * time.Millisecond)

	logger := slog.Default()
	client := NewModem73Client("127.0.0.1", port, "N0CALL", 0, logger)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := client.Connect(ctx); err != nil {
		t.Fatalf("connect failed: %v", err)
	}

	if err := client.SendFrame([]byte("hello")); err != nil {
		t.Fatalf("send failed: %v", err)
	}

	time.Sleep(100 * time.Millisecond)
	if len(received) == 0 {
		t.Error("no data received by mock server")
	}
}

func TestModem73Client_ImplementsInterface(t *testing.T) {
	var _ NetworkClient = (*Modem73Client)(nil)
}

func TestModem73Client_DefaultPort(t *testing.T) {
	logger := slog.Default()
	client := NewModem73Client("localhost", 0, "N0CALL", 0, logger)
	if client.Port != 8001 {
		t.Errorf("expected default port 8001, got %d", client.Port)
	}
}
