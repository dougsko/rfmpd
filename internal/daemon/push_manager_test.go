package daemon

import (
	"sync"
	"testing"
	"time"
)

func TestNewPushManagerSharesStateAndResolvesCallsign(t *testing.T) {
	var deltaMu sync.RWMutex
	var convergenceMu sync.Mutex
	var pushMu sync.Mutex
	syncState := &SyncState{mu: &deltaMu}
	convergenceState := &ConvergenceState{
		mu:          &convergenceMu,
		lastBloomRx: make(map[string]time.Time),
	}
	pushState := &PushState{
		mu:          &pushMu,
		pushHistory: make(map[string]map[string]*pushRecord),
	}
	callsign := "N0CALL"

	pm := NewPushManager(
		nil, nil, nil, nil,
		func() string { return callsign },
		nil, syncState, convergenceState, pushState,
	)

	if pm.syncState != syncState || pm.syncState.mu != &deltaMu {
		t.Fatal("push manager did not share sync state and its mutex")
	}
	if pm.convergence != convergenceState || pm.convergence.mu != &convergenceMu {
		t.Fatal("push manager did not share convergence state and its mutex")
	}
	if pm.pushState != pushState || pm.pushState.mu != &pushMu {
		t.Fatal("push manager did not share push history and its mutex")
	}

	callsign = "N0CALL-2"
	if got := pm.fullCallsign(); got != callsign {
		t.Fatalf("push manager callsign = %q after runtime change, want %q", got, callsign)
	}
}
