package encoding

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"

	"github.com/dougsko/rfmpd/internal/protocol"
)

func TestEncodingDebug(t *testing.T) {
	msg := &protocol.MSG{
		ID:       [6]byte{1,2,3,4,5,6},
		FromNode: "K3DEP-1",
		Time:     time.Now(),
		Channel:  "general",
		Body:     "test",
		Author:   "foo",
	}

	encoded, err := protocol.Encode(msg)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Raw protobuf (%d bytes): %s", len(encoded), hex.EncodeToString(encoded))

	// Test gzip
	enc, _ := DefaultRegistry.GetByName("gzip")
	gzipped, err := enc.Encode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Gzipped (%d bytes): %s", len(gzipped), hex.EncodeToString(gzipped))

	wrapped, _ := EncodeWithHeader(DefaultRegistry, "gzip", encoded)
	t.Logf("With header (%d bytes): %s", len(wrapped), hex.EncodeToString(wrapped))

	// Check for plaintext in gzipped
	found := false
	for i := 0; i < len(gzipped)-3; i++ {
		if gzipped[i] == 'K' && gzipped[i+1] == '3' && gzipped[i+2] == 'D' && gzipped[i+3] == 'E' {
			t.Logf("FOUND 'K3DE' at position %d in gzipped!", i)
			found = true
		}
		if gzipped[i] == 'g' && gzipped[i+1] == 'e' && gzipped[i+2] == 'n' && gzipped[i+3] == 'e' {
			t.Logf("FOUND 'gene' at position %d in gzipped!", i)
			found = true
		}
	}
	if !found {
		t.Log("No plaintext found in gzipped data - GOOD")
	}

	// Test randomxor
	xorEnc, _ := DefaultRegistry.GetByName("randomxor")
	xored, _ := xorEnc.Encode(encoded)
	t.Logf("RandomXOR (%d bytes): %s", len(xored), hex.EncodeToString(xored))

	wrapped2, _ := EncodeWithHeader(DefaultRegistry, "randomxor", encoded)
	t.Logf("RandomXOR with header (%d bytes): %s", len(wrapped2), hex.EncodeToString(wrapped2))
}

func TestPolynomialScramblerEncoderRoundTrip(t *testing.T) {
	enc := NewPolynomialScramblerEncoder()
	data := []byte("hello world test message with various data")

	encoded, err := enc.Encode(data)
	if err != nil {
		t.Fatal(err)
	}

	// Should have 2-byte seed + data
	if len(encoded) != 2+len(data) {
		t.Errorf("expected length %d, got %d", 2+len(data), len(encoded))
	}

	decoded, err := enc.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(decoded, data) {
		t.Errorf("decoded mismatch: %v != %v", decoded, data)
	}
}

func TestPolynomialScramblerEncoderWithHeader(t *testing.T) {
	data := []byte("test message for polynomial scrambler")
	wrapped, err := EncodeWithHeader(DefaultRegistry, "polyscramble", data)
	if err != nil {
		t.Fatal(err)
	}

	if len(wrapped) != 3+len(data) { // 1 byte encoding ID + 2 byte seed + data
		t.Errorf("expected length %d, got %d", 3+len(data), len(wrapped))
	}

	if wrapped[0] != 0x0F {
		t.Errorf("expected encoding ID 0x0F, got 0x%02x", wrapped[0])
	}

	decoded, err := DecodeWithHeader(DefaultRegistry, wrapped)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(decoded, data) {
		t.Errorf("decoded mismatch: %v != %v", decoded, data)
	}
}

func TestPolynomialScramblerEncoderNonDeterministic(t *testing.T) {
	enc := NewPolynomialScramblerEncoder()
	data := []byte("fixed input")

	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		encoded, err := enc.Encode(data)
		if err != nil {
			t.Fatal(err)
		}
		key := string(encoded)
		seen[key] = true
	}

	// Should have many distinct outputs due to random seed
	if len(seen) < 10 {
		t.Errorf("expected varied output, got only %d distinct encodings", len(seen))
	}
}