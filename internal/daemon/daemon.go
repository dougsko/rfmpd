package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	Config     *config.Config
	ConfigPath string
	DB         *storage.Database
	KISS       *network.KISSClient
	Timing     *gosync.Timing
	Fragmenter *protocol.Fragmenter
	Logger     *slog.Logger
	txCh       chan struct{}
	Encoder    encoding.Encoder
	frameCh    chan []byte

	startTime    time.Time
	apiServer    APIBroadcaster
	lastReceived time.Time // last time any frame (MSG/FRAG/SVEC/REQ) was received; used for backoff
	lastTransmit time.Time // last time a frame was handed to the TNC; keeps frames from bunching up

	// Delta sync state (protected by deltaMu)
	deltaMu          sync.RWMutex
	deltaSeq         map[string]uint64              // node -> current delta sequence number
	expectedDelta    map[string]uint64              // node -> next expected delta seq from each peer
	cumulativeBF     map[string]*gosync.BloomFilter // node -> what the PEER knows about this node
	localBF          map[string]*gosync.BloomFilter // node -> what WE know about this node
	deltaHistory     map[string]map[uint64][][]byte // node -> delta_seq -> filter bytes (for REQ fallback)
	fullSyncCounter  int                            // counts SVECs since last full sync
	fullSyncInterval int                            // send full bloom filter every N SVECs (configurable)

	// Push throttling (protected by pushMu): peer -> message id -> last push
	// time. Without this a peer that never acknowledges a message makes us
	// push it again on every sync round, which floods the channel.
	pushMu      sync.Mutex
	pushHistory map[string]map[string]*pushRecord

	// Convergence tracking: peer -> last time we received a bloom filter from them
	// Used to detect convergence and skip unnecessary pushes.
	convergenceMu sync.Mutex
	lastBloomRx   map[string]time.Time // peer -> last bloom filter received

	deferCount int // counts channel deferrals (log rate limiting)
}

// pushRecord remembers when a message was last pushed to a peer and how
// many times it was tried.
type pushRecord struct {
	last     time.Time
	attempts int
}

const (
	// defaultFilterSize is the canonical bloom filter size (bytes).
	defaultFilterSize = 1024
	// emptyFilterSize is the size of the compact "I know this node but hold
	// none of its messages" filter. It keeps the sync frame small while
	// still allowing the peer to detect that it is missing messages.
	emptyFilterSize = 16
	// pushRetryBase is how long we wait before pushing the same message to
	// the same peer again. The wait doubles with every attempt so a peer
	// that is unreachable does not keep the channel busy.
	pushRetryBase = 2 * time.Minute
	// pushRetryMax caps the retry wait.
	pushRetryMax = 15 * time.Minute
	// pushCheckInterval is how often the messages a peer is missing are
	// checked. It is independent of the sync interval so a message that
	// was lost on the air is retried even when the node is otherwise
	// quiet.
	pushCheckInterval = 60 * time.Second
	// maxPushPerRound caps how many messages we push to one peer in a
	// single sync round. Keep this low: every frame occupies the radio for
	// about five seconds and the modem cannot receive while it transmits,
	// so a burst of pushes makes the node deaf to its peer.
	maxPushPerRound = 3
	// channelGuardTime is how long we stay quiet after hearing a frame.
	// The radio is half duplex and the TNC does not carrier sense, so two
	// nodes that transmit at the same time lose each other's frames. It
	// also covers the time the modem needs to switch back to receive.
	channelGuardTime = 9 * time.Second
	// startupJitter spreads the first heartbeat over this window so two
	// nodes started at the same time do not broadcast over each other.
	startupJitter = 30 * time.Second
	// staleNodeWindow is how long we keep advertising a node we have not
	// heard from recently. Advertising stale nodes makes the sync frame
	// (and therefore the airtime) much larger for no benefit.
	staleNodeWindow = 6 * time.Hour
	// maxDeferTime is how long a frame may be held back while the channel
	// is busy. Without a limit the node that transmits the most could keep
	// the other one off the air forever.
	maxDeferTime = 30 * time.Second
	// txFrameTime is how long one radio frame occupies the channel
	// (modem73 long frame: 4.78s). Frames are not sent back to back so
	// the modem has time to receive in between.
	txFrameTime = 7 * time.Second
	// backlogPushDelay is the extra delay applied to messages that are
	// pushed to catch a peer up. Live traffic is queued with a much
	// shorter delay and therefore goes out first.
	backlogPushDelay = 15 * time.Second
	// backlogPushSpacing is the gap between two backlog messages so the
	// catch up traffic leaves room for normal traffic.
	backlogPushSpacing = 30 * time.Second
	// liveMessageJitter is the random delay added to a freshly posted
	// message before it is put on the air.
	liveMessageJitter = 10 * time.Second
	// rebroadcastJitter is the random delay added to a message that is
	// passed on to the rest of the network.
	rebroadcastJitter = 20 * time.Second
)

type APIBroadcaster interface {
	BroadcastMessage(data map[string]interface{})
}

func New(cfg *config.Config, logger *slog.Logger) (*Daemon, error) {
	db, err := storage.Open(cfg.Storage.DatabasePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	kiss := network.NewKISSClient(
		cfg.Network.KISSHost,
		cfg.Network.KISSPort,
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

	// Read full sync interval from config (default 60)
	fullSyncInterval := cfg.Sync.FullSyncInterval
	if fullSyncInterval <= 0 {
		fullSyncInterval = 60
	}

	d := &Daemon{
		Config:           cfg,
		DB:               db,
		KISS:             kiss,
		Timing:           timing,
		Fragmenter:       fragmenter,
		Logger:           logger,
		txCh:             make(chan struct{}, 1),
		startTime:        time.Now(),
		Encoder:          enc,
		deltaSeq:         make(map[string]uint64),
		expectedDelta:    make(map[string]uint64),
		cumulativeBF:     make(map[string]*gosync.BloomFilter),
		localBF:          make(map[string]*gosync.BloomFilter),
		deltaHistory:     make(map[string]map[uint64][][]byte),
		fullSyncCounter:  0,
		fullSyncInterval: fullSyncInterval,
		pushHistory:      make(map[string]map[string]*pushRecord),
		lastBloomRx:    make(map[string]time.Time),
	}

	// Drop anything left in the transmission queue from a previous run.
	// Stale queue entries (for example the remains of a runaway fragment
	// loop) would otherwise be transmitted on startup and waste airtime.
	if purged, err := db.PurgePendingTransmissions(); err == nil && purged > 0 {
		logger.Info("purged stale queued transmissions", "count", purged)
	}

	d.frameCh = make(chan []byte, 100)
	kiss.SetFrameChannel(d.frameCh)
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
	// Frame consumer goroutine: receives frames from KISS client and processes them.
	// Tied to the daemon context so it shuts down cleanly.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case frame, ok := <-d.frameCh:
				if !ok {
					return // channel closed
				}
				d.handleReceivedFrame(frame)
			}
		}
	}()

	if !d.Config.Network.OfflineMode {
		go d.KISS.Run(ctx)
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

	// ----- periodic catch up check -----
	// Runs independently of the sync heartbeat so a message that was lost
	// on the air is retried even while the node is otherwise quiet.
	go d.pushLoop(ctx)

	// ----- announce presence -----
	// The first heartbeat is delayed by a random amount so two nodes that
	// start at the same time do not broadcast over each other.
	firstDelay := d.channelPhase() + d.Timing.CalculateRandomDelay(startupJitter)
	d.Logger.Info("RFMP daemon started, broadcasting SVEC", "delay_sec", firstDelay.Seconds())
	go d.broadcastSVEC(firstDelay)

	<-ctx.Done()
	// Don't close d.frameCh here; both the KISS receiveLoop and this
	// consumer observe ctx.Done() and exit cleanly. Closing would race
	// with receiveLoop's send and panic.
	d.DB.Close()
	return nil
}

func (d *Daemon) handleReceivedFrame(info []byte) {
	// Unwrap payload encoding if present (auto-detect raw vs encoded frames)
	payload := d.unwrapPayload(info)
	if payload == nil {
		d.Logger.Debug("Failed to unwrap payload", "len", len(info))
		return
	}

	frame, err := protocol.Decode(payload)
	if err != nil {
		d.Logger.Debug("Failed to decode frame", "error", err, "payload_len", len(payload))
		return
	}

	switch f := frame.(type) {
	case *protocol.MSG:
		d.Logger.Debug("Received frame", "type", "MSG", "from", f.FromNode, "id", protocol.IDToHex(f.ID))
		d.handleMSG(f)
	case *protocol.FRAG:
		d.Logger.Debug("Received frame", "type", "FRAG", "msg_id", protocol.IDToHex(f.MessageID),
			"idx", f.Idx, "total", f.Total, "len", len(f.Data))
		d.handleFRAG(f)
	case *protocol.SVEC:
		d.Logger.Debug("Received frame", "type", "SVEC", "from", f.FromNode,
			"full", len(f.BloomFull), "delta", len(f.BloomDelta))
		d.handleSVEC(f)
	case *protocol.REQ:
		d.Logger.Debug("Received frame", "type", "REQ", "from", f.FromNode, "target", f.TargetNode,
			"ids", len(f.MessageIDs), "gaps", len(f.MissingDeltas))
		d.handleREQ(f)
	default:
		d.Logger.Debug("Received frame", "type", fmt.Sprintf("%T", frame))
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

	// Spread the rebroadcast out. A quick rebroadcast would go right back
	// over the air while the sender is still finishing its own frame.
	delay := d.Timing.CalculateRebroadcastDelay() + d.Timing.CalculateRandomDelay(rebroadcastJitter)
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

	_, reassembled := d.Fragmenter.AddFragmentGeneric(frag)
	if reassembled != nil {
		// The reassembled data may carry a payload encoding header
		// (e.g. randomxor). Unwrap it before decoding the frame.
		payload := d.unwrapPayload(reassembled)
		if payload == nil {
			d.Logger.Debug("Failed to unwrap reassembled fragment payload")
			return
		}
		frame, err := protocol.Decode(payload)
		if err != nil {
			d.Logger.Debug("Failed to decode reassembled fragment frame", "error", err)
			return
		}
		switch f := frame.(type) {
		case *protocol.MSG:
			d.handleMSG(f)
		case *protocol.SVEC:
			d.handleSVEC(f)
		case *protocol.REQ:
			d.handleREQ(f)
		}
	}
}

func (d *Daemon) handleSVEC(svec *protocol.SVEC) {
	d.lastReceived = time.Now()
	d.DB.MarkSeen(svec.FromNode, nil, false)
	d.DB.UpdateNodeSync(svec.FromNode)

	// Process full bloom filters (periodic full sync)
	for node, bloomB64 := range svec.BloomFull {
		// Process bloom filters for ALL nodes including our own callsign.
		// The bloom filter represents what the remote peer knows about that node.
		// If the remote is missing messages we have, we push them.
		d.processFullBloomFilter(svec.FromNode, node, bloomB64)
	}

	// Process delta bloom filters (incremental sync)
	for node, deltaB64 := range svec.BloomDelta {
		// Process delta bloom filters for ALL nodes including our own callsign.
		// This allows the remote to inform us of new messages they've received for nodes we track.
		deltaSeq := svec.DeltaSeq[node]
		d.processDeltaBloomFilter(svec.FromNode, node, deltaB64, deltaSeq)
	}
}

// processFullBloomFilter handles a full bloom filter from a remote peer.
func (d *Daemon) processFullBloomFilter(fromPeer, node, bloomB64 string) {
	d.convergenceMu.Lock()
	d.lastBloomRx[fromPeer] = time.Now()
	d.convergenceMu.Unlock()
	bloomBytes, err := base64.StdEncoding.DecodeString(bloomB64)
	if err != nil {
		d.Logger.Warn("failed to decode full bloom filter", "node", node, "err", err)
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

	// Newest first: a big backlog must not starve recent messages.
	ourIDs, err := d.DB.GetMessageIDsNewestFirst(node)
	if err != nil {
		d.Logger.Warn("failed to get message IDs for node", "node", node, "err", err)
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
		d.Logger.Debug("found messages remote is missing", "node", node, "count", len(missingIDs), "peer", fromPeer)
		d.pushMessagesForIDs(fromPeer, node, missingIDs)
	}

	// The cumulative filter tracks what the REMOTE knows about this node.
	// It uses the size the peer used so incoming deltas can be merged into
	// it (the merge requires identical sizes).
	filterSize := remoteBloom.SizeBytes()
	if filterSize <= 0 {
		filterSize = defaultFilterSize
	}
	if stored, err := d.DB.GetFilterSize(node); err == nil && stored != filterSize {
		d.DB.SetFilterSize(node, filterSize)
	}

	d.deltaMu.Lock()
	cumBF, ok := d.cumulativeBF[node]
	if !ok || cumBF.SizeBytes() != filterSize {
		cumBF = gosync.NewBloomFilter(filterSize)
		d.cumulativeBF[node] = cumBF
	}
	if remoteBloom.SizeBytes() == cumBF.SizeBytes() {
		cumBF.Merge(remoteBloom)
	}
	d.expectedDelta[node] = 1 // Next delta we expect is 1
	d.deltaMu.Unlock()
}

func (d *Daemon) processDeltaBloomFilter(fromPeer, node, deltaB64 string, deltaSeq uint64) {
	d.convergenceMu.Lock()
	d.lastBloomRx[fromPeer] = time.Now()
	d.convergenceMu.Unlock()

	d.deltaMu.Lock()
	expectedSeq := d.expectedDelta[node]
	d.deltaMu.Unlock()

	if deltaSeq == 0 {
		// Peer reset their delta sequence (sent full sync)
		d.deltaMu.Lock()
		d.expectedDelta[node] = 1
		d.deltaMu.Unlock()
		return
	}

	if deltaSeq < expectedSeq {
		// Stale delta, ignore
		d.Logger.Debug("received stale delta", "node", node, "got", deltaSeq, "expected", expectedSeq)
		return
	}

	if expectedSeq == 0 {
		// We never received a full filter from this peer (it was probably
		// lost). Accept this delta as the new baseline instead of asking
		// for deltas that were never sent.
		d.Logger.Debug("no baseline for node, accepting delta", "node", node, "seq", deltaSeq)
		d.mergeDeltaBloomFilter(fromPeer, node, deltaB64)
		d.deltaMu.Lock()
		d.expectedDelta[node] = deltaSeq + 1
		d.deltaMu.Unlock()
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

	d.deltaMu.Lock()
	d.expectedDelta[node] = deltaSeq + 1
	d.deltaMu.Unlock()
}

// mergeDeltaBloomFilter merges a delta bloom filter into our cumulative filter.
func (d *Daemon) mergeDeltaBloomFilter(fromPeer, node, deltaB64 string) {
	deltaBytes, err := base64.StdEncoding.DecodeString(deltaB64)
	if err != nil {
		d.Logger.Warn("failed to decode delta bloom filter", "node", node, "err", err)
		return
	}

	deltaBF := gosync.NewBloomFilter(len(deltaBytes))
	deltaBF.FromBytes(deltaBytes)

	// Merge into cumulative filter
	d.deltaMu.Lock()
	cumBF, ok := d.cumulativeBF[node]
	if !ok {
		cumBF = gosync.NewBloomFilter(len(deltaBytes))
		d.cumulativeBF[node] = cumBF
	}
	d.deltaMu.Unlock()

	// Check if filter sizes match before merging. The peer may have grown
	// its filter, so rebuild the cumulative at the new size instead of
	// dropping the delta.
	if cumBF.SizeBytes() != deltaBF.SizeBytes() {
		d.Logger.Debug("bloom filter size changed, rebuilding cumulative", "node", node,
			"cum_size", cumBF.SizeBytes(), "delta_size", deltaBF.SizeBytes())
		cumBF = gosync.NewBloomFilter(deltaBF.SizeBytes())
		d.deltaMu.Lock()
		d.cumulativeBF[node] = cumBF
		d.deltaMu.Unlock()
	}

	cumBF.Merge(deltaBF)

	// Now check if we have messages the remote is missing (based on updated cumulative filter)
	d.processFullBloomFilter(fromPeer, node, base64.StdEncoding.EncodeToString(cumBF.ToBytes()))
}

// pushLoop periodically checks whether a peer is missing messages we hold
// and pushes them.
func (d *Daemon) pushLoop(ctx context.Context) {
	ticker := time.NewTicker(pushCheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.pushMissingToPeers()
		}
	}
}

// pushMissingToPeers compares the messages we hold with what each peer is
// known to have and pushes whatever the peer is missing.
//
// This runs on every sync round instead of only when a bloom filter
// arrives. A peer that holds none of our messages has nothing new to
// report, so without this check we would only ever push the first batch.
//
// NOTE: the cumulative filter is tracked per node, not per peer. That is
// fine for a point to point link (one peer) but a node with several peers
// would need one filter per peer.
func (d *Daemon) pushMissingToPeers() {
	known, err := d.DB.GetKnownNodes()
	if err != nil {
		return
	}

	clock, err := d.DB.GetVectorClock()
	if err != nil {
		return
	}

	// Only push to peers we heard from recently. Pushing to a node that
	// is long gone just wastes airtime.
	lastSeen, err := d.DB.GetNodeLastSeen()
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleNodeWindow).Unix()

	for _, peer := range known {
		if peer == d.fullCallsign() {
			continue
		}
		if seen, ok := lastSeen[peer]; ok && seen < cutoff {
			continue
		}

		// Convergence check: if we received a bloom filter from this peer
		// recently (within 2 sync intervals) and we haven't pushed
		// anything recently, assume converged and skip to save airtime.
		d.convergenceMu.Lock()
		lastBloom, ok := d.lastBloomRx[peer]
		d.convergenceMu.Unlock()
		if ok && time.Since(lastBloom) < 2*time.Minute {
			d.pushMu.Lock()
			hist, pushed := d.pushHistory[peer]
			d.pushMu.Unlock()
			recentPush := false
			if pushed {
				for _, rec := range hist {
					if time.Since(rec.last) < 2*time.Minute {
						recentPush = true
						break
					}
				}
			}
			if !recentPush {
				d.Logger.Debug("peer converged, skipping push", "peer", peer)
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

			d.deltaMu.RLock()
			cumBF, ok := d.cumulativeBF[node]
			d.deltaMu.RUnlock()
			if !ok || cumBF == nil {
				// We do not know yet what this peer has.
				continue
			}

			ourIDs, err := d.DB.GetMessageIDsNewestFirst(node)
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
				d.Logger.Debug("peer is missing messages", "peer", peer, "node", node, "count", len(missingIDs))
				d.pushMessagesForIDs(peer, node, missingIDs)
			}
		}
	}
}

// requestMissingDeltas sends a REQ frame asking for missing delta sequence ranges.
func (d *Daemon) requestMissingDeltas(fromPeer, node string, startSeq, endSeq uint64) {
	req := &protocol.REQ{
		FromNode:   d.fullCallsign(),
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
//
// The messages are queued as MSG frames; the transmission loop takes care of
// fragmenting them if they are too large for a single radio frame. That
// keeps a single fragmentation path and avoids nested fragments.
//
// Pushes are throttled: a message is not pushed to the same peer again
// within pushRetryInterval. Without the throttle a peer that never
// acknowledges the message makes us re-push it on every sync round, which
// floods the channel with the same fragments forever.
func (d *Daemon) pushMessagesForIDs(toNode, fromNode string, messageIDs [][6]byte) {
	msgs, err := d.DB.GetMessagesByIDs(messageIDs)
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

	d.pushMu.Lock()
	hist, ok := d.pushHistory[toNode]
	if !ok {
		hist = make(map[string]*pushRecord)
		d.pushHistory[toNode] = hist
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
	d.pushMu.Unlock()

	if len(toPush) == 0 {
		return
	}

	d.Logger.Info("pushing messages to peer", "peer", toNode, "node", fromNode, "count", len(toPush))

	for i, msg := range toPush {
		msgFrame := d.messageRowToFrame(msg)
		if msgFrame == nil {
			continue
		}

		frameData, err := json.Marshal(msgFrame.ToDict())
		if err != nil {
			d.Logger.Error("failed to marshal message frame", "err", err)
			continue
		}

		// Backlog messages wait longer than live traffic and are spread out
		// over time. A catch up burst would otherwise fill the channel and
		// collide with the peer (there is no carrier sensing on the radio).
		delay := backlogPushDelay + time.Duration(i)*backlogPushSpacing +
			d.Timing.CalculateRebroadcastDelay()
		if err := d.NotifyTransmission("MSG", string(frameData), delay.Seconds()); err != nil {
			d.Logger.Error("failed to queue message for push", "err", err)
			continue
		}

		d.pushMu.Lock()
		rec, ok := d.pushHistory[toNode][msg.ID]
		if !ok {
			rec = &pushRecord{}
			d.pushHistory[toNode][msg.ID] = rec
		}
		rec.last = now
		rec.attempts++
		d.pushMu.Unlock()
	}
}

// pushMessagesForGap sends messages for a specific node in a gap range to a target node (legacy).
func (d *Daemon) handleREQ(req *protocol.REQ) {
	d.lastReceived = time.Now()

	// Handle missing delta requests
	if len(req.MissingDeltas) > 0 {
		d.handleMissingDeltasREQ(req.FromNode, req.MissingDeltas)
		d.lastReceived = time.Now().Add(30 * time.Second)
		return
	}

	// Handle message ID-based requests
	if len(req.MessageIDs) > 0 {
		d.pushMessagesForIDs(req.FromNode, req.TargetNode, req.MessageIDs)
		d.lastReceived = time.Now().Add(30 * time.Second)
		return
	}

	// No valid request type
	d.Logger.Debug("received REQ with no valid request type")
}

// handleMissingDeltasREQ responds to a REQ for missing delta bloom filters.
func (d *Daemon) handleMissingDeltasREQ(fromPeer string, missingDeltas []protocol.DeltaGap) {
	for _, gap := range missingDeltas {
		node := gap.Node

		d.deltaMu.RLock()
		history, ok := d.deltaHistory[node]
		d.deltaMu.RUnlock()

		if !ok {
			d.Logger.Debug("no delta history for node", "node", node)
			continue
		}

		for seq := gap.StartSeq; seq <= gap.EndSeq; seq++ {
			d.deltaMu.RLock()
			deltaBytesList, ok := history[seq]
			d.deltaMu.RUnlock()

			if ok && len(deltaBytesList) > 0 {
				// Use the first filter for this sequence (typically just one)
				deltaBytes := deltaBytesList[0]
				deltaB64 := base64.StdEncoding.EncodeToString(deltaBytes)

				// Send delta bloom filter directly (not via SVEC to avoid recursion)
				svec := &protocol.SVEC{
					FromNode:   d.fullCallsign(),
					BloomDelta: map[string]string{node: deltaB64},
					DeltaSeq:   map[string]uint64{node: seq},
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
				d.Logger.Debug("missing delta not in history", "node", node, "seq", seq)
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

		// Fragment large frames (not just MSG).
		//
		// A FRAG frame is already a fragment: re-fragmenting it would
		// produce nested fragments that the peer can never reassemble, and
		// every queued fragment would spawn two more fragments forever.
		if _, isFrag := frame.(*protocol.FRAG); !isFrag {
			msgID := [6]byte{}
			if msgFrame, ok := frame.(*protocol.MSG); ok {
				msgID = msgFrame.ID
			} else {
				// For non-MSG frames, generate a fragment ID with high bit set
				// to avoid collision with MSG IDs. Use a hash of the frame data.
				hash := protocol.HashFrameData(encoded)
				copy(msgID[:], hash[:6])
				msgID[0] |= 0x80 // Mark as non-MSG fragment
			}

			frags := d.Fragmenter.FragmentFrame(msgID, encoded)
			if len(frags) > 0 {
				for i, frag := range frags {
					fragData, _ := json.Marshal(frag.ToDict())
					delay := d.Timing.CalculateFragmentDelay(i, len(frags))
					d.NotifyTransmission("FRAG", string(fragData), delay.Seconds())
				}
				d.DB.MarkTransmitted(id)
				d.Timing.RecordTransmission()
				continue
			}
		}

		// Channel discipline: the radio is half duplex and the TNC does not
		// carrier sense. If we heard a frame very recently the other node
		// is on the air, so wait for the channel to go quiet instead of
		// talking over it (both frames would be lost).
		createdAt, _ := item["created_at"].(int64)
		waitedTooLong := createdAt > 0 && time.Since(time.Unix(createdAt, 0)) > maxDeferTime

		// Keep one frame on the air at a time. The radio frame takes about
		// five seconds and the modem cannot receive while it transmits, so
		// sending the next frame straight away would just blind us.
		if !d.lastTransmit.IsZero() {
			since := time.Since(d.lastTransmit)
			if since < txFrameTime && !waitedTooLong {
				wait := txFrameTime - since
				if err := d.DB.RescheduleTransmission(id, wait.Seconds()); err != nil {
					d.Logger.Error("failed to defer transmission", "err", err)
				}
				continue
			}
		}

		if !d.lastReceived.IsZero() && !waitedTooLong {
			since := time.Since(d.lastReceived)
			if since < channelGuardTime {
				wait := channelGuardTime - since
				wait += d.Timing.CalculateRandomDelay(2 * time.Second)
				// The transmission loop retries every second, so only log
				// every now and then to keep the log readable.
				d.deferCount++
				if d.deferCount%10 == 1 {
					d.Logger.Debug("channel busy, deferring transmission", "wait_sec", wait.Seconds())
				}
				if err := d.DB.RescheduleTransmission(id, wait.Seconds()); err != nil {
					d.Logger.Error("failed to defer transmission", "err", err)
				}
				continue
			}
		}

		if err := d.KISS.SendFrame(encoded); err != nil {
			d.DB.MarkTransmissionFailed(id, 3)
			time.Sleep(1 * time.Second)
			continue
		}

		d.DB.MarkTransmitted(id)
		d.Timing.RecordTransmission()
		d.lastTransmit = time.Now()

		// Mark the message as transmitted if this was a MSG frame
		if frameType == "MSG" {
			if msgID, ok := frameDict["id"]; ok {
				d.DB.MarkMessageTransmitted(msgID)
			}
		}
	}
}

// syncLoop periodically broadcasts SVEC (the vector-clock heartbeat). It
// implements a received-activity-only linear backoff: when no messages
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

			// Spread the heartbeat over a slice of the sync interval, offset
			// by this node's own phase, so both nodes do not send their
			// heartbeat at the same moment.
			d.broadcastSVEC(d.channelPhase() + d.Timing.CalculateRandomDelay(interval/2))

			// NOTE: the catch up push runs in its own loop (pushLoop). Doing
			// it here as well would double the traffic on the air.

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

func (d *Daemon) broadcastSVEC(delay time.Duration) {
	clock, err := d.DB.GetVectorClock()
	if err != nil {
		return
	}

	// Determine if we should send full bloom filters
	sendFull := d.fullSyncCounter >= d.fullSyncInterval
	if sendFull {
		d.fullSyncCounter = 0
	}

	// Build bloom filters (full or delta) for message ID-based sync
	bloomFull, bloomDelta, deltaSeq := d.computeBloomFilters(clock, sendFull)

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
		svec := &protocol.SVEC{FromNode: d.fullCallsign()}
		if err := d.queueSVEC(svec, delay); err != nil {
			d.Logger.Error("failed to queue SVEC", "err", err)
		}
	} else {
		i := 0
		for node := range nodes {
			svec := &protocol.SVEC{FromNode: d.fullCallsign()}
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
			step := time.Duration(i) * d.Timing.CalculateFragmentDelay(0, 2)
			if err := d.queueSVEC(svec, delay+step); err != nil {
				d.Logger.Error("failed to queue SVEC", "err", err)
			}
			i++
		}
	}

	d.fullSyncCounter++
}

// channelPhase returns a per node offset (up to one minute) derived from
// the callsign.
//
// The radio is half duplex and there is no carrier sensing, so two nodes
// that send their heartbeat at the same moment talk over each other and
// both frames are lost. Giving every node its own phase spreads the
// heartbeats out over time.
func (d *Daemon) channelPhase() time.Duration {
	h := fnv.New32a()
	h.Write([]byte(d.fullCallsign()))
	// Knuth's multiplicative hash spreads neighbouring callsigns (K3DEP-1
	// and K3DEP-2 for example) over the whole minute.
	mixed := (h.Sum32() * 2654435761) % 60
	return time.Duration(mixed) * time.Second
}

// queueSVEC marshals and queues a sync frame for transmission.
func (d *Daemon) queueSVEC(svec *protocol.SVEC, delay time.Duration) error {
	frameData, err := json.Marshal(svec.ToDict())
	if err != nil {
		return err
	}
	return d.NotifyTransmission("SVEC", string(frameData), delay.Seconds())
}

// computeBloomFilters builds bloom filters for each node's message IDs.
// If sendFull is true, generates full bloom filters and resets delta sequence.
// Otherwise generates delta bloom filters (new messages since last delta).
func (d *Daemon) computeBloomFilters(clock map[string]int, sendFull bool) (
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
	if known, err := d.DB.GetKnownNodes(); err == nil {
		for _, node := range known {
			nodes[node] = true
		}
	}
	lastSeen, err := d.DB.GetNodeLastSeen()
	if err == nil {
		cutoff := time.Now().Add(-staleNodeWindow).Unix()
		for node := range nodes {
			if seen, ok := lastSeen[node]; ok && seen < cutoff {
				delete(nodes, node)
			}
		}
	}

	for node := range nodes {
		if node == d.fullCallsign() {
			continue // Don't report our own bloom filter
		}

		ids, err := d.DB.GetAllMessageIDs(node)
		if err != nil {
			continue
		}

		// Filter size is derived from the message count so it is the same
		// on both ends (the filter is merged with a filter the peer sent).
		filterSize := gosync.ComputeOptimalSize(len(ids))
		if stored, err := d.DB.GetFilterSize(node); err == nil && stored != filterSize {
			d.DB.SetFilterSize(node, filterSize)
		}

		d.deltaMu.Lock()
		_, known := d.localBF[node]
		firstTime := !known
		d.deltaMu.Unlock()

		if len(ids) == 0 {
			// We know this node but hold none of its messages. Advertise an
			// empty filter once (on the first exchange after startup) so the
			// peer can see that it is missing our messages for that node.
			if firstTime {
				bloomFull[node] = base64.StdEncoding.EncodeToString(make([]byte, emptyFilterSize))
				d.Logger.Debug("sent empty bloom filter", "node", node)
			}
			continue
		}

		// Check if filter needs resizing (adaptive sizing)
		d.deltaMu.RLock()
		bf, ok := d.localBF[node]
		d.deltaMu.RUnlock()
		if ok && bf.ShouldResize(len(ids)) {
			newSize := gosync.ComputeOptimalSize(len(ids))
			if newSize != filterSize {
				d.DB.SetFilterSize(node, newSize)
				filterSize = newSize
				d.Logger.Info("resized bloom filter", "node", node, "size_bytes", newSize, "msg_count", len(ids))
			}
		}

		// Build (or refresh) OUR cumulative bloom filter for this node. This
		// is what we advertise to peers, so it must contain every message ID
		// we hold for this node.
		d.deltaMu.Lock()
		localBF, ok := d.localBF[node]
		if !ok || localBF.SizeBytes() != filterSize {
			localBF = gosync.NewBloomFilter(filterSize)
			d.localBF[node] = localBF
		}
		for _, id := range ids {
			localBF.Add(id[:])
		}
		d.deltaMu.Unlock()

		// If this is the first time we're building a bloom filter for this node
		// (e.g., after a restart), send a full bloom filter so the remote peer
		// learns about ALL our messages for this node, not just new ones.
		effectiveSendFull := sendFull || firstTime

		if effectiveSendFull {
			// Full sync: send complete filter, reset delta sequence
			bloomFull[node] = base64.StdEncoding.EncodeToString(localBF.ToBytes())
			d.deltaMu.Lock()
			d.deltaSeq[node] = 0
			deltaSeq[node] = 0
			d.deltaMu.Unlock()
			d.Logger.Debug("sent full bloom filter", "node", node, "size", filterSize, "msg_count", len(ids), "first_time", firstTime)
		} else {
			// Delta sync: compute new messages since last delta
			lastDeltaSeq, _ := d.DB.GetLastDeltaSeq(node)
			newIDs, err := d.DB.GetMessageIDsSince(node, lastDeltaSeq)
			if err != nil {
				d.Logger.Error("failed to get message IDs since delta", "node", node, "err", err)
				newIDs = [][6]byte{}
			}

			if len(newIDs) > 0 {
				// Create delta filter with same size as cumulative
				deltaBF := gosync.NewBloomFilter(filterSize)
				for _, id := range newIDs {
					deltaBF.Add(id[:])
				}

				bloomDelta[node] = base64.StdEncoding.EncodeToString(deltaBF.ToBytes())

				d.deltaMu.Lock()
				d.deltaSeq[node]++
				deltaSeq[node] = d.deltaSeq[node]
				d.deltaMu.Unlock()

				d.DB.SetLastDeltaSeq(node, d.deltaSeq[node])
				// Mark these messages with the delta sequence so we don't include them again
				if err := d.DB.SetMessageDeltaSeq(newIDs, d.deltaSeq[node]); err != nil {
					d.Logger.Error("failed to set message delta_seq", "node", node, "err", err)
				}

				// Store delta for REQ fallback (map by delta_seq, max 100 entries)
				deltaBytes := deltaBF.ToBytes()
				d.deltaMu.Lock()
				if d.deltaHistory[node] == nil {
					d.deltaHistory[node] = make(map[uint64][][]byte)
				}
				d.deltaHistory[node][d.deltaSeq[node]] = [][]byte{deltaBytes}
				// Keep only last 100 delta sequences
				if len(d.deltaHistory[node]) > 100 {
					// Find and delete oldest entry
					var oldestSeq uint64 = math.MaxUint64
					for seq := range d.deltaHistory[node] {
						if seq < oldestSeq {
							oldestSeq = seq
						}
					}
					delete(d.deltaHistory[node], oldestSeq)
				}
				d.deltaMu.Unlock()

				d.Logger.Debug("sent delta bloom filter", "node", node, "seq", d.deltaSeq[node], "new_msgs", len(newIDs))
			}
			// No new messages: do NOT bump the delta sequence. The sequence
			// has to stay contiguous, otherwise the peer sees a gap on the
			// next real delta and asks for deltas that were never sent.
		}
	}

	return bloomFull, bloomDelta, deltaSeq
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

	var authorVal string
	if author != nil {
		authorVal = *author
	}
	var replyToVal string
	if replyTo != nil {
		replyToVal = *replyTo
	}

	msgData := map[string]interface{}{
		"id":        msgIDHex,
		"from_node": fromNode,
		"author":    authorVal,
		"timestamp": ts,
		"channel":   channel,
		"reply_to":  replyToVal,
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
		// A random delay keeps two nodes that post a message at the same
		// moment from transmitting on top of each other. There is no
		// carrier sensing on the radio, so the only way to avoid a
		// collision is to spread the transmissions out.
		delay := d.Timing.CalculateDelay() + d.Timing.CalculateRandomDelay(liveMessageJitter)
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
	d.KISS.Callsign = d.Config.Node.Callsign
	d.KISS.SSID = ssid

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
	d.KISS.Callsign = d.Config.Node.Callsign
	d.KISS.SSID = d.Config.Node.SSID
	return nil
}

func (d *Daemon) IsConnected() bool {
	return d.KISS.IsConnected()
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
			result["received_at"] = time.Unix(v, 0).UTC().Format("20060102T150405.000Z")
		default:
			result["received_at"] = time.Now().UTC().Format("20060102T150405.000Z")
		}
	} else {
		result["received_at"] = time.Now().UTC().Format("20060102T150405.000Z")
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
