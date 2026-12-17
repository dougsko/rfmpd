package daemon

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dougsko/rfmpd/internal/config"
	"github.com/dougsko/rfmpd/internal/protocol"
)

func TestHandleFRAGReassemblesLocallyOriginatedMSGFrame(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Storage.DatabasePath = ":memory:"
	cfg.Protocol.FragmentThreshold = 200

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := New(cfg, logger)
	if err != nil {
		t.Fatalf("new daemon: %v", err)
	}
	t.Cleanup(func() { d.DB.Close() })

	body := strings.Repeat("large-message-", 40)
	now := time.Now().UTC()
	msg := &protocol.MSG{
		ID:       protocol.GenerateMessageID("REMOTE", protocol.ToEpoch(now), body),
		FromNode: "REMOTE",
		Time:     now,
		Channel:  "general",
		Body:     body,
	}
	frags, err := protocol.NewFragmenter(cfg.Protocol.FragmentThreshold).FragmentMessage(msg)
	if err != nil {
		t.Fatalf("fragment message: %v", err)
	}
	if len(frags) < 2 {
		t.Fatalf("got %d fragments, want multiple", len(frags))
	}

	for _, frag := range frags {
		d.handleFRAG(frag)
	}

	stored, err := d.DB.GetMessageForAPI(protocol.IDToHex(msg.ID))
	if err != nil {
		t.Fatalf("load reassembled message: %v", err)
	}
	if stored == nil {
		t.Fatal("reassembled message was not stored")
	}
	if got := stored["body"]; got != body {
		t.Errorf("stored body mismatch: got %v, want %q", got, body)
	}
}
