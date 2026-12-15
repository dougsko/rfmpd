package daemon

import (
	"sync"
	"time"

	gosync "github.com/dougsko/rfmpd/internal/sync"
)

// SyncState holds all state related to synchronization (bloom filters, vector clocks, etc.)
type SyncState struct {
	mu *sync.RWMutex

	// cumulativeBF tracks what each PEER knows about each node's messages
	// Key: peer callsign -> node callsign -> bloom filter of message IDs
	cumulativeBF map[string]map[string]*gosync.BloomFilter

	// deltaHistory stores delta bloom filters for REQ fallback
	// Key: node callsign -> delta_seq -> filter bytes
	deltaHistory map[string]map[uint64][][]byte

	// localBF tracks what WE know about each node's messages
	// Used when building outgoing SVEC frames
	localBF map[string]*gosync.BloomFilter

	// deltaSeq tracks the current delta sequence number per node
	deltaSeq map[string]uint64

	// expectedDelta tracks the next delta sequence we expect from each peer
	expectedDelta map[string]uint64

	// fullSyncCounter counts SVECs since last full sync
	fullSyncCounter int

	// fullSyncInterval: send full bloom filter every N SVECs
	fullSyncInterval int
}

// PushState holds all state related to push throttling and history
type PushState struct {
	mu *sync.Mutex

	// pushHistory tracks when messages were last pushed to each peer
	// Key: peer -> message_id -> pushRecord
	pushHistory map[string]map[string]*pushRecord
}

// ConvergenceState holds state for convergence detection
type ConvergenceState struct {
	mu *sync.Mutex

	// lastBloomRx tracks when we last received a bloom filter from each peer
	lastBloomRx map[string]time.Time
}

// TransmissionState holds state for the transmission queue
type TransmissionState struct {
	mu sync.Mutex

	// deferCount counts channel deferrals (log rate limiting)
	deferCount int

	// txCh signals the transmission loop that a new item is available
	txCh chan struct{}

	// lastTransmit tracks when we last transmitted a frame
	lastTransmit time.Time

	// lastReceived tracks when we last received a frame
	lastReceived time.Time
}

func (s *TransmissionState) recordReceived(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastReceived = at
}

func (s *TransmissionState) lastReceivedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastReceived
}

// pushRecord remembers when a message was last pushed to a peer and how
// many times it was tried.
type pushRecord struct {
	last     time.Time
	attempts int
}

// FrameTransmitter defines the interface for transmitting frames
// This decouples SyncEngine from the concrete Daemon type
type FrameTransmitter interface {
	NotifyTransmission(frameType, frameData string, delaySeconds float64) error
}
