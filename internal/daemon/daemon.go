package daemon

import (
	"context"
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

	deferCount int // counts channel deferrals (log rate limiting)
	syncEngine *SyncEngine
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

	d := &Daemon{
		Config:     cfg,
		DB:         db,
		KISS:       kiss,
		Timing:     timing,
		Fragmenter: fragmenter,
		Logger:     logger,
		txCh:       make(chan struct{}, 1),
		startTime:  time.Now(),
		Encoder:    enc,
	}
	d.syncEngine = NewSyncEngine(cfg, db, timing, logger, d.fullCallsign, d)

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

func (d *Daemon) recordReceived(at time.Time) {
	d.lastReceived = at
	d.syncEngine.recordActivity(at)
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
	go d.syncEngine.Start(ctx)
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
	// The first heartbeat is delayed by a random amount so two nodes that
	// start at the same time do not broadcast over each other.
	firstDelay := d.syncEngine.channelPhase() + d.Timing.CalculateRandomDelay(startupJitter)
	d.Logger.Info("RFMP daemon started, broadcasting SVEC", "delay_sec", firstDelay.Seconds())
	go d.syncEngine.broadcastSVEC(firstDelay)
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

	d.recordReceived(time.Now())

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

	d.recordReceived(time.Now())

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
	d.recordReceived(time.Now())
	d.DB.MarkSeen(svec.FromNode, nil, false)
	d.DB.UpdateNodeSync(svec.FromNode)

	// Process full bloom filters (periodic full sync)
	for node, bloomB64 := range svec.BloomFull {
		// Process bloom filters for ALL nodes including our own callsign.
		// The bloom filter represents what the remote peer knows about that node.
		// If the remote is missing messages we have, we push them.
		d.syncEngine.ProcessFullBloomFilter(svec.FromNode, node, bloomB64)
	}

	// Process delta bloom filters (incremental sync)
	for node, deltaB64 := range svec.BloomDelta {
		// Process delta bloom filters for ALL nodes including our own callsign.
		// This allows the remote to inform us of new messages they've received for nodes we track.
		deltaSeq := svec.DeltaSeq[node]
		d.syncEngine.ProcessDeltaBloomFilter(svec.FromNode, node, deltaB64, deltaSeq)
	}
}

// handleREQ delegates requests for missing messages and deltas to the sync engine.
func (d *Daemon) handleREQ(req *protocol.REQ) {
	d.recordReceived(time.Now())
	d.syncEngine.HandleREQ(req)
	if len(req.MissingDeltas) > 0 || len(req.MessageIDs) > 0 {
		d.recordReceived(time.Now().Add(30 * time.Second))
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
