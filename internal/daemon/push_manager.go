package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/protocol"
	"github.com/dougsko/rfmpd/internal/storage"
	gosync "github.com/dougsko/rfmpd/internal/sync"
)

// PushManager handles all push-related logic: pushLoop, pushMissingToPeers,
// pushMessagesForIDs, convergence detection, and retry logic.
type PushManager struct {
	cfg          *config.Config
	db           storage.Store
	timing       *gosync.Timing
	logger       *slog.Logger
	fullCallsign func() string
	frameTx      FrameTransmitter

	pushState   *PushState
	convergence *ConvergenceState
	syncState   *SyncState
}

// NewPushManager creates a new PushManager with the given dependencies.
func NewPushManager(
	cfg *config.Config,
	db storage.Store,
	timing *gosync.Timing,
	logger *slog.Logger,
	fullCallsign func() string,
	frameTx FrameTransmitter,
	syncState *SyncState,
	convergence *ConvergenceState,
	pushState *PushState,
) *PushManager {
	pm := &PushManager{
		cfg:          cfg,
		db:           db,
		timing:       timing,
		logger:       logger,
		fullCallsign: fullCallsign,
		frameTx:      frameTx,
		syncState:    syncState,
		convergence:  convergence,
		pushState:    pushState,
	}
	return pm
}

// Start runs the push loop until the context is cancelled.
func (pm *PushManager) Start(ctx context.Context) {
	ticker := time.NewTicker(pushCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pm.pushMissingToPeers()
		}
	}
}

// pushMissingToPeers compares the messages we hold with what each peer is
// known to have and pushes whatever the peer is missing.
//
// This runs on every pushCheckInterval instead of only when a bloom filter
// arrives. A peer that holds none of our messages has nothing new to
// report, so without this check we would only ever push the first batch.
//
// NOTE: the cumulative filter is tracked per node, not per peer. That is
// fine for a point to point link (one peer) but a node with several peers
// would need one filter per peer.
func (pm *PushManager) pushMissingToPeers() {
	known, err := pm.db.GetKnownNodes()
	if err != nil {
		return
	}

	clock, err := pm.db.GetVectorClock()
	if err != nil {
		return
	}

	// Only push to peers we heard from recently. Pushing to a node that
	// is long gone just wastes airtime.
	lastSeen, err := pm.db.GetNodeLastSeen()
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleNodeWindow).Unix()

	for _, peer := range known {
		if peer == pm.fullCallsign() {
			continue
		}
		if seen, ok := lastSeen[peer]; ok && seen < cutoff {
			continue
		}

		// Convergence check: if we received a bloom filter from this peer
		// recently (within 2 sync intervals) and we haven't pushed
		// anything recently, assume converged and skip to save airtime.
		pm.convergence.mu.Lock()
		lastBloom, ok := pm.convergence.lastBloomRx[peer]
		pm.convergence.mu.Unlock()
		if ok && time.Since(lastBloom) < 2*time.Minute {
			pm.pushState.mu.Lock()
			hist, pushed := pm.pushState.pushHistory[peer]
			recentPush := false
			if pushed {
				for _, rec := range hist {
					if time.Since(rec.last) < 2*time.Minute {
						recentPush = true
						break
					}
				}
			}
			pm.pushState.mu.Unlock()
			if !recentPush {
				pm.logger.Debug("peer converged, skipping push", "peer", peer)
				continue
			}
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

			pm.syncState.mu.RLock()
			peerBF, ok := pm.syncState.cumulativeBF[peer]
			var cumBF *gosync.BloomFilter
			if ok {
				cumBF, ok = peerBF[node]
			}
			pm.syncState.mu.RUnlock()
			if !ok || cumBF == nil {
				// We do not know yet what this peer has.
				continue
			}

			ourIDs, err := pm.db.GetMessageIDsNewestFirst(node)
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
				pm.logger.Debug("peer is missing messages", "peer", peer, "node", node, "count", len(missingIDs))
				pm.pushMessagesForIDs(peer, node, missingIDs)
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
func (pm *PushManager) pushMessagesForIDs(toNode, fromNode string, messageIDs [][6]byte) {
	msgs, err := pm.db.GetMessagesByIDs(messageIDs)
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

	pm.pushState.mu.Lock()
	hist, ok := pm.pushState.pushHistory[toNode]
	if !ok {
		hist = make(map[string]*pushRecord)
		pm.pushState.pushHistory[toNode] = hist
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
	pm.pushState.mu.Unlock()

	if len(toPush) == 0 {
		return
	}

	pm.logger.Info("pushing messages to peer", "peer", toNode, "node", fromNode, "count", len(toPush))

	for i, msg := range toPush {
		msgFrame := pm.messageRowToFrame(msg)
		if msgFrame == nil {
			continue
		}

		frameData, err := json.Marshal(msgFrame.ToDict())
		if err != nil {
			pm.logger.Error("failed to marshal message frame", "err", err)
			continue
		}

		// Backlog messages wait longer than live traffic and are spread out
		// over time. A catch up burst would otherwise fill the channel and
		// collide with the peer (there is no carrier sensing on the radio).
		delay := backlogPushDelay + time.Duration(i)*backlogPushSpacing +
			pm.timing.CalculateRebroadcastDelay()
		if err := pm.frameTx.NotifyTransmission("MSG", string(frameData), delay.Seconds()); err != nil {
			pm.logger.Error("failed to queue message for push", "err", err)
			continue
		}

		pm.pushState.mu.Lock()
		rec, ok := pm.pushState.pushHistory[toNode][msg.ID]
		if !ok {
			rec = &pushRecord{}
			pm.pushState.pushHistory[toNode][msg.ID] = rec
		}
		rec.last = now
		rec.attempts++
		pm.pushState.mu.Unlock()
	}
}

// messageRowToFrame converts a stored message row to a protocol.MSG frame.
func (pm *PushManager) messageRowToFrame(msg *storage.MessageRow) *protocol.MSG {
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
func (pm *PushManager) pushMessagesForGap(toNode, fromNode string, startSeq, endSeq uint64) {
	// Implementation similar to pushMessagesForIDs but for sequence ranges
}
