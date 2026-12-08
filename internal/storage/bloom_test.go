package storage

import (
	"testing"
	"time"

	"github.com/dougsko/rfmpd/internal/protocol"
)

func TestDatabase_GetAllMessageIDs(t *testing.T) {
	db := openTestDB(t)

	// Insert test messages with different bodies to get unique IDs
	now := time.Now()
	for i := 0; i < 5; i++ {
		body := "test message " + string(rune('0'+i))
		id := protocol.GenerateMessageID("K3DEP", protocol.ToEpoch(now), body)
		msg := map[string]interface{}{
			"id":        protocol.IDToHex(id),
			"from_node": "K3DEP",
			"author":    "test",
			"timestamp": protocol.FormatTimestamp(now),
			"channel":   "general",
			"reply_to":  nil,
			"body":      body,
			"seq":       i + 1,
			"raw_frame": "",
		}
		_, err := db.SaveMessage(msg)
		if err != nil {
			t.Fatal(err)
		}
	}

	ids, err := db.GetAllMessageIDs("K3DEP")
	if err != nil {
		t.Fatal(err)
	}

	if len(ids) != 5 {
		t.Errorf("Expected 5 IDs, got %d", len(ids))
	}
}

func TestDatabase_GetMessagesByIDs(t *testing.T) {
	db := openTestDB(t)

	// Insert test messages with different bodies to get unique IDs
	now := time.Now()
	var insertedIDs [][6]byte
	for i := 0; i < 5; i++ {
		body := "test message " + string(rune('0'+i))
		id := protocol.GenerateMessageID("K3DEP", protocol.ToEpoch(now), body)
		insertedIDs = append(insertedIDs, id)
		msg := map[string]interface{}{
			"id":        protocol.IDToHex(id),
			"from_node": "K3DEP",
			"author":    "test",
			"timestamp": protocol.FormatTimestamp(now),
			"channel":   "general",
			"reply_to":  nil,
			"body":      body,
			"seq":       i + 1,
			"raw_frame": "",
		}
		_, err := db.SaveMessage(msg)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Retrieve by IDs
	msgs, err := db.GetMessagesByIDs(insertedIDs)
	if err != nil {
		t.Fatal(err)
	}

	if len(msgs) != 5 {
		t.Errorf("Expected 5 messages, got %d", len(msgs))
	}

	// Test with non-existent IDs
	nonExistent := [][6]byte{{1, 2, 3, 4, 5, 6}}
	msgs, err = db.GetMessagesByIDs(nonExistent)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Errorf("Expected 0 messages for non-existent IDs, got %d", len(msgs))
	}
}
