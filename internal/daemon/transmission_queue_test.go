package daemon

import (
	"testing"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
)

func TestTransmissionQueueUsesSharedState(t *testing.T) {
	state := &TransmissionState{}
	queue := NewTransmissionQueue(
		config.DefaultConfig(), nil, nil, nil, nil, nil, nil, nil, state,
	)

	if queue.transState != state {
		t.Fatal("queue did not retain the daemon's transmission state")
	}
	if state.txCh == nil {
		t.Fatal("queue left the shared notification channel nil")
	}

	select {
	case state.txCh <- struct{}{}:
	default:
		t.Fatal("shared notification channel is not writable")
	}
	select {
	case <-queue.transState.txCh:
	default:
		t.Fatal("queue did not receive through the shared notification channel")
	}
}

func TestTransmissionStateReceiveTimestamp(t *testing.T) {
	state := &TransmissionState{}
	now := time.Now()
	state.recordReceived(now)
	if got := state.lastReceivedAt(); !got.Equal(now) {
		t.Fatalf("lastReceivedAt() = %s, want %s", got, now)
	}
}
