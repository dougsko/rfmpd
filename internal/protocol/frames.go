package protocol

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

type FrameType string

const (
	FrameTypeMSG  FrameType = "MSG"
	FrameTypeFRAG FrameType = "FRAG"
	FrameTypeSVEC FrameType = "SVEC"
	FrameTypeREQ  FrameType = "REQ"
)

// Frame is the interface implemented by all RFMP frame types (MSG, FRAG, SVEC).
type Frame interface {
	Type() FrameType
	ToDict() map[string]string
}

// MSG represents a message frame with a unique ID, sender, timestamp, channel, and body.
type MSG struct {
	ID       [6]byte
	FromNode string
	Time     time.Time
	Channel  string
	ReplyTo  *[6]byte
	Body     string
	Seq      *int
	Author   string
}

func (m *MSG) Type() FrameType { return FrameTypeMSG }

func (m *MSG) ToDict() map[string]string {
	reply := ""
	if m.ReplyTo != nil {
		reply = hex.EncodeToString(m.ReplyTo[:])
	}
	d := map[string]string{
		"id":     IDToHex(m.ID),
		"from":   m.FromNode,
		"time":   FormatTimestamp(m.Time),
		"chan":   m.Channel,
		"reply":  reply,
		"body":   m.Body,
		"author": m.Author,
	}
	if m.Seq != nil {
		d["seq"] = strconv.Itoa(*m.Seq)
	}
	return d
}

func MSGFromDict(d map[string]string) (*MSG, error) {
	id, err := IDFromHex(d["id"])
	if err != nil {
		return nil, err
	}

	channel := d["chan"]
	if !isValidChannel(channel) {
		return nil, fmt.Errorf("channel must be ASCII without uppercase letters")
	}

	ts, err := ParseTimestamp(d["time"])
	if err != nil {
		return nil, err
	}

	msg := &MSG{
		ID:       id,
		FromNode: d["from"],
		Time:     ts,
		Channel:  channel,
		Body:     d["body"],
	}

	reply := d["reply"]
	if reply != "" && reply != "-" {
		replyID, err := IDFromHex(reply)
		if err != nil {
			return nil, fmt.Errorf("invalid reply_to ID: %s", reply)
		}
		msg.ReplyTo = &replyID
	}

	if seqStr, ok := d["seq"]; ok && seqStr != "" {
		seq, err := strconv.Atoi(seqStr)
		if err != nil || seq < 1 {
			return nil, fmt.Errorf("seq must be >= 1, got %s", seqStr)
		}
		msg.Seq = &seq
	}

	msg.Author = d["author"]

	return msg, nil
}

func isValidChannel(ch string) bool {
	for _, c := range ch {
		if c > 127 {
			return false
		}
		if c >= 'A' && c <= 'Z' {
			return false
		}
	}
	return true
}

// FRAG represents a fragment of a message that exceeded the transmission threshold.
type FRAG struct {
	MessageID [6]byte
	Idx       int
	Total     int
	Data      []byte
}

func (f *FRAG) Type() FrameType { return FrameTypeFRAG }

func (f *FRAG) ToDict() map[string]string {
	return map[string]string{
		"msgid": IDToHex(f.MessageID),
		"idx":   strconv.Itoa(f.Idx),
		"total": strconv.Itoa(f.Total),
		"data":  hex.EncodeToString(f.Data),
	}
}

func FRAGFromDict(d map[string]string) (*FRAG, error) {
	msgID, err := IDFromHex(d["msgid"])
	if err != nil {
		return nil, err
	}
	idx, err := strconv.Atoi(d["idx"])
	if err != nil {
		return nil, fmt.Errorf("invalid idx: %s", d["idx"])
	}
	total, err := strconv.Atoi(d["total"])
	if err != nil {
		return nil, fmt.Errorf("invalid total: %s", d["total"])
	}
	if idx < 0 || idx >= total {
		return nil, fmt.Errorf("invalid fragment index %d/%d", idx, total)
	}
	data, err := hex.DecodeString(d["data"])
	if err != nil {
		return nil, fmt.Errorf("invalid hex data: %w", err)
	}
	return &FRAG{
		MessageID: msgID,
		Idx:       idx,
		Total:     total,
		Data:      data,
	}, nil
}

// DeltaGap represents a range of missing delta sequence numbers for a node.
type DeltaGap struct {
	Node     string
	StartSeq uint64
	EndSeq   uint64
}

// SVEC represents a state vector broadcast carrying bloom filters for message ID-based sync.
type SVEC struct {
	FromNode    string
	BloomFull   map[string]string       // node -> base64 encoded full bloom filter bytes
	BloomDelta  map[string]string       // node -> base64 encoded delta bloom filter bytes
	DeltaSeq    map[string]uint64       // node -> delta sequence number
}

func (s *SVEC) Type() FrameType { return FrameTypeSVEC }

func (s *SVEC) ToDict() map[string]string {
	d := map[string]string{
		"from": s.FromNode,
	}
	if len(s.BloomFull) > 0 {
		bloomEntries := make([]string, 0, len(s.BloomFull))
		for node, bloomB64 := range s.BloomFull {
			bloomEntries = append(bloomEntries, fmt.Sprintf("%s:%s", node, bloomB64))
		}
		d["bloom"] = strings.Join(bloomEntries, ",")
	}
	if len(s.BloomDelta) > 0 {
		deltaEntries := make([]string, 0, len(s.BloomDelta))
		for node, deltaB64 := range s.BloomDelta {
			deltaEntries = append(deltaEntries, fmt.Sprintf("%s:%s", node, deltaB64))
		}
		d["bloom_delta"] = strings.Join(deltaEntries, ",")
	}
	if len(s.DeltaSeq) > 0 {
		seqEntries := make([]string, 0, len(s.DeltaSeq))
		for node, seq := range s.DeltaSeq {
			seqEntries = append(seqEntries, fmt.Sprintf("%s:%d", node, seq))
		}
		d["delta_seq"] = strings.Join(seqEntries, ",")
	}
	return d
}

func SVECFromDict(d map[string]string) (*SVEC, error) {
	fromNode := d["from"]
	if fromNode == "" {
		return nil, fmt.Errorf("from must be non-empty")
	}

	bloomFull := make(map[string]string)
	bloomStr := d["bloom"]
	if bloomStr != "" {
		for _, entry := range strings.Split(bloomStr, ",") {
			if !strings.Contains(entry, ":") {
				continue
			}
			lastColon := strings.LastIndex(entry, ":")
			callsign := entry[:lastColon]
			bloomB64 := entry[lastColon+1:]
			bloomFull[callsign] = bloomB64
		}
	}

	bloomDelta := make(map[string]string)
	deltaStr := d["bloom_delta"]
	if deltaStr != "" {
		for _, entry := range strings.Split(deltaStr, ",") {
			if !strings.Contains(entry, ":") {
				continue
			}
			lastColon := strings.LastIndex(entry, ":")
			callsign := entry[:lastColon]
			deltaB64 := entry[lastColon+1:]
			bloomDelta[callsign] = deltaB64
		}
	}

	deltaSeq := make(map[string]uint64)
	deltaSeqStr := d["delta_seq"]
	if deltaSeqStr != "" {
		for _, entry := range strings.Split(deltaSeqStr, ",") {
			if !strings.Contains(entry, ":") {
				continue
			}
			lastColon := strings.LastIndex(entry, ":")
			callsign := entry[:lastColon]
			seqStr := entry[lastColon+1:]
			seq, err := strconv.ParseUint(seqStr, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid delta seq: %s", entry)
			}
			deltaSeq[callsign] = seq
		}
	}

	return &SVEC{
		FromNode:    fromNode,
		BloomFull:   bloomFull,
		BloomDelta:  bloomDelta,
		DeltaSeq:    deltaSeq,
	}, nil
}

// REQ represents a request for messages from a specific node.
// Can request by specific message IDs or by missing delta sequences.
type REQ struct {
	FromNode      string
	TargetNode    string
	MessageIDs    [][6]byte      // Request specific message IDs
	MissingDeltas []DeltaGap     // Request missing delta sequence ranges
}

func (r *REQ) Type() FrameType { return FrameTypeREQ }

func (r *REQ) ToDict() map[string]string {
	d := map[string]string{
		"from":   r.FromNode,
		"target": r.TargetNode,
	}
	if len(r.MessageIDs) > 0 {
		idStrs := make([]string, len(r.MessageIDs))
		for i, id := range r.MessageIDs {
			idStrs[i] = IDToHex(id)
		}
		d["ids"] = strings.Join(idStrs, ",")
	}
	if len(r.MissingDeltas) > 0 {
		gapStrs := make([]string, len(r.MissingDeltas))
		for i, gap := range r.MissingDeltas {
			gapStrs[i] = fmt.Sprintf("%s:%d-%d", gap.Node, gap.StartSeq, gap.EndSeq)
		}
		d["missing_deltas"] = strings.Join(gapStrs, ",")
	}
	return d
}

func REQFromDict(d map[string]string) (*REQ, error) {
	fromNode := d["from"]
	if fromNode == "" {
		return nil, fmt.Errorf("from must be non-empty")
	}
	targetNode := d["target"]
	if targetNode == "" {
		return nil, fmt.Errorf("target must be non-empty")
	}

	var messageIDs [][6]byte
	if idsStr, ok := d["ids"]; ok && idsStr != "" {
		for _, idStr := range strings.Split(idsStr, ",") {
			id, err := IDFromHex(idStr)
			if err != nil {
				return nil, fmt.Errorf("invalid message ID: %s", idStr)
			}
			messageIDs = append(messageIDs, id)
		}
	}

	var missingDeltas []DeltaGap
	if deltasStr, ok := d["missing_deltas"]; ok && deltasStr != "" {
		for _, entry := range strings.Split(deltasStr, ",") {
			// Format: node:start-end
			parts := strings.Split(entry, ":")
			if len(parts) != 2 {
				continue
			}
			node := parts[0]
			rangeParts := strings.Split(parts[1], "-")
			if len(rangeParts) != 2 {
				continue
			}
			startSeq, _ := strconv.ParseUint(rangeParts[0], 10, 64)
			endSeq, _ := strconv.ParseUint(rangeParts[1], 10, 64)
			missingDeltas = append(missingDeltas, DeltaGap{
				Node:     node,
				StartSeq: startSeq,
				EndSeq:   endSeq,
			})
		}
	}

	return &REQ{
		FromNode:      fromNode,
		TargetNode:    targetNode,
		MessageIDs:    messageIDs,
		MissingDeltas: missingDeltas,
	}, nil
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
