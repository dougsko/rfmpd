package daemon

import (
	"io"
	"log/slog"
	"testing"
	"time"
)

func newTestSyncPhaseManager(baseInterval, maxInterval time.Duration) *SyncPhaseManager {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewSyncPhaseManager(baseInterval, maxInterval, logger)
}

func TestSyncPhaseManagerFirstActivityLeavesIdle(t *testing.T) {
	spm := newTestSyncPhaseManager(time.Second, 2*time.Second)

	spm.OnActivity()

	if got := spm.GetPhase(); got != PhaseDeltaSync {
		t.Fatalf("first activity left phase at %s, want %s", got, PhaseDeltaSync)
	}
	if got := spm.GetInterval(); got != time.Second {
		t.Fatalf("first activity set interval to %s, want %s", got, time.Second)
	}
}

func TestSyncPhaseManagerFirstSilentTickBacksOff(t *testing.T) {
	spm := newTestSyncPhaseManager(time.Second, 2*time.Second)

	spm.OnSyncTick(false)

	if got := spm.GetPhase(); got != PhaseBackoff {
		t.Fatalf("first silent tick left phase at %s, want %s", got, PhaseBackoff)
	}
	if got := spm.GetInterval(); got != 2*time.Second {
		t.Fatalf("first silent tick set interval to %s, want %s", got, 2*time.Second)
	}
}

func TestSyncPhaseManagerBacksOffWhenIntervalAlreadyAtMaximum(t *testing.T) {
	spm := newTestSyncPhaseManager(time.Second, time.Second)
	spm.OnActivity()

	spm.OnSyncTick(false)

	if got := spm.GetPhase(); got != PhaseBackoff {
		t.Fatalf("idle tick left phase at %s, want %s", got, PhaseBackoff)
	}
	if got := spm.GetInterval(); got != time.Second {
		t.Fatalf("idle tick changed capped interval to %s, want %s", got, time.Second)
	}

	spm.OnSyncTick(false)
	if got := spm.GetPhase(); got != PhaseBackoff {
		t.Fatalf("second capped idle tick left phase at %s, want %s", got, PhaseBackoff)
	}
}
