package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dougsko/rfmpd/internal/api"
	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/encoding"
	"github.com/dougsko/rfmpd/internal/network"
	"github.com/dougsko/rfmpd/internal/protocol"
	"github.com/dougsko/rfmpd/internal/storage"
	gosync "github.com/dougsko/rfmpd/internal/sync"
)

type Daemon struct {
	Config       *config.Config
	ConfigPath   string
	DB           *storage.Database
	Direwolf     *network.DirewolfClient
	Timing       *gosync.Timing
	Fragmenter   *protocol.Fragmenter
	Logger       *slog.Logger
	txCh         chan struct{}
	Encoder      encoding.Encoder

	startTime     time.Time
	apiServer     APIBroadcaster
	lastReceived  time.Time // last time any frame (MSG/FRAG/SVEC/REQ) was received; used for backoff

	// Delta sync state
	deltaSeq       map[string]uint64            // node -> current delta sequence number
	expectedDelta  map[string]uint64            // node -> next expected delta seq from each peer
	cumulativeBF   map[string]*gosync.BloomFilter // node -> cumulative bloom filter
	deltaHistory   map[string][][]byte          // node -> ring buffer of recent delta filters (for REQ fallback)
	fullSyncCounter int                          // counts SVECs since last full sync
	fullSyncInterval int                         // send full bloom filter every N SVECs
}

type APIBroadcaster interface {
	BroadcastMessage(data map[string]interface{})
}

func New(cfg *config.Config, logger *slog.Logger) (*Daemon, error) {
	db, err := storage.Open(cfg.Storage.DatabasePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	direwolf := network.NewDirewolfClient(
		cfg.Network.DirewolfHost,
		cfg.Network.DirewolfPort,
		cfg.Node.Callsign,
		cfg.Node.SSID,
		time.Duration(cfg.Network.ReconnectInterval)*time.Second,
		logger,
	)

	timing := gosync.NewTiming(cfg.Timing.BaseDelay, cfg.Timing.Jitter)

	fragmenter := protocol.NewFragmenter(cfg.Protocol.FragmentThreshold)

	enc, ok := encoding.DefaultRegistry.GetByName(cfg.Protocol.PayloadEncoding)
	if !ok {
		return nil, fmt.Errorf("unknown payload encoding %q", cfg.Protocol.PayloadEncoding)
	}

	d := &Daemon{
		Config:           cfg,
		DB:               db,
		Direwolf:         direwolf,
		Timing:           timing,
		Fragmenter:       fragmenter,
		Logger:           logger,
		txCh:             make(chan struct{}, 1),
		startTime:        time.Now(),
		Encoder:          enc,
		deltaSeq:         make(map[string]uint64),
		expectedDelta:    make(map[string]uint64),
		cumulativeBF:     make(map[string]*gosync.BloomFilter),
		deltaHistory:     make(map[string][][]byte),
		fullSyncCounter:  0,
		fullSyncInterval: 60, // Full sync every 60 SVECs (~1 hour at 60s interval)
	}

	direwolf.OnFrame = d.handleReceivedFrame
	return d, nil
}

func (d *Daemon) SetAPIServer(s APIBroadcaster) {
	d.apiServer = s
}

func (d *Daemon) NotifyTransmission(frameType, frameData string, delaySeconds float64) error {
	if err := d.DB.QueueTransmission(frameType, frameData, delaySeconds); err != nil {
		return err
	}
	return nil
}
func (d *Daemon) Run(ctx context.Context) error {
	if !d.Config.Network.OfflineMode {
		go d.Direwolf.Run(ctx)
	}

	go d.transmissionLoop(ctx)
	go d.syncLoop(ctx)
	go d.cleanupLoop(ctx)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.DB.TxNotify():
				select {
				case d.txCh <- struct{}{}:
				default:
				}
			}
		}
	}()

	// ----- announce presence -----
	d.Logger.Info("RFMP daemon started, broadcasting SVEC")
	go d.broadcastSVEC()
	<-ctx.Done()
	d.DB.Close()
	return nil
}

func (d *Daemon) handleReceivedFrame(info []byte) {
	// Unwrap payload encoding if present (auto-detect raw vs encoded frames)
	payload := d.unwrapPayload(info)
	if payload == nil {
		d.Logger.Debug("Failed to unwrap payload")
		return
	}

	frame, err := protocol.Decode(payload)
	if err != nil {
		d.Logger.Debug("Failed to decode frame", "error", err)
		return
	}

	switch f := frame.(type) {
	case *protocol.MSG:
		d.handleMSG(f)
	case *protocol.FRAG:
		d.handleFRAG(f)
	case *protocol.SVEC:
		d.handleSVEC(f)
	case *protocol.REQ:
		d.handleREQ(f)
	}
}

func (d *Daemon) handleMSG(msg *protocol.MSG) {
	msgIDHex := protocol.IDToHex(msg.ID)

	isNew, err := d.DB.MarkSeenIfNew(msgIDHex, nil)
	if err != nil || !isNew {
		return
	}

	d.lastReceived = time.Now()

	var replyToStr *string
	if msg.ReplyTo != nil {
		s := protocol.IDToHex(*msg.ReplyTo)
		replyToStr = &s
	}

	var authorVal interface{}
	if msg.Author != "" {
		authorVal = msg.Author
	}
	msgData := map[string]interface{}{
		"id":        msgIDHex,
		"from_node": msg.FromNode,
		"author":    authorVal,
		"timestamp": protocol.FormatTimestamp(msg.Time),
		"channel":   msg.Channel,
		"reply_to":  replyToStr,
		"body":      msg.Body,
		"seq":       msg.Seq,
		"raw_frame": "",
	}

	if _, err := d.DB.SaveMessage(msgData); err != nil {
		d.Logger.Error("Failed to save message", "id", msgIDHex, "error", err)
	}

	if d.apiServer != nil {
		clientMsg := d.serializeForClient(msgData)
		d.apiServer.BroadcastMessage(clientMsg)
	}

	if msg.FromNode == d.fullCallsign() {
		return
	}

	delay := d.Timing.CalculateRebroadcastDelay()
	frags := d.Fragmenter.FragmentMessage(msg)
	if len(frags) > 0 {
		for i, frag := range frags {
			fragData, err := json.Marshal(frag.ToDict())
			if err != nil {
				d.Logger.Error("Failed to marshal fragment", "error", err)
				continue
			}
			fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
			if err := d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds()); err != nil {
				d.Logger.Error("Failed to queue fragment", "error", err)
			}
		}
	} else {
		frameData, err := json.Marshal(msg.ToDict())
		if err != nil {
			d.Logger.Error("Failed to marshal message", "error", err)
			return
		}
		if err := d.NotifyTransmission("MSG", string(frameData), delay.Seconds()); err != nil {
			d.Logger.Error("Failed to queue message", "error", err)
		}
	}
	if err := d.DB.MarkSeen(msgIDHex, nil, true); err != nil {
		d.Logger.Error("Failed to mark seen", "id", msgIDHex, "error", err)
	}
	d.DB.IncrementRebroadcastCount(msgIDHex)
}

func (d *Daemon) handleFRAG(frag *protocol.FRAG) {
	msgIDHex := protocol.IDToHex(frag.MessageID)
	idx := frag.Idx
	isNew, err := d.DB.MarkSeenIfNew(msgIDHex, &idx)
	if err != nil || !isNew {
		return
	}

	d.lastReceived = time.Now()

	d.DB.SaveFragment(msgIDHex, frag.Idx, frag.Total, frag.Data)

	_, reassembled := d.Fragmenter.AddFragment(frag)
	if reassembled != nil {
		d.handleMSG(reassembled)
	}
}

func (d *Daemon) handleSVEC(svec *protocol.SVEC) {
	d.lastReceived = time.Now()
	d.DB.MarkSeen(svec.FromNode, nil, false)
	d.DB.UpdateNodeSync(svec.FromNode)

	// Use bloom filters for message ID-based sync (new approach)
	if len(svec.BloomFull) > 0 {
		d.handleSVECBloom(svec)
		return
	}

	// Legacy sequence-based sync (for backward compatibility)
	ourClock, err := d.DB.GetVectorClock()
	if err != nil {
		return
	}

	// Build a merged set of all nodes to check
	nodesToCheck := make(map[string]int)
	for node, remoteSeq := range svec.Vector {
		nodesToCheck[node] = remoteSeq
	}
	// Add nodes we know about but the remote doesn't (implicit seq 0)
	for node := range ourClock {
		if _, ok := nodesToCheck[node]; !ok {
			nodesToCheck[node] = 0
		}
	}

	for node, remoteSeq := range nodesToCheck {
		if node == svec.FromNode {
			continue
		}

		ourSeq := ourClock[node]

		// If remote has higher sequence, we're missing messages - request them
		if remoteSeq > ourSeq {
			d.requestMessages(svec.FromNode, node, ourSeq)
			continue
		}

		// If we have higher sequence, push messages they don't have
		if ourSeq > remoteSeq {
			msgs, err := d.DB.GetMessagesAfterSeq(node, remoteSeq)
			if err != nil || len(msgs) == 0 {
				continue
			}
			for _, msg := range msgs {
				msgFrame := d.messageRowToFrame(msg)
				if msgFrame == nil {
					continue
				}

				delay := d.Timing.CalculateRebroadcastDelay()
				frags := d.Fragmenter.FragmentMessage(msgFrame)
				if len(frags) > 0 {
					for i, frag := range frags {
						fragData, err := json.Marshal(frag.ToDict())
						if err != nil {
							d.Logger.Error("failed to marshal fragment", "err", err)
							continue
						}
						fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
						d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds())
					}
				} else {
					frameData, err := json.Marshal(msgFrame.ToDict())
					if err != nil {
						d.Logger.Error("failed to marshal message frame", "err", err)
						continue
					}
					d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
				}
			}
		}
	}

	// Process gaps from remote SVEC - they're telling us what they're missing
	// If we have those messages, push them to the remote
	for node, gapRanges := range svec.Gaps {
		if node == d.fullCallsign() {
			continue // They're reporting gaps in our messages, not actionable
		}
		for _, gap := range gapRanges {
			// We have messages for this node in the gap range - push them to the remote
			d.pushMessagesForGap(svec.FromNode, node, gap.Start, gap.End)
		}
	}
}

// handleSVECBloom handles SVEC using bloom filters for message ID-based sync with delta support.
func (d *Daemon) handleSVECBloom(svec *protocol.SVEC) {
	// Process full bloom filters (legacy and periodic full sync)
	for node, bloomB64 := range svec.BloomFull {
		if node == d.fullCallsign() {
			continue // They're reporting our messages, not actionable
		}

		d.processFullBloomFilter(svec.FromNode, node, bloomB64)
	}

	// Process delta bloom filters (incremental sync)
	for node, deltaB64 := range svec.BloomDelta {
		if node == d.fullCallsign() {
			continue
		}

		deltaSeq := svec.DeltaSeq[node]
		d.processDeltaBloomFilter(svec.FromNode, node, deltaB64, deltaSeq)
	}

	// Also check legacy gaps for backward compat
	for node, gapRanges := range svec.Gaps {
		if node == d.fullCallsign() {
			continue
		}
		for _, gap := range gapRanges {
			d.pushMessagesForGap(svec.FromNode, node, gap.Start, gap.End)
		}
	}
}

// processFullBloomFilter handles a full bloom filter from a remote peer.
func (d *Daemon) processFullBloomFilter(fromPeer, node, bloomB64 string) {
	ourIDs, err := d.DB.GetAllMessageIDs(node)
	if err != nil || len(ourIDs) == 0 {
		return
	}

	bloomBytes, err := base64.StdEncoding.DecodeString(bloomB64)
	if err != nil {
		d.Logger.Debug("failed to decode full bloom filter", "node", node, "err", err)
		return
	}

	remoteBloom := gosync.NewBloomFilter(len(bloomBytes))
	remoteBloom.FromBytes(bloomBytes)

	// Find messages we have that remote doesn't
	var missingIDs [][6]byte
	for _, id := range ourIDs {
		if !remoteBloom.Test(id[:]) {
			missingIDs = append(missingIDs, id)
		}
	}

	if len(missingIDs) > 0 {
		d.Logger.Debug("found messages remote is missing (full)", "node", node, "count", len(missingIDs))
		d.requestMissingMessages(fromPeer, node, missingIDs)
	}

	// Initialize/reset cumulative filter and expected delta sequence
	d.cumulativeBF[node] = remoteBloom
	d.expectedDelta[node] = 1 // Next delta we expect is 1
}

// processDeltaBloomFilter handles a delta bloom filter from a remote peer.
func (d *Daemon) processDeltaBloomFilter(fromPeer, node, deltaB64 string, deltaSeq uint64) {
	expectedSeq := d.expectedDelta[node]

	if deltaSeq == 0 {
		// Peer reset their delta sequence (sent full sync)
		d.expectedDelta[node] = 1
		return
	}

	if deltaSeq < expectedSeq {
		// Stale delta, ignore
		d.Logger.Debug("received stale delta", "node", node, "got", deltaSeq, "expected", expectedSeq)
		return
	}

	if deltaSeq > expectedSeq {
		// Gap detected! Request missing deltas
		d.Logger.Info("delta sequence gap detected", "node", node, "expected", expectedSeq, "got", deltaSeq)
		d.requestMissingDeltas(fromPeer, node, expectedSeq, deltaSeq-1)
		// We'll process this delta after we get the missing ones
		return
	}

	// Delta sequence matches expected - merge it
	d.mergeDeltaBloomFilter(fromPeer, node, deltaB64)
	d.expectedDelta[node] = deltaSeq + 1
}

// mergeDeltaBloomFilter merges a delta bloom filter into our cumulative filter.
func (d *Daemon) mergeDeltaBloomFilter(fromPeer, node, deltaB64 string) {
	deltaBytes, err := base64.StdEncoding.DecodeString(deltaB64)
	if err != nil {
		d.Logger.Debug("failed to decode delta bloom filter", "node", node, "err", err)
		return
	}

	deltaBF := gosync.NewBloomFilter(len(deltaBytes))
	deltaBF.FromBytes(deltaBytes)

	// Merge into cumulative filter
	cumBF, ok := d.cumulativeBF[node]
	if !ok {
		cumBF = gosync.NewBloomFilter(len(deltaBytes))
		d.cumulativeBF[node] = cumBF
	}
	cumBF.Merge(deltaBF)

	// Now check if we have messages the remote is missing (based on updated cumulative filter)
	d.processFullBloomFilter(fromPeer, node, base64.StdEncoding.EncodeToString(cumBF.ToBytes()))
}

// requestMissingDeltas sends a REQ frame asking for missing delta sequence ranges.
func (d *Daemon) requestMissingDeltas(fromPeer, node string, startSeq, endSeq uint64) {
	req := &protocol.REQ{
		FromNode: d.fullCallsign(),
		TargetNode: node,
		MissingDeltas: []protocol.DeltaGap{
			{Node: node, StartSeq: startSeq, EndSeq: endSeq},
		},
	}

	frameData, err := json.Marshal(req.ToDict())
	if err != nil {
		d.Logger.Error("failed to marshal REQ for missing deltas", "err", err)
		return
	}
	delay := d.Timing.CalculateSyncDelay()
	d.NotifyTransmission("REQ", string(frameData), delay.Seconds())
	d.Logger.Debug("sent REQ for missing deltas", "target", node, "range", fmt.Sprintf("%d-%d", startSeq, endSeq), "to", fromPeer)
}

// requestMissingMessages sends a REQ frame with specific message IDs.
func (d *Daemon) requestMissingMessages(fromNode, targetNode string, messageIDs [][6]byte) {
	req := &protocol.REQ{
		FromNode:   d.fullCallsign(),
		TargetNode: targetNode,
		MessageIDs: messageIDs,
	}

	frameData, err := json.Marshal(req.ToDict())
	if err != nil {
		d.Logger.Error("failed to marshal REQ frame", "err", err)
		return
	}
	delay := d.Timing.CalculateSyncDelay()
	d.NotifyTransmission("REQ", string(frameData), delay.Seconds())
	d.Logger.Debug("sent REQ for specific message IDs", "target", targetNode, "count", len(messageIDs), "to", fromNode)
}

// pushMessagesForIDs sends specific messages by ID to a target node.
func (d *Daemon) pushMessagesForIDs(toNode, fromNode string, messageIDs [][6]byte) {
	msgs, err := d.DB.GetMessagesByIDs(messageIDs)
	if err != nil || len(msgs) == 0 {
		return
	}

	d.Logger.Debug("pushing messages by ID", "target", fromNode, "count", len(msgs), "to", toNode)

	for _, msg := range msgs {
		msgFrame := d.messageRowToFrame(msg)
		if msgFrame == nil {
			continue
		}

		delay := d.Timing.CalculateRebroadcastDelay()
		frags := d.Fragmenter.FragmentMessage(msgFrame)
		if len(frags) > 0 {
			for i, frag := range frags {
				fragData, err := json.Marshal(frag.ToDict())
				if err != nil {
					d.Logger.Error("failed to marshal fragment", "err", err)
					continue
				}
				fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
				d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds())
			}
		} else {
			frameData, err := json.Marshal(msgFrame.ToDict())
			if err != nil {
				d.Logger.Error("failed to marshal message frame", "err", err)
				continue
			}
			d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
		}
	}
}

// pushMessagesForGap sends messages for a specific node in a gap range to a target node (legacy).
func (d *Daemon) pushMessagesForGap(toNode, fromNode string, startSeq, endSeq int) {
	msgs, err := d.DB.GetMessagesAfterSeq(fromNode, startSeq-1)
	if err != nil || len(msgs) == 0 {
		return
	}

	d.Logger.Debug("pushing messages for gap", "target", fromNode, "range", fmt.Sprintf("%d-%d", startSeq, endSeq), "to", toNode, "count", len(msgs))

	for _, msg := range msgs {
		// Stop if we've passed the gap end
		if msg.Seq != nil && *msg.Seq > endSeq {
			break
		}

		msgFrame := d.messageRowToFrame(msg)
		if msgFrame == nil {
			continue
		}

		delay := d.Timing.CalculateRebroadcastDelay()
		frags := d.Fragmenter.FragmentMessage(msgFrame)
		if len(frags) > 0 {
			for i, frag := range frags {
				fragData, err := json.Marshal(frag.ToDict())
				if err != nil {
					d.Logger.Error("failed to marshal fragment", "err", err)
					continue
				}
				fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
				d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds())
			}
		} else {
			frameData, err := json.Marshal(msgFrame.ToDict())
			if err != nil {
				d.Logger.Error("failed to marshal message frame", "err", err)
				continue
			}
			d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
		}
	}
}

// requestMessages sends a REQ frame to ask a specific node for messages after a sequence (legacy).
func (d *Daemon) requestMessages(fromNode, targetNode string, afterSeq int) {
	req := &protocol.REQ{
		FromNode:   d.fullCallsign(),
		TargetNode: targetNode,
		AfterSeq:   afterSeq,
	}

	frameData, err := json.Marshal(req.ToDict())
	if err != nil {
		d.Logger.Error("failed to marshal REQ frame", "err", err)
		return
	}
	delay := d.Timing.CalculateSyncDelay()
	d.NotifyTransmission("REQ", string(frameData), delay.Seconds())
	d.Logger.Debug("sent REQ for messages", "target", targetNode, "after_seq", afterSeq, "to", fromNode)
}

func (d *Daemon) handleREQ(req *protocol.REQ) {
	d.lastReceived = time.Now()

	// New: handle missing delta requests
	if len(req.MissingDeltas) > 0 {
		d.handleMissingDeltasREQ(req.FromNode, req.MissingDeltas)

		// Extend activity window to prevent sync backoff during active REQ response
		d.lastReceived = time.Now().Add(30 * time.Second)
		return
	}

	// New: handle message ID-based requests
	if len(req.MessageIDs) > 0 {
		d.pushMessagesForIDs(req.FromNode, req.TargetNode, req.MessageIDs)

		// Extend activity window to prevent sync backoff during active REQ response
		d.lastReceived = time.Now().Add(30 * time.Second)
		return
	}

	// Legacy: handle sequence-based requests
	msgs, err := d.DB.GetMessagesAfterSeq(req.TargetNode, req.AfterSeq)
	if err != nil || len(msgs) == 0 {
		return
	}

	d.Logger.Debug("responding to REQ", "target", req.TargetNode, "after_seq", req.AfterSeq, "count", len(msgs))

	for _, msg := range msgs {
		msgFrame := d.messageRowToFrame(msg)
		if msgFrame == nil {
			continue
		}

		delay := d.Timing.CalculateRebroadcastDelay()
		frags := d.Fragmenter.FragmentMessage(msgFrame)
		if len(frags) > 0 {
			for i, frag := range frags {
				fragData, err := json.Marshal(frag.ToDict())
				if err != nil {
					d.Logger.Error("failed to marshal fragment", "err", err)
					continue
				}
				fragDelay := d.Timing.CalculateFragmentDelay(i, len(frags))
				d.NotifyTransmission("FRAG", string(fragData), delay.Seconds()+fragDelay.Seconds())
			}
		} else {
			frameData, err := json.Marshal(msgFrame.ToDict())
			if err != nil {
				d.Logger.Error("failed to marshal message frame", "err", err)
				continue
			}
			d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
		}
	}

	// Extend activity window to prevent sync backoff during active REQ response
	d.lastReceived = time.Now().Add(30 * time.Second)
}

// handleMissingDeltasREQ responds to a REQ for missing delta bloom filters.
func (d *Daemon) handleMissingDeltasREQ(fromPeer string, missingDeltas []protocol.DeltaGap) {
	for _, gap := range missingDeltas {
		node := gap.Node
		history := d.deltaHistory[node]

		for seq := gap.StartSeq; seq <= gap.EndSeq; seq++ {
			// Delta history is 0-indexed, delta seq starts at 1
			idx := int(seq) - 1
			if idx >= 0 && idx < len(history) {
				deltaBytes := history[idx]
				deltaB64 := base64.StdEncoding.EncodeToString(deltaBytes)

				// Send delta bloom filter directly (not via SVEC to avoid recursion)
				svec := &protocol.SVEC{
					FromNode:   d.fullCallsign(),
					BloomDelta: map[string]string{node: deltaB64},
					DeltaSeq:   map[string]uint64{node: uint64(seq)},
				}

				frameData, err := json.Marshal(svec.ToDict())
				if err != nil {
					d.Logger.Error("failed to marshal delta SVEC", "err", err)
					continue
				}
				delay := d.Timing.CalculateSyncDelay()
				d.NotifyTransmission("SVEC", string(frameData), delay.Seconds())
				d.Logger.Debug("sent missing delta bloom filter", "target", node, "seq", seq, "to", fromPeer)
			} else {
				d.Logger.Debug("missing delta not in history", "node", node, "seq", seq, "history_len", len(history))
			}
		}
	}
}

func (d *Daemon) transmissionLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.txCh:
		case <-time.After(1 * time.Second):
		}

		item, err := d.DB.GetNextTransmission()
		if err != nil {
			continue
		}

		if item == nil {
			continue
		}

		id := item["id"].(int64)
		frameType := item["frame_type"].(string)
		frameData := item["frame_data"].(string)

		var frameDict map[string]string
		if err := json.Unmarshal([]byte(frameData), &frameDict); err != nil {
			d.DB.MarkTransmitted(id)
			continue
		}

		var frame protocol.Frame
		switch frameType {
		case "MSG":
			frame, _ = protocol.MSGFromDict(frameDict)
		case "FRAG":
			frame, _ = protocol.FRAGFromDict(frameDict)
		case "SVEC":
			frame, _ = protocol.SVECFromDict(frameDict)
		case "REQ":
			frame, _ = protocol.REQFromDict(frameDict)
		default:
			d.DB.MarkTransmitted(id)
			continue
		}

		if frame == nil {
			d.DB.MarkTransmitted(id)
			continue
		}

		encoded, err := protocol.Encode(frame)
		if err != nil {
			d.Logger.Error("Failed to encode frame", "type", frameType, "error", err)
			d.DB.MarkTransmitted(id)
			continue
		}
		// Apply payload encoding if configured
		if d.Encoder != nil && d.Encoder.EncodingID() != 0x00 {
			wrapped, err := encoding.EncodeWithHeader(encoding.DefaultRegistry, d.Encoder.Name(), encoded)
			if err != nil {
				d.Logger.Error("Failed to apply payload encoding", "error", err)
				d.DB.MarkTransmitted(id)
				continue
			}
			encoded = wrapped
		}
		if err := d.Direwolf.SendFrame(encoded); err != nil {
			d.DB.MarkTransmissionFailed(id, 3)
			time.Sleep(1 * time.Second)
			continue
		}

		d.DB.MarkTransmitted(id)
		d.Timing.RecordTransmission()

		// Mark the message as transmitted if this was a MSG frame
		if frameType == "MSG" {
			if msgID, ok := frameDict["id"]; ok {
				d.DB.MarkMessageTransmitted(msgID)
			}
		}
	}
}

// syncLoop periodically broadcasts SVEC (the vector-clock heartbeat). It
// implements a received-activity-only exponential backoff: when no messages
// have been heard since the previous tick, the interval doubles (capped at
// 10 minutes). As soon as any inbound message arrives, the interval resets
// to the configured base cadence. Outbound chatter alone does NOT prevent
// backoff, so a node transmitting into silence will still slow its heartbeat.
func (d *Daemon) syncLoop(ctx context.Context) {
	baseInterval := time.Duration(d.Config.Sync.SyncInterval) * time.Second
	maxInterval := time.Duration(d.Config.Sync.MaxInterval) * time.Second
	if maxInterval <= 0 {
		maxInterval = 2 * time.Minute
	}
	if baseInterval <= 0 {
		baseInterval = time.Minute
	}
	if baseInterval > maxInterval {
		baseInterval = maxInterval
	}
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
			activity := d.lastReceived.After(lastSync)

			d.broadcastSVEC()
			lastSync = time.Now()

			if activity {
				if interval != baseInterval {
					d.Logger.Info("activity heard; restoring base sync interval",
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
					d.Logger.Info("no recent activity; backing off sync interval",
						"interval_sec", next.Seconds())
				}
				interval = next
			}
			ticker.Reset(interval)
		}
	}
}

func (d *Daemon) broadcastSVEC() {
	clock, err := d.DB.GetVectorClock()
	if err != nil {
		return
	}

	// Compute gaps for each node we know about (legacy)
	gaps := d.computeGaps(clock)

	// Determine if we should send full bloom filters
	sendFull := d.fullSyncCounter >= d.fullSyncInterval
	if sendFull {
		d.fullSyncCounter = 0
	}

	// Build bloom filters (full or delta) for message ID-based sync
	bloomFull, bloomDelta, deltaSeq := d.computeBloomFilters(clock, sendFull)

	svec := &protocol.SVEC{
		FromNode:    d.fullCallsign(),
		Vector:      clock,
		Gaps:        gaps,
		BloomFull:   bloomFull,
		BloomDelta:  bloomDelta,
		DeltaSeq:    deltaSeq,
	}

	frameData, err2 := json.Marshal(svec.ToDict())
	if err2 != nil {
		d.Logger.Error("failed to marshal SVEC", "err", err2)
		return
	}
	delay := d.Timing.CalculateSyncDelay()
	d.NotifyTransmission("SVEC", string(frameData), delay.Seconds())

	d.fullSyncCounter++
}

// computeBloomFilters builds bloom filters for each node's message IDs.
// If sendFull is true, generates full bloom filters and resets delta sequence.
// Otherwise generates delta bloom filters (new messages since last delta).
func (d *Daemon) computeBloomFilters(clock map[string]int, sendFull bool) (
	map[string]string, map[string]string, map[string]uint64) {

	bloomFull := make(map[string]string)
	bloomDelta := make(map[string]string)
	deltaSeq := make(map[string]uint64)

	for node := range clock {
		if node == d.fullCallsign() {
			continue // Don't report our own bloom filter
		}

		// Get optimal filter size from DB (adaptive sizing)
		filterSize, err := d.DB.GetFilterSize(node)
		if err != nil || filterSize <= 0 {
			filterSize = 1024
		}

		ids, err := d.DB.GetAllMessageIDs(node)
		if err != nil || len(ids) == 0 {
			continue
		}

		// Check if filter needs resizing (adaptive sizing)
		if bf, ok := d.cumulativeBF[node]; ok && bf.ShouldResize(len(ids)) {
			newSize := gosync.ComputeOptimalSize(len(ids))
			if newSize != filterSize {
				d.DB.SetFilterSize(node, newSize)
				filterSize = newSize
				d.Logger.Info("resized bloom filter", "node", node, "size_bytes", newSize, "msg_count", len(ids))
			}
		}

		// Build or get cumulative bloom filter
		cumBF, ok := d.cumulativeBF[node]
		if !ok || cumBF.SizeBytes() != filterSize {
			cumBF = gosync.NewBloomFilter(filterSize)
			for _, id := range ids {
				cumBF.Add(id[:])
			}
			d.cumulativeBF[node] = cumBF
		}

		if sendFull {
			// Full sync: send complete filter, reset delta sequence
			bloomFull[node] = base64.StdEncoding.EncodeToString(cumBF.ToBytes())
			d.deltaSeq[node] = 0
			deltaSeq[node] = 0
			d.Logger.Debug("sent full bloom filter", "node", node, "size", filterSize, "msg_count", len(ids))
		} else {
			// Delta sync: compute new messages since last delta
			lastDeltaSeq, _ := d.DB.GetLastDeltaSeq(node)
			newIDs := d.getNewMessageIDsSince(node, lastDeltaSeq)

			if len(newIDs) > 0 {
				// Create delta filter with same size as cumulative
				deltaBF := gosync.NewBloomFilter(filterSize)
				for _, id := range newIDs {
					deltaBF.Add(id[:])
				}

				bloomDelta[node] = base64.StdEncoding.EncodeToString(deltaBF.ToBytes())
				d.deltaSeq[node]++
				deltaSeq[node] = d.deltaSeq[node]
				d.DB.SetLastDeltaSeq(node, d.deltaSeq[node])

				// Store delta for REQ fallback (ring buffer of last 100)
				deltaBytes := deltaBF.ToBytes()
				d.deltaHistory[node] = append(d.deltaHistory[node], deltaBytes)
				if len(d.deltaHistory[node]) > 100 {
					d.deltaHistory[node] = d.deltaHistory[node][1:]
				}

				d.Logger.Debug("sent delta bloom filter", "node", node, "seq", d.deltaSeq[node], "new_msgs", len(newIDs))
			} else {
				// No new messages, still increment sequence for tracking
				d.deltaSeq[node]++
				deltaSeq[node] = d.deltaSeq[node]
				d.DB.SetLastDeltaSeq(node, d.deltaSeq[node])
			}
		}
	}

	return bloomFull, bloomDelta, deltaSeq
}

// getNewMessageIDsSince returns message IDs for a node received after the given delta sequence.
// Simplified: uses received_at timestamp as proxy since we don't track delta_seq per message.
// Returns all IDs if delta tracking is not precise.
func (d *Daemon) getNewMessageIDsSince(node string, sinceDeltaSeq uint64) [][6]byte {
	// For now, return all IDs (simplified).
	// In a more complete implementation, we'd track which messages were included in each delta.
	ids, _ := d.DB.GetAllMessageIDs(node)
	return ids
}

// computeGaps finds missing sequence ranges for each node in our database.
// Returns map[node][]GapRange where each GapRange is a missing contiguous range.
func (d *Daemon) computeGaps(clock map[string]int) map[string][]protocol.GapRange {
	gaps := make(map[string][]protocol.GapRange)

	for node := range clock {
		if node == d.fullCallsign() {
			continue // Don't report gaps for ourselves
		}

		seqs, err := d.DB.GetAllSequences(node)
		if err != nil || len(seqs) == 0 {
			continue
		}

		// Find contiguous ranges of missing sequences
		var missingRanges []protocol.GapRange
		expected := 1
		for _, seq := range seqs {
			if seq > expected {
				// Gap found: expected to seq-1
				missingRanges = append(missingRanges, protocol.GapRange{
					Start: expected,
					End:   seq - 1,
				})
			}
			expected = seq + 1
		}
		// Check for gap after the last sequence we have
		maxSeq := clock[node]
		if expected <= maxSeq {
			missingRanges = append(missingRanges, protocol.GapRange{
				Start: expected,
				End:   maxSeq,
			})
		}

		if len(missingRanges) > 0 {
			gaps[node] = missingRanges
		}
	}

	return gaps
}

func (d *Daemon) cleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.DB.CleanupSeenCache(3600)
			d.DB.CleanupTransmissionQueue()
			d.DB.CleanupOldFragments(3600)
			d.Fragmenter.CleanupExpired()
		}
	}
}

func (d *Daemon) fullCallsign() string {
	return d.Config.FullCallsign()
}

// API interface methods

func (d *Daemon) SendMessage(channel, body string, replyTo *string, author *string) (map[string]interface{}, error) {
	fromNode := d.fullCallsign()

	senderForID := fromNode
	if author != nil && *author != "" {
		senderForID = *author
	}

	now := time.Now()
	epoch := protocol.ToEpoch(now)
	msgID := protocol.GenerateMessageID(senderForID, epoch, body)
	msgIDHex := protocol.IDToHex(msgID)
	ts := protocol.FormatTimestamp(now)

	msgData := map[string]interface{}{
		"id":        msgIDHex,
		"from_node": fromNode,
		"author":    author,
		"timestamp": ts,
		"channel":   channel,
		"reply_to":  replyTo,
		"body":      body,
		"raw_frame": "",
	}

	_, seq, err := d.DB.SaveMessageWithSeq(msgData, fromNode)
	if err != nil {
		return nil, err
	}

	var authorStr string
	if author != nil {
		authorStr = *author
	}
	msg := &protocol.MSG{
		ID:       msgID,
		FromNode: fromNode,
		Time:     now.UTC(),
		Channel:  channel,
		Body:     body,
		Seq:      &seq,
		Author:   authorStr,
	}
	if replyTo != nil {
		replyID, err := protocol.IDFromHex(*replyTo)
		if err == nil {
			msg.ReplyTo = &replyID
		}
	}

	frags := d.Fragmenter.FragmentMessage(msg)
	if len(frags) > 0 {
		for i, frag := range frags {
			frameData, _ := json.Marshal(frag.ToDict())
			delay := d.Timing.CalculateFragmentDelay(i, len(frags))
			d.NotifyTransmission("FRAG", string(frameData), delay.Seconds())
		}
	} else {
		frameData, _ := json.Marshal(msg.ToDict())
		delay := d.Timing.CalculateDelay()
		d.NotifyTransmission("MSG", string(frameData), delay.Seconds())
	}

	d.DB.MarkSeen(msgIDHex, nil, false)

	if author != nil && *author != "" {
		d.DB.UpdateUserStats(*author)
	}

	result := d.serializeForClient(msgData)

	if d.apiServer != nil {
		d.apiServer.BroadcastMessage(result)
	}

	return result, nil
}

func (d *Daemon) GetStats() (map[string]interface{}, error) {
	uptime := time.Since(d.startTime).Seconds()
	msgCount, _ := d.DB.GetMessageCount()
	activeNodes, _ := d.DB.GetActiveNodes(3600)
	vectorClock, _ := d.DB.GetVectorClock()

	return map[string]interface{}{
		"uptime_seconds": uptime,
		"message_count":  msgCount,
		"active_nodes":   len(activeNodes),
		"vector_clock":   vectorClock,
		"timing":         d.Timing.GetStats(),
	}, nil
}

func (d *Daemon) GetConfig() (string, int, string) {
	return d.Config.Node.Callsign, d.Config.Node.SSID, d.fullCallsign()
}

func (d *Daemon) SetCallsign(callsign string, ssid int) error {
	d.Config.Node.Callsign = strings.ToUpper(callsign)
	d.Config.Node.SSID = ssid
	d.Direwolf.Callsign = d.Config.Node.Callsign
	d.Direwolf.SSID = ssid

	savePath := d.ConfigPath
	if savePath == "" {
		savePath = d.Config.LoadedFrom
	}
	if savePath != "" {
		if err := d.Config.SaveToFile(savePath); err != nil {
			d.Logger.Warn("Failed to persist config change", "error", err)
		}
	}
	return nil
}

func (d *Daemon) GetFullConfig() *config.Config {
	return d.Config
}

// SetPayloadEncoding updates the active payload encoder at runtime.
// It validates the encoding name, updates the daemon's Encoder field, and
// persists the change to the config file if a path is known.
func (d *Daemon) SetPayloadEncoding(name string) error {
	enc, ok := encoding.DefaultRegistry.GetByName(name)
	if !ok {
		return fmt.Errorf("unknown payload encoding %q", name)
	}
	d.Encoder = enc
	d.Config.Protocol.PayloadEncoding = name

	savePath := d.ConfigPath
	if savePath == "" {
		savePath = d.Config.LoadedFrom
	}
	if savePath != "" {
		if err := d.Config.SaveToFile(savePath); err != nil {
			d.Logger.Warn("Failed to persist payload encoding change", "error", err)
		}
	}
	return nil
}

func (d *Daemon) SaveConfig(cfg *config.Config) error {
	path := d.ConfigPath
	if path == "" {
		path = d.Config.LoadedFrom
	}
	if path == "" {
		return fmt.Errorf("no config file path known")
	}
	cfg.LoadedFrom = path
	if err := cfg.SaveToFile(path); err != nil {
		return err
	}
	// Apply the change to the in-memory config so GET /config and live
	// behavior reflect it immediately, even when no systemd restart happens
	// (e.g. running the binary directly instead of as a service).
	*d.Config = *cfg
	d.Direwolf.Callsign = d.Config.Node.Callsign
	d.Direwolf.SSID = d.Config.Node.SSID
	return nil
}

func (d *Daemon) IsConnected() bool {
	return d.Direwolf.IsConnected()
}

// GetLatestRelease calls the GitHub API to get information about the latest release.
func (d *Daemon) GetLatestRelease() *api.ReleaseInfo {
	req, err := http.NewRequest("GET", "https://api.github.com/repos/dougsko/rfmpd/releases/latest", nil)
	if err != nil {
		d.Logger.Error("Failed to create GitHub API request", "error", err)
		return nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rfmpd-update-checker")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		d.Logger.Error("GitHub API request failed", "error", err)
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		d.Logger.Error("GitHub API returned non-200", "status", resp.StatusCode)
		return nil
	}

	var release struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		d.Logger.Error("Failed to decode GitHub release response", "error", err)
		return nil
	}

	// Find the matching asset for current architecture
	arch := runtime.GOARCH
	// Normalize arm variants
	if arch == "arm" {
		arch = "armv7"
	}
	
	downloadURL := ""
	for _, asset := range release.Assets {
		if strings.Contains(asset.BrowserDownloadURL, arch) {
			downloadURL = asset.BrowserDownloadURL
			break
		}
	}
	if downloadURL == "" && len(release.Assets) > 0 {
		downloadURL = release.Assets[0].BrowserDownloadURL
	}

	return &api.ReleaseInfo{
		Version:     release.TagName,
		Name:        release.Name,
		Body:        release.Body,
		DownloadURL: downloadURL,
		PublishedAt: release.PublishedAt,
	}
}

// UpdateToLatestRelease downloads and installs the latest release binaries.
func (d *Daemon) UpdateToLatestRelease() error {
	latest := d.GetLatestRelease()
	if latest == nil || latest.DownloadURL == "" {
		return fmt.Errorf("could not get latest release download URL")
	}

	resp, err := http.Get(latest.DownloadURL)
	if err != nil {
		return fmt.Errorf("failed to download release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return fmt.Errorf("failed to download release: HTTP %d", resp.StatusCode)
	}

	// Create temp directory
	tempDir := filepath.Join(os.TempDir(), "rfmpd-update")
	os.RemoveAll(tempDir)
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}

	// Download tarball
	archive := filepath.Join(tempDir, "release.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		return fmt.Errorf("failed to create archive file: %w", err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("failed to copy download: %w", err)
	}
	f.Close()

	// Extract archive
	extractDir := filepath.Join(tempDir, "release")
	if err := os.MkdirAll(extractDir, 0755); err != nil {
		return fmt.Errorf("failed to create extract directory: %w", err)
	}
	cmd := exec.Command("tar", "-xzf", archive, "-C", extractDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("failed to extract archive: %w\noutput: %s", err, string(out))
	}

	// Replace binaries
	currentExe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %w", err)
	}

	// Determine the binary name based on current architecture
	binName := "rfmpd"
	if runtime.GOARCH == "arm" {
		binName = "rfmpd-armv7"
	} else if runtime.GOARCH == "arm64" {
		binName = "rfmpd-arm64"
	}

	rfmpdSrc := filepath.Join(extractDir, binName)
	rfmpdDisplaySrc := filepath.Join(extractDir, "rfmp-display")

	// Copy rfmpd binary using temp file + rename to avoid "text file busy"
	rfmpdData, err := os.ReadFile(rfmpdSrc)
	if err != nil {
		return fmt.Errorf("failed to read new rfmpd binary: %w", err)
	}
	tmpExe := currentExe + ".tmp"
	if err := os.WriteFile(tmpExe, rfmpdData, 0755); err != nil {
		return fmt.Errorf("failed to write temp rfmpd binary: %w", err)
	}
	if err := os.Rename(tmpExe, currentExe); err != nil {
		return fmt.Errorf("failed to rename rfmpd binary: %w", err)
	}

	// Copy rfmp-display binary using temp file + rename
	rfmpdDisplayData, err := os.ReadFile(rfmpdDisplaySrc)
	if err != nil {
		return fmt.Errorf("failed to read new rfmp-display binary: %w", err)
	}
	displayPath := filepath.Join(filepath.Dir(currentExe), "rfmp-display")
	tmpDisplay := displayPath + ".tmp"
	if err := os.WriteFile(tmpDisplay, rfmpdDisplayData, 0755); err != nil {
		return fmt.Errorf("failed to write temp rfmp-display binary: %w", err)
	}
	if err := os.Rename(tmpDisplay, displayPath); err != nil {
		return fmt.Errorf("failed to rename rfmp-display binary: %w", err)
	}

	// Cleanup temp dir
	os.RemoveAll(tempDir)

	return nil
}


func (d *Daemon) GetDB() interface{} {
	return d.DB
}

func (d *Daemon) messageRowToFrame(msg *storage.MessageRow) *protocol.MSG {
	id, err := protocol.IDFromHex(msg.ID)
	if err != nil {
		return nil
	}
	ts, err := protocol.ParseTimestamp(msg.Timestamp)
	if err != nil {
		return nil
	}
	var authorStr string
	if msg.Author != nil {
		authorStr = *msg.Author
	}
	frame := &protocol.MSG{
		ID:       id,
		FromNode: msg.FromNode,
		Time:     ts,
		Channel:  msg.Channel,
		Body:     msg.Body,
		Seq:      msg.Seq,
		Author:   authorStr,
	}
	if msg.ReplyTo != nil {
		replyID, err := protocol.IDFromHex(*msg.ReplyTo)
		if err == nil {
			frame.ReplyTo = &replyID
		}
	}
	return frame
}

func (d *Daemon) serializeForClient(msg map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{
		"id":        msg["id"],
		"from_node": msg["from_node"],
		"author":    msg["author"],
		"timestamp": msg["timestamp"],
		"channel":   msg["channel"],
		"reply_to":  msg["reply_to"],
		"body":      msg["body"],
	}

	if ra, ok := msg["received_at"]; ok {
		switch v := ra.(type) {
		case int64:
			result["received_at"] = time.Unix(v, 0).Format(time.RFC3339)
		default:
			result["received_at"] = time.Now().Format(time.RFC3339)
		}
	} else {
		result["received_at"] = time.Now().Format(time.RFC3339)
	}
	result["transmitted_at"] = nil
	return result
}

// unwrapPayload reverses payload encoding on inbound frames.
//
// Outbound frames are optionally wrapped as [encoding_id][encoded_payload]
// (see internal/encoding). To stay backward-compatible with peers that send
// raw protobuf, we detect those by their leading protobuf wire tag:
//   - 0x0a => field 1 (MSG), length-delimited
//   - 0x12 => field 2 (FRAG), length-delimited
//   - 0x1a => field 3 (SVEC), length-delimited
//   - 0x22 => field 4 (REQ), length-delimited
//
// If the first byte is one of those tags we treat the frame as raw; otherwise
// we assume it carries an encoding header and decode it.
func (d *Daemon) unwrapPayload(info []byte) []byte {
	if len(info) == 0 {
		return nil
	}
	switch info[0] {
	case 0x0a, 0x12, 0x1a, 0x22:
		// Raw protobuf frame — no encoding header.
		return info
	}
	decoded, err := encoding.DecodeWithHeader(encoding.DefaultRegistry, info)
	if err != nil {
		d.Logger.Debug("Failed to decode payload encoding", "error", err)
		return nil
	}
	return decoded
}
