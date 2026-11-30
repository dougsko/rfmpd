package protocol

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"time"
)

// GenerateMessageID produces a 6-byte deterministic ID from the sender, timestamp, and body.
func GenerateMessageID(fromNode string, epoch uint64, body string) [6]byte {
	h := sha256.New()
	h.Write([]byte(fromNode))
	binary.Write(h, binary.BigEndian, epoch)
	h.Write([]byte(body))
	var id [6]byte
	copy(id[:], h.Sum(nil)[:6])
	return id
}

// IDToHex converts a binary message ID to its 12-character hex display form.
func IDToHex(id [6]byte) string {
	return hex.EncodeToString(id[:])
}

// IDFromHex parses a 12-character hex string into a binary message ID.
func IDFromHex(s string) ([6]byte, error) {
	var id [6]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 6 {
		return id, fmt.Errorf("invalid message ID: %s", s)
	}
	copy(id[:], b)
	return id, nil
}

// ToEpoch converts a time.Time to a uint64 Unix epoch (millisecond precision) for wire encoding.
func ToEpoch(t time.Time) uint64 {
	return uint64(t.UnixMilli())
}

// FromEpoch converts a uint64 Unix epoch (millisecond precision) from the wire to a time.Time.
func FromEpoch(epoch uint64) time.Time {
	return time.UnixMilli(int64(epoch))
}

// FormatTimestamp formats a time as YYYYMMDDTHHMMSS.sssZ for API and storage use.
// The returned format includes fractional-milliseconds: 20060102T150405.000Z
func FormatTimestamp(t time.Time) string {
	return t.UTC().Format("20060102T150405.000Z")
}

// ParseTimestamp parses a timestamp string back to a time.Time. Accepts both
// millisecond-precision format (YYYYMMDDTHHMMSS.sssZ) and legacy second-precision
// format (YYYYMMDDTHHMMSSZ) for backward compatibility.
func ParseTimestamp(ts string) (time.Time, error) {
	// Try millisecond format first: 20060102T150405.000Z
	if t, err := time.Parse("20060102T150405.000Z", ts); err == nil {
		return t, nil
	}
	// Fall back to legacy second-precision format: 20060102T150405Z
	if t, err := time.Parse("20060102T150405Z", ts); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid timestamp: %s", ts)
}
