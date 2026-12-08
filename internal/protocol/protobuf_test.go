package protocol

import (
	"testing"

	"github.com/dougsko/rfmpd/internal/protocol/pb"
	"google.golang.org/protobuf/proto"
)

func TestSVEC_Protobuf_BloomFull(t *testing.T) {
	svec := &SVEC{
		FromNode: "K3DEP",
		BloomFull: map[string]string{
			"K3DEP-1": "YQ==", // base64 encoded "a"
		},
	}

	// Serialize to protobuf
	pbSvec := svecToPB(svec)
	data, err := proto.Marshal(pbSvec)
	if err != nil {
		t.Fatal(err)
	}

	// Deserialize from protobuf
	pbSvec2 := &pb.Svec{}
	if err := proto.Unmarshal(data, pbSvec2); err != nil {
		t.Fatal(err)
	}

	svec2, err := svecFromPB(pbSvec2)
	if err != nil {
		t.Fatal(err)
	}

	if svec2.FromNode != "K3DEP" {
		t.Errorf("FromNode mismatch: %s", svec2.FromNode)
	}
	if len(svec2.BloomFull) != 1 {
		t.Errorf("expected 1 bloom filter, got %d", len(svec2.BloomFull))
	}
	if svec2.BloomFull["K3DEP-1"] != "YQ==" {
		t.Errorf("bloom filter content mismatch: %s", svec2.BloomFull["K3DEP-1"])
	}
}

func TestSVEC_Protobuf_BloomDeltaAndDeltaSeq(t *testing.T) {
	svec := &SVEC{
		FromNode: "K3DEP",
		BloomDelta: map[string]string{
			"K3DEP-1": "Yg==", // base64 encoded "b"
		},
		DeltaSeq: map[string]uint64{
			"K3DEP-1": 42,
		},
	}

	data, err := proto.Marshal(svecToPB(svec))
	if err != nil {
		t.Fatal(err)
	}

	pbSvec2 := &pb.Svec{}
	if err := proto.Unmarshal(data, pbSvec2); err != nil {
		t.Fatal(err)
	}

	svec2, err := svecFromPB(pbSvec2)
	if err != nil {
		t.Fatal(err)
	}

	if svec2.FromNode != "K3DEP" {
		t.Errorf("FromNode mismatch: %s", svec2.FromNode)
	}
	if len(svec2.BloomDelta) != 1 {
		t.Errorf("expected 1 delta filter, got %d", len(svec2.BloomDelta))
	}
	if svec2.DeltaSeq["K3DEP-1"] != 42 {
		t.Errorf("delta seq mismatch: %d", svec2.DeltaSeq["K3DEP-1"])
	}
}

func TestREQ_Protobuf_MessageIDs(t *testing.T) {
	id1 := [6]byte{1, 2, 3, 4, 5, 6}
	id2 := [6]byte{7, 8, 9, 10, 11, 12}

	req := &REQ{
		FromNode:   "K3DEP",
		TargetNode: "K3DEP-1",
		MessageIDs: [][6]byte{id1, id2},
	}

	data, err := proto.Marshal(reqToPB(req))
	if err != nil {
		t.Fatal(err)
	}

	pbReq2 := &pb.Req{}
	if err := proto.Unmarshal(data, pbReq2); err != nil {
		t.Fatal(err)
	}

	req2, err := reqFromPB(pbReq2)
	if err != nil {
		t.Fatal(err)
	}

	if req2.FromNode != "K3DEP" {
		t.Errorf("FromNode mismatch: %s", req2.FromNode)
	}
	if req2.TargetNode != "K3DEP-1" {
		t.Errorf("TargetNode mismatch: %s", req2.TargetNode)
	}
	if len(req2.MessageIDs) != 2 {
		t.Errorf("expected 2 message IDs, got %d", len(req2.MessageIDs))
	}
	if req2.MessageIDs[0] != id1 || req2.MessageIDs[1] != id2 {
		t.Error("message ID content mismatch")
	}
}

func TestREQ_Protobuf_MissingDeltas(t *testing.T) {
	req := &REQ{
		FromNode: "K3DEP",
		TargetNode: "K3DEP-1",
		MissingDeltas: []DeltaGap{
			{Node: "K3DEP", StartSeq: 5, EndSeq: 10},
		},
	}

	data, err := proto.Marshal(reqToPB(req))
	if err != nil {
		t.Fatal(err)
	}

	pbReq2 := &pb.Req{}
	if err := proto.Unmarshal(data, pbReq2); err != nil {
		t.Fatal(err)
	}

	req2, err := reqFromPB(pbReq2)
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

func TestFullFrame_Protobuf_RoundTrip(t *testing.T) {
	// Test SVEC
	svec := &SVEC{
		FromNode: "K3DEP",
		BloomFull: map[string]string{
			"K3DEP-1": "YQ==",
		},
		BloomDelta: map[string]string{
			"K3DEP-1": "Yg==",
		},
		DeltaSeq: map[string]uint64{
			"K3DEP-1": 5,
		},
	}

	data, err := Encode(svec)
	if err != nil {
		t.Fatal(err)
	}

	decoded, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}

	svec2, ok := decoded.(*SVEC)
	if !ok {
		t.Fatal("decoded frame is not SVEC")
	}

	if svec2.FromNode != "K3DEP" {
		t.Errorf("FromNode mismatch: %s", svec2.FromNode)
	}
	if len(svec2.BloomFull) != 1 {
		t.Errorf("expected 1 bloom filter, got %d", len(svec2.BloomFull))
	}
	if len(svec2.BloomDelta) != 1 {
		t.Errorf("expected 1 delta filter, got %d", len(svec2.BloomDelta))
	}
	if svec2.DeltaSeq["K3DEP-1"] != 5 {
		t.Errorf("delta seq mismatch: %d", svec2.DeltaSeq["K3DEP-1"])
	}

	// Test REQ
	id1 := [6]byte{1, 2, 3, 4, 5, 6}
	req := &REQ{
		FromNode:   "K3DEP",
		TargetNode: "K3DEP-1",
		MessageIDs: [][6]byte{id1},
		MissingDeltas: []DeltaGap{
			{Node: "K3DEP", StartSeq: 5, EndSeq: 10},
		},
	}

	data, err = Encode(req)
	if err != nil {
		t.Fatal(err)
	}

	decoded, err = Decode(data)
	if err != nil {
		t.Fatal(err)
	}

	req2, ok := decoded.(*REQ)
	if !ok {
		t.Fatal("decoded frame is not REQ")
	}

	if req2.FromNode != "K3DEP" {
		t.Errorf("FromNode mismatch: %s", req2.FromNode)
	}
	if len(req2.MessageIDs) != 1 {
		t.Errorf("expected 1 message ID, got %d", len(req2.MessageIDs))
	}
	if len(req2.MissingDeltas) != 1 {
		t.Errorf("expected 1 missing delta, got %d", len(req2.MissingDeltas))
	}
	if req2.MissingDeltas[0].Node != "K3DEP" {
		t.Errorf("node mismatch: %s", req2.MissingDeltas[0].Node)
	}
}
