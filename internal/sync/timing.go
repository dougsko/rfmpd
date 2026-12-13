package sync

import (
	"math/rand"
	"sync"
	"time"
)

type Timing struct {
	baseDelay float64
	jitter    float64

	mu            sync.Mutex
	transmissions int
	lastTransmit  time.Time
}

func NewTiming(baseDelay, jitter float64) *Timing {
	return &Timing{
		baseDelay: baseDelay,
		jitter:    jitter,
	}
}

func (t *Timing) CalculateDelay() time.Duration {
	delay := t.baseDelay + rand.Float64()*t.jitter
	return time.Duration(delay * float64(time.Second))
}

// CalculateRandomDelay returns a random delay between 0 and max.
// It is used to spread transmissions out so two nodes do not talk over
// each other on a half duplex channel.
func (t *Timing) CalculateRandomDelay(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	return time.Duration(rand.Float64() * float64(max))
}

func (t *Timing) CalculateSyncDelay() time.Duration {
	return t.CalculateDelay() + time.Duration(rand.Float64()*2.0*float64(time.Second))
}

func (t *Timing) CalculateFragmentDelay(fragmentIndex, total int) time.Duration {
	if fragmentIndex == 0 {
		return t.CalculateDelay()
	}
	// A radio frame carrying a full fragment takes ~4.8s to transmit
	// (modem73 long frame: 852 byte payload at 1.42 kbit/s) plus a bit of
	// PTT delay. Sending the next fragment before the previous one has
	// finished would overlap transmissions and lose frames, so wait one
	// frame time plus jitter.
	delay := 6.0 + rand.Float64()*1.0
	return time.Duration(delay * float64(time.Second))
}

func (t *Timing) CalculateRebroadcastDelay() time.Duration {
	base := t.CalculateDelay()
	extra := 1.0 + rand.Float64()*2.0
	return base + time.Duration(extra*float64(time.Second))
}

func (t *Timing) RecordTransmission() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.transmissions++
	t.lastTransmit = time.Now()
}

func (t *Timing) GetStats() map[string]interface{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	stats := map[string]interface{}{
		"base_delay":    t.baseDelay,
		"jitter":        t.jitter,
		"transmissions": t.transmissions,
	}
	if !t.lastTransmit.IsZero() {
		stats["last_transmit"] = t.lastTransmit.Format(time.RFC3339)
	}
	return stats
}
