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

// SVEC represents a state vector broadcast carrying the sender's view of network sequence numbers.
// Uses bloom filters for efficient message ID set representation.
type GapRange struct {
	Start int
	End   int
}

type SVEC struct {
	FromNode    string
	Vector      map[string]int          // Legacy vector clock (for backward compat)
	Gaps        map[string][]GapRange   // Legacy gap ranges (for backward compat)
	BloomFilters map[string]string      // node -> base64 encoded bloom filter bytes
}

func (s *SVEC) Type() FrameType { return FrameTypeSVEC }

func (s *SVEC) ToDict() map[string]string {
	entries := make([]string, 0, len(s.Vector))
	keys := sortedKeys(s.Vector)
	for _, k := range keys {
		entries = append(entries, fmt.Sprintf("%s:%d", k, s.Vector[k]))
	}
	d := map[string]string{
		"from": s.FromNode,
		"vec":  strings.Join(entries, ","),
	}
	if len(s.Gaps) > 0 {
		gapEntries := make([]string, 0)
		gapKeys := sortedGapKeys(s.Gaps)
		for _, k := range gapKeys {
			ranges := s.Gaps[k]
			rangeStrs := make([]string, len(ranges))
			for i, r := range ranges {
				if r.Start == r.End {
					rangeStrs[i] = strconv.Itoa(r.Start)
				} else {
					rangeStrs[i] = fmt.Sprintf("%d-%d", r.Start, r.End)
				}
			}
			gapEntries = append(gapEntries, fmt.Sprintf("%s:%s", k, strings.Join(rangeStrs, ";")))
		}
		d["gaps"] = strings.Join(gapEntries, ",")
	}
	if len(s.BloomFilters) > 0 {
		bloomEntries := make([]string, 0, len(s.BloomFilters))
		for node, bloomB64 := range s.BloomFilters {
			bloomEntries = append(bloomEntries, fmt.Sprintf("%s:%s", node, bloomB64))
		}
		d["bloom"] = strings.Join(bloomEntries, ",")
	}
	return d
}

func SVECFromDict(d map[string]string) (*SVEC, error) {
	fromNode := d["from"]
	if fromNode == "" {
		return nil, fmt.Errorf("from must be non-empty")
	}

	vector := make(map[string]int)
	vecStr := d["vec"]
	if vecStr != "" {
		for _, entry := range strings.Split(vecStr, ",") {
			if !strings.Contains(entry, ":") {
				continue
			}
			lastColon := strings.LastIndex(entry, ":")
			callsign := entry[:lastColon]
			seqStr := entry[lastColon+1:]
			seq, err := strconv.Atoi(seqStr)
			if err != nil {
				return nil, fmt.Errorf("invalid seq in vector: %s", entry)
			}
			vector[callsign] = seq
		}
	}

	gaps := make(map[string][]GapRange)
	gapsStr := d["gaps"]
	if gapsStr != "" {
		for _, entry := range strings.Split(gapsStr, ",") {
			if !strings.Contains(entry, ":") {
				continue
			}
			lastColon := strings.LastIndex(entry, ":")
			callsign := entry[:lastColon]
			rangesStr := entry[lastColon+1:]
			var ranges []GapRange
			for _, rStr := range strings.Split(rangesStr, ";") {
				if strings.Contains(rStr, "-") {
					parts := strings.Split(rStr, "-")
					start, _ := strconv.Atoi(parts[0])
					end, _ := strconv.Atoi(parts[1])
					ranges = append(ranges, GapRange{Start: start, End: end})
				} else {
					seq, _ := strconv.Atoi(rStr)
					ranges = append(ranges, GapRange{Start: seq, End: seq})
				}
			}
			if len(ranges) > 0 {
				gaps[callsign] = ranges
			}
		}
	}

	bloomFilters := make(map[string]string)
	bloomStr := d["bloom"]
	if bloomStr != "" {
		for _, entry := range strings.Split(bloomStr, ",") {
			if !strings.Contains(entry, ":") {
				continue
			}
			lastColon := strings.LastIndex(entry, ":")
			callsign := entry[:lastColon]
			bloomB64 := entry[lastColon+1:]
			bloomFilters[callsign] = bloomB64
		}
	}

	return &SVEC{
		FromNode:     fromNode,
		Vector:       vector,
		Gaps:         gaps,
		BloomFilters: bloomFilters,
	}, nil
}

// REQ represents a request for messages from a specific node.
// Can request by sequence (legacy) or by specific message IDs (new).
type REQ struct {
	FromNode    string
	TargetNode  string
	AfterSeq    int            // Legacy: request messages after this sequence
	MessageIDs  [][6]byte      // New: request specific message IDs
}

func (r *REQ) Type() FrameType { return FrameTypeREQ }

func (r *REQ) ToDict() map[string]string {
	d := map[string]string{
		"from":   r.FromNode,
		"target": r.TargetNode,
	}
	if r.AfterSeq > 0 {
		d["after"] = strconv.Itoa(r.AfterSeq)
	}
	if len(r.MessageIDs) > 0 {
		idStrs := make([]string, len(r.MessageIDs))
		for i, id := range r.MessageIDs {
			idStrs[i] = IDToHex(id)
		}
		d["ids"] = strings.Join(idStrs, ",")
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
	afterSeq := 0
	if afterStr, ok := d["after"]; ok && afterStr != "" {
		seq, err := strconv.Atoi(afterStr)
		if err != nil {
			return nil, fmt.Errorf("invalid after sequence: %s", afterStr)
		}
		afterSeq = seq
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

	return &REQ{
		FromNode:   fromNode,
		TargetNode: targetNode,
		AfterSeq:   afterSeq,
		MessageIDs: messageIDs,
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

func sortedGapKeys(m map[string][]GapRange) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
