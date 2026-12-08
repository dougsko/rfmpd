package protocol

import (
	"encoding/base64"
	"encoding/hex"
	"testing"
	"time"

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
		BloomFull: map[string]string{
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
	if len(svec2.BloomFull) != 1 {
		t.Errorf("expected 1 bloom filter, got %d", len(svec2.BloomFull))
	}

	// Verify bloom filter content
	bloomBytes, err := base64.StdEncoding.DecodeString(svec2.BloomFull["K3DEP-1"])
	if err != nil {
		t.Fatal(err)
	}
	bloom2 := sync.NewBloomFilter(len(bloomBytes))
	bloom2.FromBytes(bloomBytes)

	if !bloom2.Test(id1[:]) || !bloom2.Test(id2[:]) {
		t.Error("bloom filter content mismatch after round-trip")
	}
}

func TestSVEC_BloomDeltaAndDeltaSeq(t *testing.T) {
	bloom := sync.NewBloomFilter(1024)
	id1 := [6]byte{1, 2, 3, 4, 5, 6}
	bloom.Add(id1[:])
	deltaB64 := base64.StdEncoding.EncodeToString(bloom.ToBytes())

	svec := &SVEC{
		FromNode: "K3DEP",
		BloomDelta: map[string]string{
			"K3DEP-1": deltaB64,
		},
		DeltaSeq: map[string]uint64{
			"K3DEP-1": 5,
		},
	}

	dict := svec.ToDict()
	svec2, err := SVECFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if len(svec2.BloomDelta) != 1 {
		t.Errorf("expected 1 delta filter, got %d", len(svec2.BloomDelta))
	}
	if svec2.DeltaSeq["K3DEP-1"] != 5 {
		t.Errorf("delta seq mismatch: %d", svec2.DeltaSeq["K3DEP-1"])
	}
}

func TestMSG_SerializeDeserialize(t *testing.T) {
	id, _ := IDFromHex("aaaaaaaaaaaa")
	now := time.Now()

	msg := &MSG{
		ID:       id,
		FromNode: "K3DEP",
		Time:     now,
		Channel:  "general",
		Body:     "hello world",
		Author:   "testuser",
	}

	dict := msg.ToDict()
	msg2, err := MSGFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if msg2.FromNode != "K3DEP" {
		t.Errorf("FromNode mismatch: %s", msg2.FromNode)
	}
	if msg2.Body != "hello world" {
		t.Errorf("Body mismatch: %s", msg2.Body)
	}
	if msg2.Author != "testuser" {
		t.Errorf("Author mismatch: %s", msg2.Author)
	}
}

func TestMSG_WithReplyAndSeq(t *testing.T) {
	id, _ := IDFromHex("aaaaaaaaaaaa")
	replyID, _ := IDFromHex("bbbbbbbbbbbb")
	now := time.Now()

	msg := &MSG{
		ID:       id,
		FromNode: "K3DEP",
		Time:     now,
		Channel:  "general",
		Body:     "reply test",
		ReplyTo:  &replyID,
		Seq:      intPtr(42),
		Author:   "tester",
	}

	dict := msg.ToDict()
	if dict["reply"] != "bbbbbbbbbbbb" {
		t.Errorf("reply mismatch: %s", dict["reply"])
	}
	if dict["seq"] != "42" {
		t.Errorf("seq mismatch: %s", dict["seq"])
	}

	msg2, err := MSGFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if msg2.ReplyTo == nil {
		t.Error("ReplyTo is nil")
	}
	var expectedReply [6]byte
	copy(expectedReply[:], replyID[:])
	if *msg2.ReplyTo != expectedReply {
		t.Errorf("ReplyTo value mismatch")
	}
	if msg2.Seq == nil || *msg2.Seq != 42 {
		t.Errorf("Seq mismatch: %v", msg2.Seq)
	}
}

func intPtr(i int) *int {
	return &i
}

func TestFRAG_SerializeDeserialize(t *testing.T) {
	msgID, _ := IDFromHex("cccccccccccc")
	frag := &FRAG{
		MessageID: msgID,
		Idx:       0,
		Total:     3,
		Data:      []byte{0x01, 0x02, 0x03, 0x04},
	}

	dict := frag.ToDict()
	if dict["msgid"] != "cccccccccccc" {
		t.Errorf("msgid mismatch: %s", dict["msgid"])
	}
	if dict["idx"] != "0" {
		t.Errorf("idx mismatch: %s", dict["idx"])
	}
	if dict["total"] != "3" {
		t.Errorf("total mismatch: %s", dict["total"])
	}
	if dict["data"] != "01020304" {
		t.Errorf("data mismatch: %s", dict["data"])
	}

	frag2, err := FRAGFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if frag2.Idx != 0 || frag2.Total != 3 {
		t.Errorf("Idx/Total mismatch: %d/%d", frag2.Idx, frag2.Total)
	}
	if hex.EncodeToString(frag2.Data) != "01020304" {
		t.Errorf("Data mismatch: %s", hex.EncodeToString(frag2.Data))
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

func TestREQ_MissingDeltas(t *testing.T) {
	req := &REQ{
		FromNode: "K3DEP",
		TargetNode: "K3DEP-1",
		MissingDeltas: []DeltaGap{
			{Node: "K3DEP", StartSeq: 5, EndSeq: 10},
		},
	}

	dict := req.ToDict()
	req2, err := REQFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if len(req2.MissingDeltas) != 1 {
		t.Errorf("expected 1 missing delta, got %d", len(req2.MissingDeltas))
	}
	if req2.MissingDeltas[0].Node != "K3DEP" {
		t.Errorf("node mismatch: %s", req2.MissingDeltas[0].Node)
	}
	if req2.MissingDeltas[0].StartSeq != 5 || req2.MissingDeltas[0].EndSeq != 10 {
		t.Errorf("delta range mismatch: %d-%d", req2.MissingDeltas[0].StartSeq, req2.MissingDeltas[0].EndSeq)
	}
}

func TestREQ_BothMessageIDsAndMissingDeltas(t *testing.T) {
	req := &REQ{
		FromNode: "K3DEP",
		TargetNode: "K3DEP-1",
		MessageIDs: [][6]byte{{1, 2, 3, 4, 5, 6}},
		MissingDeltas: []DeltaGap{
			{Node: "K3DEP", StartSeq: 5, EndSeq: 10},
		},
	}

	dict := req.ToDict()
	req2, err := REQFromDict(dict)
	if err != nil {
		t.Fatal(err)
	}

	if len(req2.MessageIDs) != 1 {
		t.Errorf("MessageIDs length mismatch: %d", len(req2.MessageIDs))
	}
	if len(req2.MissingDeltas) != 1 {
		t.Errorf("MissingDeltas length mismatch: %d", len(req2.MissingDeltas))
	}
}
