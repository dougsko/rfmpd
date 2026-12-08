package protocol

import (
	"encoding/base64"
	"testing"

	"github.com/dougsko/rfmpd/internal/sync"
)

func TestSVEC_BloomFilters(t *testing.T) {
	// Create a bloom filter with some test IDs
	bloom := sync.NewBloomFilter(1024)
	id1 := [6]byte{1, 2, 3, 4, 5, 6}
	id2 := [6]byte{7, 8, 9, 10, 11, 12}
	bloom.Add(id1[:])
	bloom.Add(id2[:])
	bloomB64 := base64.StdEncoding.EncodeToString(bloom.ToBytes())

	svec := &SVEC{
		FromNode: "K3DEP",
		Vector:   map[string]int{"K3DEP": 10},
		BloomFilters: map[string]string{
			"K3DEP-1": bloomB64,
		},
	}

	// Serialize to dict
	dict := svec.ToDict()
	if dict["from"] != "K3DEP" {
		t.Errorf("from mismatch: %s", dict["from"])
	}
	if dict["bloom"] == "" {
		t.Error("bloom filter missing from dict")
	}

	// Deserialize from dict
	svec2, err := SVECFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if svec2.FromNode != "K3DEP" {
		t.Errorf("from mismatch after deserialize: %s", svec2.FromNode)
	}
	if len(svec2.BloomFilters) != 1 {
		t.Errorf("expected 1 bloom filter, got %d", len(svec2.BloomFilters))
	}

	// Verify bloom filter content
	bloomBytes, err := base64.StdEncoding.DecodeString(svec2.BloomFilters["K3DEP-1"])
	if err != nil {
		t.Fatal(err)
	}
	bloom2 := sync.NewBloomFilter(len(bloomBytes))
	bloom2.FromBytes(bloomBytes)

	if !bloom2.Test(id1[:]) || !bloom2.Test(id2[:]) {
		t.Error("bloom filter content mismatch after round-trip")
	}
}

func TestREQ_MessageIDs(t *testing.T) {
	id1 := [6]byte{1, 2, 3, 4, 5, 6}
	id2 := [6]byte{7, 8, 9, 10, 11, 12}

	req := &REQ{
		FromNode:   "K3DEP",
		TargetNode: "K3DEP-1",
		MessageIDs: [][6]byte{id1, id2},
	}

	// Serialize to dict
	dict := req.ToDict()
	if dict["from"] != "K3DEP" {
		t.Errorf("from mismatch: %s", dict["from"])
	}
	if dict["target"] != "K3DEP-1" {
		t.Errorf("target mismatch: %s", dict["target"])
	}
	if dict["ids"] == "" {
		t.Error("message IDs missing from dict")
	}

	// Deserialize from dict
	req2, err := REQFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if req2.FromNode != "K3DEP" {
		t.Errorf("from mismatch after deserialize: %s", req2.FromNode)
	}
	if req2.TargetNode != "K3DEP-1" {
		t.Errorf("target mismatch after deserialize: %s", req2.TargetNode)
	}
	if len(req2.MessageIDs) != 2 {
		t.Errorf("expected 2 message IDs, got %d", len(req2.MessageIDs))
	}
	if req2.MessageIDs[0] != id1 || req2.MessageIDs[1] != id2 {
		t.Error("message ID content mismatch after round-trip")
	}
}

func TestREQ_BothAfterSeqAndMessageIDs(t *testing.T) {
	req := &REQ{
		FromNode:   "K3DEP",
		TargetNode: "K3DEP-1",
		AfterSeq:   5,
		MessageIDs: [][6]byte{{1, 2, 3, 4, 5, 6}},
	}

	dict := req.ToDict()
	req2, err := REQFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if req2.AfterSeq != 5 {
		t.Errorf("AfterSeq mismatch: %d", req2.AfterSeq)
	}
	if len(req2.MessageIDs) != 1 {
		t.Errorf("MessageIDs length mismatch: %d", len(req2.MessageIDs))
	}
}
