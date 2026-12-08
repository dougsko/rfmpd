package protocol

import (
	"encoding/base64"
	"fmt"

	"github.com/dougsko/rfmpd/internal/protocol/pb"
	"google.golang.org/protobuf/proto"
)

// Encode serializes a Frame to protobuf binary for RF transmission.
func Encode(frame Frame) ([]byte, error) {
	pbFrame := &pb.Frame{}
	switch f := frame.(type) {
	case *MSG:
		pbFrame.Payload = &pb.Frame_Msg{Msg: msgToPB(f)}
	case *FRAG:
		pbFrame.Payload = &pb.Frame_Frag{Frag: fragToPB(f)}
	case *SVEC:
		pbFrame.Payload = &pb.Frame_Svec{Svec: svecToPB(f)}
	case *REQ:
		pbFrame.Payload = &pb.Frame_Req{Req: reqToPB(f)}
	default:
		return nil, ErrUnknownFrameType
	}
	data, err := proto.Marshal(pbFrame)
	if err != nil {
		return nil, fmt.Errorf("proto marshal: %w", err)
	}
	return data, nil
}

// Decode deserializes protobuf binary received over RF into a Frame.
func Decode(data []byte) (Frame, error) {
	pbFrame := &pb.Frame{}
	if err := proto.Unmarshal(data, pbFrame); err != nil {
		return nil, ErrInvalidFrame
	}
	switch p := pbFrame.Payload.(type) {
	case *pb.Frame_Msg:
		return msgFromPB(p.Msg)
	case *pb.Frame_Frag:
		return fragFromPB(p.Frag)
	case *pb.Frame_Svec:
		return svecFromPB(p.Svec)
	case *pb.Frame_Req:
		return reqFromPB(p.Req)
	case nil:
		return nil, ErrInvalidFrame
	}
	return nil, ErrUnknownFrameType
}

// EncodeMsgRaw serializes a MSG directly (without the Frame wrapper) for fragmentation.
func EncodeMsgRaw(msg *MSG) []byte {
	data, err := proto.Marshal(msgToPB(msg))
	if err != nil {
		return nil
	}
	return data
}

// DecodeMsgRaw deserializes raw MSG bytes reassembled from fragments.
func DecodeMsgRaw(data []byte) (*MSG, error) {
	pbMsg := &pb.Msg{}
	if err := proto.Unmarshal(data, pbMsg); err != nil {
		return nil, ErrInvalidFrame
	}
	return msgFromPB(pbMsg)
}

func msgToPB(m *MSG) *pb.Msg {
	pbMsg := &pb.Msg{
		Id:        m.ID[:],
		FromNode:  m.FromNode,
		Timestamp: ToEpoch(m.Time),
		Channel:   m.Channel,
		Body:      m.Body,
		Author:    m.Author,
	}
	if m.ReplyTo != nil {
		pbMsg.ReplyTo = m.ReplyTo[:]
	}
	if m.Seq != nil {
		pbMsg.Seq = uint32(*m.Seq)
	}
	return pbMsg
}

func msgFromPB(p *pb.Msg) (*MSG, error) {
	if len(p.Id) != 6 {
		return nil, ErrInvalidFrame
	}
	var id [6]byte
	copy(id[:], p.Id)

	msg := &MSG{
		ID:       id,
		FromNode: p.FromNode,
		Time:     FromEpoch(p.Timestamp),
		Channel:  p.Channel,
		Body:     p.Body,
		Author:   p.Author,
	}

	if len(p.ReplyTo) == 6 {
		var replyID [6]byte
		copy(replyID[:], p.ReplyTo)
		msg.ReplyTo = &replyID
	}

	if p.Seq > 0 {
		seq := int(p.Seq)
		msg.Seq = &seq
	}

	return msg, nil
}

func fragToPB(f *FRAG) *pb.Frag {
	return &pb.Frag{
		MsgId: f.MessageID[:],
		Idx:   uint32(f.Idx),
		Total: uint32(f.Total),
		Data:  f.Data,
	}
}

func fragFromPB(p *pb.Frag) (*FRAG, error) {
	if len(p.MsgId) != 6 {
		return nil, ErrInvalidFrame
	}
	var msgID [6]byte
	copy(msgID[:], p.MsgId)

	idx := int(p.Idx)
	total := int(p.Total)
	if total < 1 || total > MaxFragments || idx < 0 || idx >= total {
		return nil, ErrInvalidFrame
	}

	return &FRAG{
		MessageID: msgID,
		Idx:       idx,
		Total:     total,
		Data:      p.Data,
	}, nil
}

func svecToPB(s *SVEC) *pb.Svec {
	vec := make(map[string]uint32, len(s.Vector))
	for k, v := range s.Vector {
		vec[k] = uint32(v)
	}

	var gaps map[string]*pb.GapRanges
	if len(s.Gaps) > 0 {
		gaps = make(map[string]*pb.GapRanges, len(s.Gaps))
		for k, ranges := range s.Gaps {
			pbRanges := make([]*pb.GapRange, len(ranges))
			for i, r := range ranges {
				pbRanges[i] = &pb.GapRange{Start: uint32(r.Start), End: uint32(r.End)}
			}
			gaps[k] = &pb.GapRanges{Ranges: pbRanges}
		}
	}

	bloomFilters := make(map[string][]byte)
	if len(s.BloomFull) > 0 {
		bloomFilters = make(map[string][]byte, len(s.BloomFull))
		for node, bloomB64 := range s.BloomFull {
			bloomBytes, err := base64.StdEncoding.DecodeString(bloomB64)
			if err == nil {
				bloomFilters[node] = bloomBytes
			}
		}
	}

	bloomDeltas := make(map[string][]byte)
	if len(s.BloomDelta) > 0 {
		bloomDeltas = make(map[string][]byte, len(s.BloomDelta))
		for node, deltaB64 := range s.BloomDelta {
			deltaBytes, err := base64.StdEncoding.DecodeString(deltaB64)
			if err == nil {
				bloomDeltas[node] = deltaBytes
			}
		}
	}

	deltaSeq := make(map[string]uint64)
	if len(s.DeltaSeq) > 0 {
		deltaSeq = make(map[string]uint64, len(s.DeltaSeq))
		for node, seq := range s.DeltaSeq {
			deltaSeq[node] = seq
		}
	}

	return &pb.Svec{
		FromNode:     s.FromNode,
		Vector:       vec,
		Gaps:         gaps,
		BloomFilters: bloomFilters,
		BloomDeltas:  bloomDeltas,
		DeltaSeq:     deltaSeq,
	}
}

func svecFromPB(p *pb.Svec) (*SVEC, error) {
	vec := make(map[string]int, len(p.Vector))
	for k, v := range p.Vector {
		vec[k] = int(v)
	}

	gaps := make(map[string][]GapRange)
	if p.Gaps != nil {
		for k, v := range p.Gaps {
			ranges := make([]GapRange, len(v.Ranges))
			for i, r := range v.Ranges {
				ranges[i] = GapRange{Start: int(r.Start), End: int(r.End)}
			}
			gaps[k] = ranges
		}
	}

	bloomFull := make(map[string]string)
	if p.BloomFilters != nil {
		for node, bloomBytes := range p.BloomFilters {
			bloomFull[node] = base64.StdEncoding.EncodeToString(bloomBytes)
		}
	}

	bloomDelta := make(map[string]string)
	if p.BloomDeltas != nil {
		for node, deltaBytes := range p.BloomDeltas {
			bloomDelta[node] = base64.StdEncoding.EncodeToString(deltaBytes)
		}
	}

	deltaSeq := make(map[string]uint64)
	if p.DeltaSeq != nil {
		for node, seq := range p.DeltaSeq {
			deltaSeq[node] = seq
		}
	}

	return &SVEC{
		FromNode:    p.FromNode,
		Vector:      vec,
		Gaps:        gaps,
		BloomFull:   bloomFull,
		BloomDelta:  bloomDelta,
		DeltaSeq:    deltaSeq,
	}, nil
}

func reqToPB(r *REQ) *pb.Req {
	messageIDs := make([][]byte, len(r.MessageIDs))
	for i, id := range r.MessageIDs {
		messageIDs[i] = id[:]
	}

	missingDeltas := make([]*pb.DeltaGap, len(r.MissingDeltas))
	for i, gap := range r.MissingDeltas {
		missingDeltas[i] = &pb.DeltaGap{
			Node:     gap.Node,
			StartSeq: gap.StartSeq,
			EndSeq:   gap.EndSeq,
		}
	}

	return &pb.Req{
		FromNode:      r.FromNode,
		TargetNode:    r.TargetNode,
		AfterSeq:      uint32(r.AfterSeq),
		MessageIds:    messageIDs,
		MissingDeltas: missingDeltas,
	}
}

func reqFromPB(p *pb.Req) (*REQ, error) {
	var messageIDs [][6]byte
	for _, idBytes := range p.MessageIds {
		if len(idBytes) == 6 {
			var id [6]byte
			copy(id[:], idBytes)
			messageIDs = append(messageIDs, id)
		}
	}

	var missingDeltas []DeltaGap
	for _, gap := range p.MissingDeltas {
		missingDeltas = append(missingDeltas, DeltaGap{
			Node:     gap.Node,
			StartSeq: gap.StartSeq,
			EndSeq:   gap.EndSeq,
		})
	}

	return &REQ{
		FromNode:      p.FromNode,
		TargetNode:    p.TargetNode,
		AfterSeq:      int(p.AfterSeq),
		MessageIDs:    messageIDs,
		MissingDeltas: missingDeltas,
	}, nil
}
