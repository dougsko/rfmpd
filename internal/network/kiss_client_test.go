package network

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"
)

func startMockKISSTNC(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	return ln, port
}

func TestNewKISSClient(t *testing.T) {
	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", 8001, "N0CALL", 0, 5*time.Second, logger)
	if kc.Host != "127.0.0.1" {
		t.Errorf("host: %s", kc.Host)
	}
	if kc.Port != 8001 {
		t.Errorf("port: %d", kc.Port)
	}
	if kc.IsConnected() {
		t.Error("should not be connected initially")
	}
}

func TestKISSClient_ConnectAndDisconnect(t *testing.T) {
	ln, port := startMockKISSTNC(t)
	defer ln.Close()

	// Accept connections in background
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 1024)
		for {
			_, err := conn.Read(buf)
			if err != nil {
				return
			}
		}
	}()

	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", port, "N0CALL", 0, 100*time.Millisecond, logger)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := kc.connect(ctx)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !kc.IsConnected() {
		t.Error("expected connected after connect")
	}

	kc.close()
	if kc.IsConnected() {
		t.Error("expected disconnected after close")
	}
}

func TestKISSClient_SendFrame(t *testing.T) {
	ln, port := startMockKISSTNC(t)
	defer ln.Close()

	var received []byte
	var mu sync.Mutex
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		mu.Lock()
		received = buf[:n]
		mu.Unlock()
	}()

	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", port, "N0CALL", 0, 100*time.Millisecond, logger)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	kc.connect(ctx)
	err := kc.SendFrame([]byte("test payload"))
	if err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(received) == 0 {
		t.Fatal("expected data sent to mock server")
	}
	mu.Unlock()
}

func TestKISSClient_SendFrame_NotConnected(t *testing.T) {
	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", 8001, "N0CALL", 0, 100*time.Millisecond, logger)

	err := kc.SendFrame([]byte("test"))
	if err == nil {
		t.Error("expected error when not connected")
	}
}

func TestKISSClient_ReceiveFrame(t *testing.T) {
	ln, port := startMockKISSTNC(t)
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		frame, _ := CreateUIFrame("W1AW", "RFMP", []byte("hello from radio"))
		ax25Bytes := frame.Encode()
		kp := NewKISSProtocol(0)
		kissBytes := kp.EncodeData(ax25Bytes)
		conn.Write(kissBytes)

		time.Sleep(500 * time.Millisecond)
	}()

	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", port, "N0CALL", 0, 100*time.Millisecond, logger)

	var receivedPayload []byte
	var mu sync.Mutex
	kc.OnFrame = func(data []byte) {
		mu.Lock()
		receivedPayload = data
		mu.Unlock()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	kc.connect(ctx)

	go kc.receiveLoop(ctx)
	time.Sleep(200 * time.Millisecond)
	cancel()

	mu.Lock()
	defer mu.Unlock()
	if string(receivedPayload) != "hello from radio" {
		t.Fatalf("expected 'hello from radio', got %q", string(receivedPayload))
	}
}

func TestKISSClient_Run_ConnectFailure(t *testing.T) {
	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", 19999, "N0CALL", 0, 50*time.Millisecond, logger)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	kc.Run(ctx)
}

func TestKISSClient_FullCallsign(t *testing.T) {
	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", 8001, "W1AW", 5, 5*time.Second, logger)
	if kc.fullCallsign() != "W1AW-5" {
		t.Errorf("expected W1AW-5, got %s", kc.fullCallsign())
	}

	kc2 := NewKISSClient("127.0.0.1", 8001, "N0CALL", 0, 5*time.Second, logger)
	if kc2.fullCallsign() != "N0CALL" {
		t.Errorf("expected N0CALL, got %s", kc2.fullCallsign())
	}
}

func TestKISSClient_Run_ConnectThenCancel(t *testing.T) {
	ln, port := startMockKISSTNC(t)
	defer ln.Close()

	go func() {
		conn, _ := ln.Accept()
		if conn != nil {
			defer conn.Close()
			time.Sleep(1 * time.Second)
		}
	}()

	logger := slog.Default()
	kc := NewKISSClient("127.0.0.1", port, "N0CALL", 0, 100*time.Millisecond, logger)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	kc.Run(ctx)
}