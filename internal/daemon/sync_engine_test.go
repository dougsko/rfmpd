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
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		convergence:      &ConvergenceState{mu: &sync.Mutex{}, lastBloomRx: make(map[string]time.Time)},
		syncPhaseManager: newTestSyncPhaseManager(time.Minute, 2*time.Minute),
	}
	se.syncPhaseManager.OnSyncTick(false)
	se.HandleREQ(&protocol.REQ{})
	if se.lastReceivedAt().IsZero() {
		t.Fatal("REQ receive path did not record sync activity")
	}
	if got := se.syncPhaseManager.GetPhase(); got != PhaseDeltaSync {
		t.Fatalf("REQ receive path left phase at %s, want %s", got, PhaseDeltaSync)
	}
	if got := se.syncPhaseManager.GetInterval(); got != time.Minute {
		t.Fatalf("REQ receive path set interval to %s, want %s", got, time.Minute)
	}
}

func TestSyncEngineInitializesSyncPhaseManagerWithNormalizedIntervals(t *testing.T) {
	tests := []struct {
		name         string
		baseSeconds  int
		maxSeconds   int
		wantInterval time.Duration
		wantBase     time.Duration
		wantMax      time.Duration
	}{
		{
			name:         "defaults",
			wantInterval: time.Minute,
			wantBase:     time.Minute,
			wantMax:      2 * time.Minute,
		},
		{
			name:         "base clamped to max",
			baseSeconds:  300,
			maxSeconds:   60,
			wantInterval: time.Minute,
			wantBase:     time.Minute,
			wantMax:      time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Sync.SyncInterval = tt.baseSeconds
			cfg.Sync.MaxInterval = tt.maxSeconds
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			se := NewSyncEngine(cfg, nil, nil, logger, func() string { return "N0CALL" }, nil)

			if se.syncPhaseManager == nil {
				t.Fatal("NewSyncEngine did not initialize the sync phase manager")
			}
			if got := se.syncPhaseManager.GetPhase(); got != PhaseIdle {
				t.Fatalf("initial phase = %s, want %s", got, PhaseIdle)
			}
			if got := se.syncPhaseManager.GetInterval(); got != tt.wantInterval {
				t.Fatalf("initial interval = %s, want %s", got, tt.wantInterval)
			}
			if got := se.syncPhaseManager.baseInterval; got != tt.wantBase {
				t.Fatalf("base interval = %s, want %s", got, tt.wantBase)
			}
			if got := se.syncPhaseManager.maxInterval; got != tt.wantMax {
				t.Fatalf("max interval = %s, want %s", got, tt.wantMax)
			}
		})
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
