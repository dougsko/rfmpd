package daemon

import (
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/protocol"
	"github.com/dougsko/rfmpd/internal/storage"
)

func TestPushManagerMessageRowToFrameNilAuthor(t *testing.T) {
	pm := &PushManager{}
	msg := &storage.MessageRow{
		ID:        "010203040506",
		FromNode:  "N0CALL",
		Timestamp: protocol.FormatTimestamp(time.Unix(1700000000, 0)),
		Channel:   "general",
		Body:      "test",
		Author:    nil,
	}

	frame := pm.messageRowToFrame(msg)
	if frame == nil {
		t.Fatal("messageRowToFrame returned nil for a valid message")
	}
	if frame.FromNode != msg.FromNode || frame.Author != "" {
		t.Fatalf("nil author produced identity %q/%q, want %q/empty", frame.FromNode, frame.Author, msg.FromNode)
	}
}

func TestSyncEngineHandleREQRecordsActivity(t *testing.T) {
	se := &SyncEngine{
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		convergence: &ConvergenceState{mu: &sync.Mutex{}, lastBloomRx: make(map[string]time.Time)},
	}
	se.HandleREQ(&protocol.REQ{})
	if se.lastReceivedAt().IsZero() {
		t.Fatal("REQ receive path did not record sync activity")
	}
}

func TestSyncEngineIntervalsRemainNormalized(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Sync.SyncInterval = 0
	cfg.Sync.MaxInterval = 0
	se := &SyncEngine{cfg: cfg}
	base, max := se.syncIntervals()
	if base != time.Minute || max != 2*time.Minute {
		t.Fatalf("zero intervals normalized to %s/%s, want 1m/2m", base, max)
	}

	cfg.Sync.SyncInterval = 300
	cfg.Sync.MaxInterval = 60
	base, max = se.syncIntervals()
	if base != time.Minute || max != time.Minute || base > max {
		t.Fatalf("base>max normalized to %s/%s, want 1m/1m", base, max)
	}
}
