package daemon

import (
	"log/slog"
	"sync"
	"time"
)

// SyncPhase represents the current phase of the sync engine
type SyncPhase int

const (
	// PhaseIdle - initial state, waiting for first sync
	PhaseIdle SyncPhase = iota

	// PhaseFullSync - sending full bloom filters
	PhaseFullSync

	// PhaseDeltaSync - sending delta bloom filters
	PhaseDeltaSync

	// PhaseBackoff - backing off due to no activity
	PhaseBackoff
)

// String returns the string representation of the sync phase
func (p SyncPhase) String() string {
	switch p {
	case PhaseIdle:
		return "IDLE"
	case PhaseFullSync:
		return "FULL_SYNC"
	case PhaseDeltaSync:
		return "DELTA_SYNC"
	case PhaseBackoff:
		return "BACKOFF"
	default:
		return "UNKNOWN"
	}
}

// SyncPhaseManager manages the sync phase state machine
type SyncPhaseManager struct {
	mu           sync.RWMutex
	phase        SyncPhase
	interval     time.Duration
	baseInterval time.Duration
	maxInterval  time.Duration
	logger       *slog.Logger
}

// NewSyncPhaseManager creates a new sync phase manager
func NewSyncPhaseManager(baseInterval, maxInterval time.Duration, logger *slog.Logger) *SyncPhaseManager {
	return &SyncPhaseManager{
		phase:        PhaseIdle,
		interval:     baseInterval,
		baseInterval: baseInterval,
		maxInterval:  maxInterval,
		logger:       logger,
	}
}

// GetPhase returns the current sync phase
func (spm *SyncPhaseManager) GetPhase() SyncPhase {
	spm.mu.RLock()
	defer spm.mu.RUnlock()
	return spm.phase
}

// GetInterval returns the current sync interval
func (spm *SyncPhaseManager) GetInterval() time.Duration {
	spm.mu.RLock()
	defer spm.mu.RUnlock()
	return spm.interval
}

// OnActivity updates the phase based on received activity
func (spm *SyncPhaseManager) OnActivity() {
	spm.mu.Lock()
	defer spm.mu.Unlock()
	if spm.phase == PhaseBackoff {
		spm.logger.Info("activity heard; restoring base sync interval",
			"interval_sec", spm.baseInterval.Seconds())
	}
	spm.phase = PhaseDeltaSync
	spm.interval = spm.baseInterval
}

// OnSyncTick advances the phase based on whether activity was heard
func (spm *SyncPhaseManager) OnSyncTick(activity bool) {
	spm.mu.Lock()
	defer spm.mu.Unlock()
	if activity {
		if spm.phase == PhaseBackoff {
			spm.logger.Info("activity heard; restoring base sync interval",
				"interval_sec", spm.baseInterval.Seconds())
		}
		spm.phase = PhaseDeltaSync
		spm.interval = spm.baseInterval
	} else {
		spm.advanceBackoff()
	}
}

// advanceBackoff increases the interval linearly. The caller must hold spm.mu.
func (spm *SyncPhaseManager) advanceBackoff() {
	next := spm.interval + spm.baseInterval
	if next > spm.maxInterval {
		next = spm.maxInterval
	}
	spm.phase = PhaseBackoff
	if next != spm.interval {
		spm.logger.Info("no recent activity; backing off sync interval",
			"interval_sec", next.Seconds())
	}
	spm.interval = next
}

// ResetToBase resets the phase to base interval (e.g., on first full sync)
func (spm *SyncPhaseManager) ResetToBase() {
	spm.mu.Lock()
	defer spm.mu.Unlock()
	if spm.phase != PhaseIdle {
		spm.logger.Info("activity heard; restoring base sync interval",
			"interval_sec", spm.baseInterval.Seconds())
	}
	spm.phase = PhaseDeltaSync
	spm.interval = spm.baseInterval
}
