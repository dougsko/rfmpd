package daemon

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/encoding"
	"github.com/dougsko/rfmpd/internal/network"
	"github.com/dougsko/rfmpd/internal/protocol"
	"github.com/dougsko/rfmpd/internal/storage"
	gosync "github.com/dougsko/rfmpd/internal/sync"
)

// TransmissionQueue handles the transmission loop: sending frames, fragmenting,
// channel guard, and deferring.
type TransmissionQueue struct {
	cfg        *config.Config
	db         storage.Store
	kiss       *network.KISSClient
	timing     *gosync.Timing
	logger     *slog.Logger
	encoder    encoding.Encoder
	frameTx    FrameTransmitter
	fragmenter *protocol.Fragmenter
	transState *TransmissionState
}

// NewTransmissionQueue creates a new TransmissionQueue with the given dependencies.
func NewTransmissionQueue(
	cfg *config.Config,
	db storage.Store,
	kiss *network.KISSClient,
	timing *gosync.Timing,
	logger *slog.Logger,
	encoder encoding.Encoder,
	frameTx FrameTransmitter,
	fragmenter *protocol.Fragmenter,
	transState *TransmissionState,
) *TransmissionQueue {
	if transState == nil {
		transState = &TransmissionState{}
	}
	if transState.txCh == nil {
		transState.txCh = make(chan struct{}, 1)
	}
	tq := &TransmissionQueue{
		cfg:        cfg,
		db:         db,
		kiss:       kiss,
		timing:     timing,
		logger:     logger,
		encoder:    encoder,
		frameTx:    frameTx,
		fragmenter: fragmenter,
		transState: transState,
	}
	return tq
}

// Start runs the transmission loop until the context is cancelled.
func (tq *TransmissionQueue) Start(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tq.transState.txCh:
		case <-time.After(1 * time.Second):
		}

		tq.processNext()
	}
}

// processNext processes the next pending transmission from the queue.
func (tq *TransmissionQueue) processNext() {
	item, err := tq.db.GetNextTransmission()
	if err != nil {
		return
	}

	if item == nil {
		return
	}

	id := item["id"].(int64)
	frameType := item["frame_type"].(string)
	frameData := item["frame_data"].(string)

	var frameDict map[string]string
	if err := json.Unmarshal([]byte(frameData), &frameDict); err != nil {
		tq.db.MarkTransmitted(id)
		return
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
		tq.db.MarkTransmitted(id)
		return
	}

	if frame == nil {
		tq.db.MarkTransmitted(id)
		return
	}

	encoded, err := protocol.Encode(frame)
	if err != nil {
		tq.logger.Error("Failed to encode frame", "type", frameType, "error", err)
		tq.db.MarkTransmitted(id)
		return
	}

	// Apply payload encoding if configured
	if tq.encoder != nil && tq.encoder.EncodingID() != 0x00 {
		wrapped, err := encoding.EncodeWithHeader(encoding.DefaultRegistry, tq.encoder.Name(), encoded)
		if err != nil {
			tq.logger.Error("Failed to apply payload encoding", "error", err)
			tq.db.MarkTransmitted(id)
			return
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

		frags := tq.fragmenter.FragmentFrame(msgID, encoded)
		if len(frags) > 0 {
			for i, frag := range frags {
				fragData, _ := json.Marshal(frag.ToDict())
				delay := tq.timing.CalculateFragmentDelay(i, len(frags))
				tq.frameTx.NotifyTransmission("FRAG", string(fragData), delay.Seconds())
			}
			tq.db.MarkTransmitted(id)
			tq.timing.RecordTransmission()
			return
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
	if !tq.transState.lastTransmit.IsZero() {
		since := time.Since(tq.transState.lastTransmit)
		if since < txFrameTime && !waitedTooLong {
			wait := txFrameTime - since
			if err := tq.db.RescheduleTransmission(id, wait.Seconds()); err != nil {
				tq.logger.Error("failed to defer transmission", "err", err)
			}
			return
		}
	}

	lastReceived := tq.transState.lastReceivedAt()
	if !lastReceived.IsZero() && !waitedTooLong {
		since := time.Since(lastReceived)
		if since < channelGuardTime {
			wait := channelGuardTime - since
			wait += tq.timing.CalculateRandomDelay(2 * time.Second)
			// The transmission loop retries every second, so only log
			// every now and then to keep the log readable.
			tq.transState.deferCount++
			if tq.transState.deferCount%10 == 1 {
				tq.logger.Debug("channel busy, deferring transmission", "wait_sec", wait.Seconds())
			}
			if err := tq.db.RescheduleTransmission(id, wait.Seconds()); err != nil {
				tq.logger.Error("failed to defer transmission", "err", err)
			}
			return
		}
	}

	if err := tq.kiss.SendFrame(encoded); err != nil {
		tq.db.MarkTransmissionFailed(id, 3)
		time.Sleep(1 * time.Second)
		return
	}

	tq.db.MarkTransmitted(id)
	tq.timing.RecordTransmission()
	tq.transState.lastTransmit = time.Now()

	// Mark the message as transmitted if this was a MSG frame
	if frameType == "MSG" {
		if msgID, ok := frameDict["id"]; ok {
			tq.db.MarkMessageTransmitted(msgID)
		}
	}
}
