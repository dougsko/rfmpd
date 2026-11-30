package encoding

import (
	"bytes"
	"compress/gzip"
	"testing"
)

func TestNullEncoder(t *testing.T) {
	enc := &NullEncoder{}
	if enc.Name() != "none" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x00 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	data := []byte("hello world")
	out, err := enc.Encode(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, data) {
		t.Error("NullEncoder.Encode should be identity")
	}
	dec, err := enc.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(dec, data) {
		t.Error("NullEncoder.Decode should be identity")
	}
}

func TestGzipEncoderRoundTrip(t *testing.T) {
	enc := NewGzipEncoder(gzip.DefaultCompression)
	if enc.Name() != "gzip" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x01 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	// Use highly compressible data
	original := bytes.Repeat([]byte("Hello RFMP packet radio! "), 100)
	compressed, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= len(original) {
		t.Errorf("expected compression, got %d >= %d", len(compressed), len(original))
	}
	decoded, err := enc.Decode(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("round-trip mismatch")
	}
}

func TestRegistry(t *testing.T) {
	// Registry starts with none and gzip already registered via DefaultRegistry.
	r := NewRegistry()
	if err := r.Register(NewGzipEncoder(gzip.DefaultCompression)); err != nil {
		t.Fatalf("register gzip: %v", err)
	}
	// Duplicate ID should fail
	if err := r.Register(NewGzipEncoder(gzip.BestSpeed)); err == nil {
		t.Error("expected duplicate ID registration to fail")
	}
	// Lookup by name
	enc, ok := r.GetByName("gzip")
	if !ok || enc.Name() != "gzip" {
		t.Error("GetByName(gzip) failed")
	}
	// Lookup by ID
	enc, ok = r.GetByID(0x01)
	if !ok || enc.Name() != "gzip" {
		t.Error("GetByID(0x01) failed")
	}
	// "none" is special-cased even if not registered
	enc, ok = r.GetByName("none")
	if !ok || enc.Name() != "none" {
		t.Error("GetByName(none) failed")
	}
	// Unknown
	if _, ok := r.GetByName("bogus"); ok {
		t.Error("expected unknown name lookup to fail")
	}
	if _, ok := r.GetByID(0x7f); ok {
		t.Error("expected unknown ID lookup to fail")
	}
}

func TestEncodeDecodeWithHeader(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register(&NullEncoder{})
	_ = reg.Register(NewGzipEncoder(gzip.DefaultCompression))

	// Compressible payload that gzip will definitely shrink
	payload := bytes.Repeat([]byte("abc123"), 200)

	// gzip path
	wrapped, err := EncodeWithHeader(reg, "gzip", payload)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped[0] != 0x01 {
		t.Errorf("expected gzip header 0x01, got 0x%02x", wrapped[0])
	}
	unwrapped, err := DecodeWithHeader(reg, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, payload) {
		t.Error("gzip round-trip mismatch")
	}

	// none path
	wrapped, err = EncodeWithHeader(reg, "none", payload)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped[0] != 0x00 {
		t.Errorf("expected null header 0x00, got 0x%02x", wrapped[0])
	}
	unwrapped, err = DecodeWithHeader(reg, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, payload) {
		t.Error("none round-trip mismatch")
	}
}

func TestEncodeWithHeaderAlwaysAppliesEncoding(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register(NewGzipEncoder(gzip.DefaultCompression))

	// Tiny payload — gzip inflates it, but the encoding is still applied.
	tiny := []byte("hi")
	wrapped, err := EncodeWithHeader(reg, "gzip", tiny)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped[0] != 0x01 {
		t.Errorf("expected gzip header 0x01 even for tiny payload, got 0x%02x", wrapped[0])
	}
	if len(wrapped) <= len(tiny) {
		t.Logf("note: gzip expanded tiny payload from %d to %d bytes (expected)", len(tiny), len(wrapped))
	}
	unwrapped, err := DecodeWithHeader(reg, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, tiny) {
		t.Error("round-trip mismatch")
	}
}

func TestDecodeWithHeaderUnknownID(t *testing.T) {
	reg := NewRegistry()
	_, err := DecodeWithHeader(reg, []byte{0x7f, 0x00, 0x00})
	if err == nil {
		t.Error("expected error for unknown encoding ID")
	}
}

func TestDecodeWithHeaderEmpty(t *testing.T) {
	reg := NewRegistry()
	_, err := DecodeWithHeader(reg, nil)
	if err == nil {
		t.Error("expected error for empty input")
	}
}

func TestDeflateEncoderRoundTrip(t *testing.T) {
	enc := NewDeflateEncoder()
	if enc.Name() != "deflate" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x02 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	// Use compressible data
	original := bytes.Repeat([]byte("Hello RFMP packet radio! "), 50)
	compressed, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= len(original) {
		t.Errorf("expected compression, got %d >= %d", len(compressed), len(original))
	}
	decoded, err := enc.Decode(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("round-trip mismatch")
	}
}

func TestEncodeDecodeWithHeaderDeflate(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register(NewGzipEncoder(gzip.DefaultCompression))
	_ = reg.Register(NewDeflateEncoder())

	// Compressible payload
	payload := bytes.Repeat([]byte("abc123"), 200)

	// deflate path
	wrapped, err := EncodeWithHeader(reg, "deflate", payload)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped[0] != 0x02 {
		t.Errorf("expected deflate header 0x02, got 0x%02x", wrapped[0])
	}
	unwrapped, err := DecodeWithHeader(reg, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, payload) {
		t.Error("deflate round-trip mismatch")
	}
}

func TestXorEncoderRoundTrip(t *testing.T) {
	enc := NewXorEncoder(0xAA)
	if enc.Name() != "xor" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x03 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! This is a secret message.")
	obfuscated, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(obfuscated, original) {
		t.Error("XOR should change the bytes")
	}
	decoded, err := enc.Decode(obfuscated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("XOR round-trip mismatch")
	}
}

func TestEncodeDecodeWithHeaderXor(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register(NewXorEncoder(0xAA))

	payload := []byte("obfuscate me")
	wrapped, err := EncodeWithHeader(reg, "xor", payload)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped[0] != 0x03 {
		t.Errorf("expected xor header 0x03, got 0x%02x", wrapped[0])
	}
	unwrapped, err := DecodeWithHeader(reg, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, payload) {
		t.Error("xor header round-trip mismatch")
	}
}

func TestReverseEncoderRoundTrip(t *testing.T) {
	enc := NewReverseEncoder()
	if enc.Name() != "reverse" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x04 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! packet radio.")
	obfuscated, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(obfuscated) != len(original) {
		t.Errorf("length changed: %d != %d", len(obfuscated), len(original))
	}
	if bytes.Equal(obfuscated, original) {
		t.Error("Reverse should change the bytes")
	}
	decoded, err := enc.Decode(obfuscated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("reverse round-trip mismatch")
	}
}

func TestShiftEncoderRoundTrip(t *testing.T) {
	enc := NewShiftEncoder(0x5A)
	if enc.Name() != "shift" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x05 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! packet radio.")
	obfuscated, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(obfuscated, original) {
		t.Error("Shift should change the bytes")
	}
	decoded, err := enc.Decode(obfuscated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("shift round-trip mismatch")
	}
	// Parseable round-trip through the header wrapper.
	reg := NewRegistry()
	_ = reg.Register(NewShiftEncoder(0x5A))
	wrapped, err := EncodeWithHeader(reg, "shift", original)
	if err != nil {
		t.Fatal(err)
	}
	if wrapped[0] != 0x05 {
		t.Errorf("expected shift header 0x05, got 0x%02x", wrapped[0])
	}
	unwrapped, err := DecodeWithHeader(reg, wrapped)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unwrapped, original) {
		t.Error("shift header round-trip mismatch")
	}
}

func TestNibbleSwapEncoderRoundTrip(t *testing.T) {
	enc := NewNibbleSwapEncoder()
	if enc.Name() != "nibbleswap" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x06 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte{0xA5, 0x3B, 0xC7, 0x81, 0x0F, 0xE2}
	obfuscated, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(obfuscated) != len(original) {
		t.Errorf("length changed: %d != %d", len(obfuscated), len(original))
	}
	// Nibble swap is its own inverse, so decode should return original
	decoded, err := enc.Decode(obfuscated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("nibbleswap round-trip mismatch")
	}
}

func TestBitRotateEncoderRoundTrip(t *testing.T) {
	enc := NewBitRotateEncoder(1)
	if enc.Name() != "bitrotate" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x07 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte{0x01, 0x80, 0xFF, 0xAB, 0x3C}
	obfuscated, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := enc.Decode(obfuscated)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("bitrotate round-trip mismatch")
	}
}

func TestZlibEncoderRoundTrip(t *testing.T) {
	enc := NewZlibEncoder()
	if enc.Name() != "zlib" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x08 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := bytes.Repeat([]byte("Hello RFMP packet radio! "), 50)
	compressed, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= len(original) {
		t.Errorf("expected compression, got %d >= %d", len(compressed), len(original))
	}
	decoded, err := enc.Decode(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("zlib round-trip mismatch")
	}
}

func TestBase64EncoderRoundTrip(t *testing.T) {
	enc := NewBase64Encoder()
	if enc.Name() != "base64" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x09 {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! \x00\x01\x02 packet radio.")
	encoded, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	// base64 output should be larger and ASCII-safe
	if len(encoded) <= len(original) {
		t.Errorf("expected base64 expansion, got %d <= %d", len(encoded), len(original))
	}
	decoded, err := enc.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("base64 round-trip mismatch")
	}
}

func TestLzwEncoderRoundTrip(t *testing.T) {
	enc := NewLzwEncoder()
	if enc.Name() != "lzw" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x0A {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := bytes.Repeat([]byte("Hello RFMP packet radio! "), 50)
	compressed, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := enc.Decode(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("lzw round-trip mismatch")
	}
}

func TestBase32EncoderRoundTrip(t *testing.T) {
	enc := NewBase32Encoder()
	if enc.Name() != "base32" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x0B {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! packet radio.")
	encoded, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := enc.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("base32 round-trip mismatch")
	}
}

func TestHexEncoderRoundTrip(t *testing.T) {
	enc := NewHexEncoder()
	if enc.Name() != "hex" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x0C {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! packet radio.")
	encoded, err := enc.Encode(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := enc.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, original) {
		t.Error("hex round-trip mismatch")
	}
}

func TestRandomXorEncoderRoundTrip(t *testing.T) {
	enc := NewRandomXorEncoder()
	if enc.Name() != "randomxor" {
		t.Errorf("Name: got %q", enc.Name())
	}
	if enc.EncodingID() != 0x0D {
		t.Errorf("EncodingID: got 0x%02x", enc.EncodingID())
	}
	original := []byte("Hello, RFMP! packet radio.")
	// Every encode should round-trip.
	for i := 0; i < 20; i++ {
		encoded, err := enc.Encode(original)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := enc.Decode(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decoded, original) {
			t.Error("randomxor round-trip mismatch")
		}
	}
}

func TestRandomXorEncoderPolymorphic(t *testing.T) {
	enc := NewRandomXorEncoder()
	original := []byte("the same plaintext every time")

	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		encoded, err := enc.Encode(original)
		if err != nil {
			t.Fatal(err)
		}
		key := string(encoded)
		if !seen[key] {
			seen[key] = true
		}
	}
	// The vast majority of encodings should be unique. With a random 8-bit
	// key, collisions are possible, so require at least 10 distinct outputs
	// out of 50 — a strong signal the output is non-deterministic.
	if len(seen) < 10 {
		t.Errorf("expected polymorphic (varied) output, got only %d distinct encodings", len(seen))
	}
}

func TestDefaultRegistryHasEncoders(t *testing.T) {
	for _, name := range []string{"none", "gzip", "deflate", "xor", "reverse", "shift", "nibbleswap", "bitrotate", "lzw", "base32", "hex", "zlib", "base64", "randomxor"} {
		if _, ok := DefaultRegistry.GetByName(name); !ok {
			t.Errorf("DefaultRegistry missing encoder %q", name)
		}
	}
}
