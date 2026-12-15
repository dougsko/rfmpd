package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/protocol"
	"github.com/dougsko/rfmpd/internal/storage"
	gosync "github.com/dougsko/rfmpd/internal/sync"
)

// SyncEngine handles all synchronization logic: SVEC broadcasting, bloom filter
// management, and peer state tracking.
type SyncEngine struct {
	cfg          *config.Config
	db           *storage.Database
	timing       *gosync.Timing
	logger       *slog.Logger
	fullCallsign func() string
	frameTx      FrameTransmitter

	syncState    *SyncState
	pushState    *PushState
	convergence  *ConvergenceState
	activityMu   sync.RWMutex
	lastReceived time.Time
}

// NewSyncEngine creates a new SyncEngine with the given dependencies.
func NewSyncEngine(
	cfg *config.Config,
	db *storage.Database,
	timing *gosync.Timing,
	logger *slog.Logger,
	fullCallsign func() string,
	frameTx FrameTransmitter,
) *SyncEngine {
	fullSyncInterval := cfg.Sync.FullSyncInterval
	if fullSyncInterval <= 0 {
		fullSyncInterval = 60
	}

	se := &SyncEngine{
		cfg:          cfg,
		db:           db,
		timing:       timing,
		logger:       logger,
		fullCallsign: fullCallsign,
		frameTx:      frameTx,
		syncState: &SyncState{
			cumulativeBF:     make(map[string]*gosync.BloomFilter),
			deltaHistory:     make(map[string]map[uint64][][]byte),
			localBF:          make(map[string]*gosync.BloomFilter),
			deltaSeq:         make(map[string]uint64),
			expectedDelta:    make(map[string]uint64),
			fullSyncCounter:  0,
			fullSyncInterval: fullSyncInterval,
		},
		pushState: &PushState{
			pushHistory: make(map[string]map[string]*pushRecord),
		},
		convergence: &ConvergenceState{
			lastBloomRx: make(map[string]time.Time),
		},
	}
	return se
}

func (se *SyncEngine) recordActivity(at time.Time) {
	se.activityMu.Lock()
	defer se.activityMu.Unlock()
	se.lastReceived = at
}

func (se *SyncEngine) lastReceivedAt() time.Time {
	se.activityMu.RLock()
	defer se.activityMu.RUnlock()
	return se.lastReceived
}

func (se *SyncEngine) syncIntervals() (time.Duration, time.Duration) {
	baseInterval := time.Duration(se.cfg.Sync.SyncInterval) * time.Second
	maxInterval := time.Duration(se.cfg.Sync.MaxInterval) * time.Second
	if maxInterval <= 0 {
		maxInterval = 2 * time.Minute
	}
	if baseInterval <= 0 {
		baseInterval = time.Minute
	}
	if baseInterval > maxInterval {
		baseInterval = maxInterval
	}
	return baseInterval, maxInterval
}

// Start runs the sync and periodic catch-up loops until the context is cancelled.
func (se *SyncEngine) Start(ctx context.Context) {
	go se.pushLoop(ctx)
	baseInterval, maxInterval := se.syncIntervals()
	interval := baseInterval
	lastSync := time.Now()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Activity since the last heartbeat resets us to base cadence.
			// A zero lastReceived means we have never heard anything, in
			// which case we start at base and only back off on later ticks.
			activity := se.lastReceivedAt().After(lastSync)

			// Spread the heartbeat over a slice of the sync interval, offset
			// by this node's own phase, so both nodes do not send their
			// heartbeat at the same moment.
			se.broadcastSVEC(se.channelPhase() + se.timing.CalculateRandomDelay(interval/2))

			lastSync = time.Now()

			if activity {
				if interval != baseInterval {
					se.logger.Info("activity heard; restoring base sync interval",
						"interval_sec", baseInterval.Seconds())
				}
				interval = baseInterval
			} else {
				// Linear backoff: increase by baseInterval each step, capped at maxInterval
				next := interval + baseInterval
				if next > maxInterval {
					next = maxInterval
				}
				if next != interval {
					se.logger.Info("no recent activity; backing off sync interval",
						"interval_sec", next.Seconds())
				}
				interval = next
			}
			ticker.Reset(interval)
		}
	}
}

func (se *SyncEngine) pushLoop(ctx context.Context) {
	ticker := time.NewTicker(pushCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			se.pushMissingToPeers()
		}
	}
}

// broadcastSVEC broadcasts a state vector (SVEC) frame to peers.
func (se *SyncEngine) broadcastSVEC(delay time.Duration) {
	clock, err := se.db.GetVectorClock()
	if err != nil {
		return
	}

	// Determine if we should send full bloom filters
	sendFull := se.syncState.fullSyncCounter >= se.syncState.fullSyncInterval
	if sendFull {
		se.syncState.fullSyncCounter = 0
	}

	// Build bloom filters (full or delta) for message ID-based sync
	bloomFull, bloomDelta, deltaSeq := se.computeBloomFilters(clock, sendFull)

	// One SVEC per node. A sync frame that carries every node's filter is
	// too big for a single radio frame and is then lost as soon as one of
	// the radio frames is missed. Per node frames stay small enough to go
	// out in one piece.
	nodes := make(map[string]bool)
	for node := range bloomFull {
		nodes[node] = true
	}
	for node := range bloomDelta {
		nodes[node] = true
	}

	if len(nodes) == 0 {
		svec := &protocol.SVEC{FromNode: se.fullCallsign()}
		if err := se.queueSVEC(svec, delay); err != nil {
			se.logger.Error("failed to queue SVEC", "err", err)
		}
	} else {
		i := 0
		for node := range nodes {
			svec := &protocol.SVEC{FromNode: se.fullCallsign()}
			if b, ok := bloomFull[node]; ok {
				svec.BloomFull = map[string]string{node: b}
			}
			if b, ok := bloomDelta[node]; ok {
				svec.BloomDelta = map[string]string{node: b}
			}
			if seq, ok := deltaSeq[node]; ok {
				svec.DeltaSeq = map[string]uint64{node: seq}
			}
			// Stagger the frames by one radio frame so they do not pile up
			// in the TNC buffer.
			step := time.Duration(i) * se.timing.CalculateFragmentDelay(0, 2)
			if err := se.queueSVEC(svec, delay+step); err != nil {
				se.logger.Error("failed to queue SVEC", "err", err)
			}
			i++
		}
	}

	se.syncState.fullSyncCounter++
}

// computeBloomFilters builds bloom filters for each node's message IDs.
// If sendFull is true, generates full bloom filters and resets delta sequence.
// Otherwise generates delta bloom filters (new messages since last delta).
func (se *SyncEngine) computeBloomFilters(clock map[string]int, sendFull bool) (
	map[string]string, map[string]string, map[string]uint64) {

	bloomFull := make(map[string]string)
	bloomDelta := make(map[string]string)
	deltaSeq := make(map[string]uint64)

	// Report on every node we know about: the nodes in the vector clock
	// plus the nodes we have ever heard from. Reporting a node we hold no
	// messages for is what lets the peer discover that it is missing those
	// messages (and push them back to us).
	//
	// Nodes we have not heard from for a long time are skipped: they would
	// each add a full bloom filter to the sync frame, which costs a lot of
	// airtime for messages nobody is waiting for any more.
	nodes := make(map[string]bool, len(clock))
	for node := range clock {
		nodes[node] = true
	}
	if known, err := se.db.GetKnownNodes(); err == nil {
		for _, node := range known {
			nodes[node] = true
		}
	}
	lastSeen, err := se.db.GetNodeLastSeen()
	if err == nil {
		cutoff := time.Now().Add(-staleNodeWindow).Unix()
		for node := range nodes {
			if seen, ok := lastSeen[node]; ok && seen < cutoff {
				delete(nodes, node)
			}
		}
	}

	for node := range nodes {
		if node == se.fullCallsign() {
			continue // Don't report our own bloom filter
		}

		ids, err := se.db.GetAllMessageIDs(node)
		if err != nil {
			continue
		}

		// Filter size is derived from the message count so it is the same
		// on both ends (the filter is merged with a filter the peer sent).
		filterSize := gosync.ComputeOptimalSize(len(ids))
		if stored, err := se.db.GetFilterSize(node); err == nil && stored != filterSize {
			se.db.SetFilterSize(node, filterSize)
		}

		se.syncState.mu.Lock()
		_, known := se.syncState.localBF[node]
		firstTime := !known
		se.syncState.mu.Unlock()

		if len(ids) == 0 {
			// We know this node but hold none of its messages. Advertise an
			// empty filter once (on the first exchange after startup) so the
			// peer can see that it is missing our messages for that node.
			if firstTime {
				bloomFull[node] = base64.StdEncoding.EncodeToString(make([]byte, emptyFilterSize))
				se.logger.Debug("sent empty bloom filter", "node", node)
			}
			continue
		}

		// Check if filter needs resizing (adaptive sizing)
		se.syncState.mu.RLock()
		bf, ok := se.syncState.localBF[node]
		se.syncState.mu.RUnlock()
		if ok && bf.ShouldResize(len(ids)) {
			newSize := gosync.ComputeOptimalSize(len(ids))
			if newSize != filterSize {
				se.db.SetFilterSize(node, newSize)
				filterSize = newSize
				se.logger.Info("resized bloom filter", "node", node, "size_bytes", newSize, "msg_count", len(ids))
			}
		}

		// Build (or refresh) OUR cumulative bloom filter for this node. This
		// is what we advertise to peers, so it must contain every message ID
		// we hold for this node.
		se.syncState.mu.Lock()
		localBF, ok := se.syncState.localBF[node]
		if !ok || localBF.SizeBytes() != filterSize {
			localBF = gosync.NewBloomFilter(filterSize)
			se.syncState.localBF[node] = localBF
		}
		for _, id := range ids {
			localBF.Add(id[:])
		}
		se.syncState.mu.Unlock()

		// If this is the first time we're building a bloom filter for this node
		// (e.g., after a restart), send a full bloom filter so the remote peer
		// learns about ALL our messages for this node, not just new ones.
		effectiveSendFull := sendFull || firstTime

		if effectiveSendFull {
			// Full sync: send complete filter, reset delta sequence
			bloomFull[node] = base64.StdEncoding.EncodeToString(localBF.ToBytes())
			se.syncState.mu.Lock()
			se.syncState.deltaSeq[node] = 0
			se.syncState.mu.Unlock()
			se.logger.Debug("sent full bloom filter", "node", node, "size", filterSize, "msg_count", len(ids), "first_time", firstTime)
		} else {
			// Delta sync: compute new messages since last delta
			lastDeltaSeq, _ := se.db.GetLastDeltaSeq(node)
			newIDs, err := se.db.GetMessageIDsSince(node, lastDeltaSeq)
			if err != nil {
				se.logger.Error("failed to get message IDs since delta", "node", node, "err", err)
				newIDs = [][6]byte{}
			}

			if len(newIDs) > 0 {
				// Create delta filter with same size as cumulative
				deltaBF := gosync.NewBloomFilter(filterSize)
				for _, id := range newIDs {
					deltaBF.Add(id[:])
				}

				bloomDelta[node] = base64.StdEncoding.EncodeToString(deltaBF.ToBytes())

				se.syncState.mu.Lock()
				se.syncState.deltaSeq[node]++
				deltaSeq[node] = se.syncState.deltaSeq[node]
				se.syncState.mu.Unlock()

				se.db.SetLastDeltaSeq(node, se.syncState.deltaSeq[node])
				// Mark these messages with the delta sequence so we don't include them again
				if err := se.db.SetMessageDeltaSeq(newIDs, se.syncState.deltaSeq[node]); err != nil {
					se.logger.Error("failed to set message delta_seq", "node", node, "err", err)
				}

				// Store delta for REQ fallback (map by delta_seq, max 100 entries)
				deltaBytes := deltaBF.ToBytes()
				se.syncState.mu.Lock()
				if se.syncState.deltaHistory[node] == nil {
					se.syncState.deltaHistory[node] = make(map[uint64][][]byte)
				}
				se.syncState.deltaHistory[node][se.syncState.deltaSeq[node]] = [][]byte{deltaBytes}
				// Keep only last 100 delta sequences
				if len(se.syncState.deltaHistory[node]) > 100 {
					// Find and delete oldest entry
					var oldestSeq uint64 = math.MaxUint64
					for seq := range se.syncState.deltaHistory[node] {
						if seq < oldestSeq {
							oldestSeq = seq
						}
					}
					delete(se.syncState.deltaHistory[node], oldestSeq)
				}
				se.syncState.mu.Unlock()

				se.logger.Debug("sent delta bloom filter", "node", node, "seq", se.syncState.deltaSeq[node], "new_msgs", len(newIDs))
			}
			// No new messages: do NOT bump the delta sequence. The sequence
			// has to stay contiguous, otherwise the peer sees a gap on the
			// next real delta and asks for deltas that were never sent.
		}
	}

	return bloomFull, bloomDelta, deltaSeq
}

// ProcessFullBloomFilter handles a full bloom filter from a remote peer.
func (se *SyncEngine) ProcessFullBloomFilter(fromPeer, node, bloomB64 string) {
	se.recordActivity(time.Now())
	se.convergence.mu.Lock()
	se.convergence.lastBloomRx[fromPeer] = time.Now()
	se.convergence.mu.Unlock()

	bloomBytes, err := base64.StdEncoding.DecodeString(bloomB64)
	if err != nil {
		se.logger.Warn("failed to decode full bloom filter", "node", node, "err", err)
		return
	}
	if len(bloomBytes) == 0 {
		// An empty filter means "I know this node but hold none of its
		// messages". Use a small zeroed filter so the membership test works
		// (a zero length filter would divide by zero when hashing).
		bloomBytes = make([]byte, emptyFilterSize)
	}

	remoteBloom := gosync.NewBloomFilter(len(bloomBytes))
	remoteBloom.FromBytes(bloomBytes)

	// Find messages we have that remote doesn't
	ourIDs, err := se.db.GetMessageIDsNewestFirst(node)
	if err != nil {
		se.logger.Warn("failed to get message IDs for node", "node", node, "err", err)
		return
	}

	// Find messages we have that remote doesn't
	var missingIDs [][6]byte
	for _, id := range ourIDs {
		if !remoteBloom.Test(id[:]) {
			missingIDs = append(missingIDs, id)
		}
	}

	if len(missingIDs) > 0 {
		se.logger.Debug("found messages remote is missing", "node", node, "count", len(missingIDs), "peer", fromPeer)
		se.pushMessagesForIDs(fromPeer, node, missingIDs)
	}

	// The cumulative filter tracks what the REMOTE knows about this node.
	// It uses the size the peer used so incoming deltas can be merged into
	// it (the merge requires identical sizes).
	filterSize := remoteBloom.SizeBytes()
	if filterSize <= 0 {
		filterSize = defaultFilterSize
	}
	if stored, err := se.db.GetFilterSize(node); err == nil && stored != filterSize {
		se.db.SetFilterSize(node, filterSize)
	}

	se.syncState.mu.Lock()
	cumBF, ok := se.syncState.cumulativeBF[node]
	if !ok || cumBF.SizeBytes() != filterSize {
		cumBF = gosync.NewBloomFilter(filterSize)
		se.syncState.cumulativeBF[node] = cumBF
	}
	if remoteBloom.SizeBytes() == cumBF.SizeBytes() {
		cumBF.Merge(remoteBloom)
	}
	se.syncState.expectedDelta[node] = 1 // Next delta we expect is 1
	se.syncState.mu.Unlock()
}

// ProcessDeltaBloomFilter handles a delta bloom filter from a remote peer.
func (se *SyncEngine) ProcessDeltaBloomFilter(fromPeer, node, deltaB64 string, deltaSeq uint64) {
	se.recordActivity(time.Now())
	se.convergence.mu.Lock()
	se.convergence.lastBloomRx[fromPeer] = time.Now()
	se.convergence.mu.Unlock()

	se.syncState.mu.Lock()
	expectedSeq := se.syncState.expectedDelta[node]
	se.syncState.mu.Unlock()

	if deltaSeq == 0 {
		// Peer reset their delta sequence (sent full sync)
		se.syncState.mu.Lock()
		se.syncState.expectedDelta[node] = 1
		se.syncState.mu.Unlock()
		return
	}

	if deltaSeq < expectedSeq {
		// Stale delta, ignore
		se.logger.Debug("received stale delta", "node", node, "got", deltaSeq, "expected", expectedSeq)
		return
	}

	if expectedSeq == 0 {
		// We never received a full filter from this peer (it was probably
		// lost). Accept this delta as the new baseline instead of asking
		// for deltas that were never sent.
		se.logger.Debug("no baseline for node, accepting delta", "node", node, "seq", deltaSeq)
		se.mergeDeltaBloomFilter(fromPeer, node, deltaB64)
		se.syncState.mu.Lock()
		se.syncState.expectedDelta[node] = deltaSeq + 1
		se.syncState.mu.Unlock()
		return
	}

	if deltaSeq > expectedSeq {
		// Gap detected! Request missing deltas
		se.logger.Info("delta sequence gap detected", "node", node, "expected", expectedSeq, "got", deltaSeq)
		se.requestMissingDeltas(fromPeer, node, expectedSeq, deltaSeq-1)
		// We'll process this delta after we get the missing ones
		return
	}

	// Delta sequence matches expected - merge it
	se.mergeDeltaBloomFilter(fromPeer, node, deltaB64)

	se.syncState.mu.Lock()
	se.syncState.expectedDelta[node] = deltaSeq + 1
	se.syncState.mu.Unlock()
}

// mergeDeltaBloomFilter merges a delta bloom filter into our cumulative filter.
func (se *SyncEngine) mergeDeltaBloomFilter(fromPeer, node, deltaB64 string) {
	deltaBytes, err := base64.StdEncoding.DecodeString(deltaB64)
	if err != nil {
		se.logger.Warn("failed to decode delta bloom filter", "node", node, "err", err)
		return
	}

	deltaBF := gosync.NewBloomFilter(len(deltaBytes))
	deltaBF.FromBytes(deltaBytes)

	// Merge into cumulative filter
	se.syncState.mu.Lock()
	cumBF, ok := se.syncState.cumulativeBF[node]
	if !ok {
		cumBF = gosync.NewBloomFilter(len(deltaBytes))
		se.syncState.cumulativeBF[node] = cumBF
	}
	se.syncState.mu.Unlock()

	// Check if filter sizes match before merging. The peer may have grown
	// its filter, so rebuild the cumulative at the new size instead of
	// dropping the delta.
	if cumBF.SizeBytes() != deltaBF.SizeBytes() {
		se.logger.Debug("bloom filter size changed, rebuilding cumulative", "node", node,
			"cum_size", cumBF.SizeBytes(), "delta_size", deltaBF.SizeBytes())
		cumBF = gosync.NewBloomFilter(deltaBF.SizeBytes())
		se.syncState.mu.Lock()
		se.syncState.cumulativeBF[node] = cumBF
		se.syncState.mu.Unlock()
	}

	cumBF.Merge(deltaBF)

	// Now check if we have messages the remote is missing (based on updated cumulative filter)
	se.ProcessFullBloomFilter(fromPeer, node, base64.StdEncoding.EncodeToString(cumBF.ToBytes()))
}

// requestMissingDeltas sends a REQ frame asking for missing delta sequence ranges.
func (se *SyncEngine) requestMissingDeltas(fromPeer, node string, startSeq, endSeq uint64) {
	req := &protocol.REQ{
		FromNode:   se.fullCallsign(),
		TargetNode: node,
		MissingDeltas: []protocol.DeltaGap{
			{Node: node, StartSeq: startSeq, EndSeq: endSeq},
		},
	}

	frameData, err := json.Marshal(req.ToDict())
	if err != nil {
		se.logger.Error("failed to marshal REQ for missing deltas", "err", err)
		return
	}
	delay := se.timing.CalculateSyncDelay()
	se.frameTx.NotifyTransmission("REQ", string(frameData), delay.Seconds())
	se.logger.Debug("sent REQ for missing deltas", "target", node, "range", fmt.Sprintf("%d-%d", startSeq, endSeq), "to", fromPeer)
}

// channelPhase returns a per node offset (up to one minute) derived from
// the callsign.
//
// The radio is half duplex and there is no carrier sensing, so two nodes
// that send their heartbeat at the same moment talk over each other and
// both frames are lost. Giving every node its own phase spreads the
// heartbeats out over time.
func (se *SyncEngine) channelPhase() time.Duration {
	h := fnv.New32a()
	h.Write([]byte(se.fullCallsign()))
	// Knuth's multiplicative hash spreads neighbouring callsigns (K3DEP-1
	// and K3DEP-2 for example) over the whole minute.
	mixed := (h.Sum32() * 2654435761) % 60
	return time.Duration(mixed) * time.Second
}

// queueSVEC marshals and queues a sync frame for transmission.
func (se *SyncEngine) queueSVEC(svec *protocol.SVEC, delay time.Duration) error {
	frameData, err := json.Marshal(svec.ToDict())
	if err != nil {
		return err
	}
	return se.frameTx.NotifyTransmission("SVEC", string(frameData), delay.Seconds())
}

// HandleREQ handles incoming REQ frames (requests for missing messages/deltas).
func (se *SyncEngine) HandleREQ(req *protocol.REQ) {
	se.recordActivity(time.Now())
	se.convergence.mu.Lock()
	se.convergence.lastBloomRx[req.FromNode] = time.Now()
	se.convergence.mu.Unlock()

	// Handle missing delta requests
	if len(req.MissingDeltas) > 0 {
		se.handleMissingDeltasREQ(req.FromNode, req.MissingDeltas)
		se.recordActivity(time.Now().Add(30 * time.Second))
		se.convergence.mu.Lock()
		se.convergence.lastBloomRx[req.FromNode] = time.Now().Add(30 * time.Second)
		se.convergence.mu.Unlock()
		return
	}

	// Handle message ID-based requests
	if len(req.MessageIDs) > 0 {
		se.pushMessagesForIDs(req.FromNode, req.TargetNode, req.MessageIDs)
		se.recordActivity(time.Now().Add(30 * time.Second))
		se.convergence.mu.Lock()
		se.convergence.lastBloomRx[req.FromNode] = time.Now().Add(30 * time.Second)
		se.convergence.mu.Unlock()
		return
	}

	// No valid request type
	se.logger.Debug("received REQ with no valid request type")
}

// handleMissingDeltasREQ responds to a REQ for missing delta bloom filters.
func (se *SyncEngine) handleMissingDeltasREQ(fromPeer string, missingDeltas []protocol.DeltaGap) {
	for _, gap := range missingDeltas {
		node := gap.Node

		se.syncState.mu.RLock()
		history, ok := se.syncState.deltaHistory[node]
		se.syncState.mu.RUnlock()

		if !ok {
			se.logger.Debug("no delta history for node", "node", node)
			continue
		}

		for seq := gap.StartSeq; seq <= gap.EndSeq; seq++ {
			se.syncState.mu.RLock()
			deltaBytesList, ok := history[seq]
			se.syncState.mu.RUnlock()

			if ok && len(deltaBytesList) > 0 {
				// Use the first filter for this sequence (typically just one)
				deltaBytes := deltaBytesList[0]
				deltaB64 := base64.StdEncoding.EncodeToString(deltaBytes)

				// Send delta bloom filter directly (not via SVEC to avoid recursion)
				svec := &protocol.SVEC{
					FromNode:   se.fullCallsign(),
					BloomDelta: map[string]string{node: deltaB64},
					DeltaSeq:   map[string]uint64{node: seq},
				}

				frameData, err := json.Marshal(svec.ToDict())
				if err != nil {
					se.logger.Error("failed to marshal delta SVEC", "err", err)
					continue
				}
				delay := se.timing.CalculateSyncDelay()
				se.frameTx.NotifyTransmission("SVEC", string(frameData), delay.Seconds())
				se.logger.Debug("sent missing delta bloom filter", "target", node, "seq", seq, "to", fromPeer)
			} else {
				se.logger.Debug("missing delta not in history", "node", node, "seq", seq)
			}
		}
	}
}

// pushMissingToPeers compares the messages we hold with what each peer is
// known to have and pushes whatever the peer is missing.
func (se *SyncEngine) pushMissingToPeers() {
	known, err := se.db.GetKnownNodes()
	if err != nil {
		return
	}

	clock, err := se.db.GetVectorClock()
	if err != nil {
		return
	}

	// Only push to peers we heard from recently. Pushing to a node that
	// is long gone just wastes airtime.
	lastSeen, err := se.db.GetNodeLastSeen()
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleNodeWindow).Unix()

	for _, peer := range known {
		if peer == se.fullCallsign() {
			continue
		}
		if seen, ok := lastSeen[peer]; ok && seen < cutoff {
			continue
		}
		for node := range clock {
			// Skip if the node in question is the same as the peer. We don't
			// push messages for our own node to ourselves, and we certainly
			// don't push messages the peer originally sent us back to them.
			// The peer already has their own messages; we only push messages
			// WE authored (node == our callsign) that they are missing.
			if node == peer {
				continue
			}

			se.syncState.mu.RLock()
			cumBF, ok := se.syncState.cumulativeBF[node]
			se.syncState.mu.RUnlock()
			if !ok || cumBF == nil {
				// We do not know yet what this peer has.
				continue
			}

			ourIDs, err := se.db.GetMessageIDsNewestFirst(node)
			if err != nil || len(ourIDs) == 0 {
				continue
			}

			var missingIDs [][6]byte
			for _, id := range ourIDs {
				if !cumBF.Test(id[:]) {
					missingIDs = append(missingIDs, id)
				}
			}
			if len(missingIDs) > 0 {
				se.logger.Debug("peer is missing messages", "peer", peer, "node", node, "count", len(missingIDs))
				se.pushMessagesForIDs(peer, node, missingIDs)
			}
		}
	}
}

// pushMessagesForIDs sends specific messages by ID to a target node.
//
// The messages are queued as MSG frames; the transmission loop takes care of
// fragmenting them if they are too large for a single radio frame. That
// keeps a single fragmentation path and avoids nested fragments.
//
// Pushes are throttled: a message is not pushed to the same peer again
// within pushRetryInterval. Without the throttle a peer that never
// acknowledges the message makes us re-push it on every sync round, which
// floods the channel with the same fragments forever.
func (se *SyncEngine) pushMessagesForIDs(toNode, fromNode string, messageIDs [][6]byte) {
	msgs, err := se.db.GetMessagesByIDs(messageIDs)
	if err != nil || len(msgs) == 0 {
		return
	}

	// GetMessagesByIDs returns the rows in table order, not in the order
	// they were requested. Restore the requested order (newest first) so
	// recent messages are not starved by an old backlog.
	byID := make(map[string]*storage.MessageRow, len(msgs))
	for _, msg := range msgs {
		byID[msg.ID] = msg
	}
	ordered := make([]*storage.MessageRow, 0, len(msgs))
	for _, id := range messageIDs {
		if msg, ok := byID[protocol.IDToHex(id)]; ok {
			ordered = append(ordered, msg)
		}
	}
	msgs = ordered

	now := time.Now()

	se.pushState.mu.Lock()
	hist, ok := se.pushState.pushHistory[toNode]
	if !ok {
		hist = make(map[string]*pushRecord)
		se.pushState.pushHistory[toNode] = hist
	}
	for id, rec := range hist {
		if now.Sub(rec.last) > pushRetryMax {
			delete(hist, id)
		}
	}

	var toPush []*storage.MessageRow
	for _, msg := range msgs {
		if rec, pushed := hist[msg.ID]; pushed {
			// Back off exponentially between attempts.
			wait := pushRetryBase
			for i := 1; i < rec.attempts; i++ {
				wait *= 2
				if wait > pushRetryMax {
					wait = pushRetryMax
					break
				}
			}
			if now.Sub(rec.last) < wait {
				continue
			}
		}
		toPush = append(toPush, msg)
		if len(toPush) >= maxPushPerRound {
			break
		}
	}
	se.pushState.mu.Unlock()

	if len(toPush) == 0 {
		return
	}

	se.logger.Info("pushing messages to peer", "peer", toNode, "node", fromNode, "count", len(toPush))

	for i, msg := range toPush {
		msgFrame := se.messageRowToFrame(msg)
		if msgFrame == nil {
			continue
		}

		frameData, err := json.Marshal(msgFrame.ToDict())
		if err != nil {
			se.logger.Error("failed to marshal message frame", "err", err)
			continue
		}

		// Backlog messages wait longer than live traffic and are spread out
		// over time. A catch up burst would otherwise fill the channel and
		// collide with the peer (there is no carrier sensing on the radio).
		delay := backlogPushDelay + time.Duration(i)*backlogPushSpacing +
			se.timing.CalculateRebroadcastDelay()
		if err := se.frameTx.NotifyTransmission("MSG", string(frameData), delay.Seconds()); err != nil {
			se.logger.Error("failed to queue message for push", "err", err)
			continue
		}

		se.pushState.mu.Lock()
		rec, ok := se.pushState.pushHistory[toNode][msg.ID]
		if !ok {
			rec = &pushRecord{}
			se.pushState.pushHistory[toNode][msg.ID] = rec
		}
		rec.last = now
		rec.attempts++
		se.pushState.mu.Unlock()
	}
}

// messageRowToFrame converts a stored message row to a protocol.MSG frame.
func (se *SyncEngine) messageRowToFrame(msg *storage.MessageRow) *protocol.MSG {
	fromNode := msg.FromNode
	var author string
	if msg.Author != nil && *msg.Author != "" {
		fromNode = *msg.Author
		author = *msg.Author
	}

	msgID, err := protocol.IDFromHex(msg.ID)
	if err != nil {
		return nil
	}

	var replyTo *[6]byte
	if msg.ReplyTo != nil && *msg.ReplyTo != "" {
		replyID, err := protocol.IDFromHex(*msg.ReplyTo)
		if err == nil {
			replyTo = &replyID
		}
	}

	var seq *int
	if msg.Seq != nil {
		s := *msg.Seq
		seq = &s
	}

	ts, err := protocol.ParseTimestamp(msg.Timestamp)
	if err != nil {
		return nil
	}

	return &protocol.MSG{
		ID:       msgID,
		FromNode: fromNode,
		Time:     ts,
		Channel:  msg.Channel,
		Body:     msg.Body,
		Seq:      seq,
		Author:   author,
		ReplyTo:  replyTo,
	}
}

// pushMessagesForGap sends messages for a specific node in a gap range to a target node (legacy).
func (se *SyncEngine) pushMessagesForGap(toNode, fromNode string, startSeq, endSeq uint64) {
	// Implementation similar to pushMessagesForIDs but for sequence ranges
}
