package encoding

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/lzw"
	"compress/zlib"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

var (
	ErrUnknownEncoding = errors.New("unknown encoding")
	ErrDecodeFailed    = errors.New("decode failed")
)

// Encoder defines the interface for payload encoding/decoding.
// Implementations handle compression or other transformations of the
// protobuf-encoded Frame payload before KISS framing.
type Encoder interface {
	// Name returns the human-readable name of this encoding.
	Name() string

	// EncodingID returns the single-byte wire identifier for this encoding.
	// 0x00 is reserved for "none" (no encoding).
	EncodingID() byte

	// Encode compresses/transforms the payload.
	Encode(data []byte) ([]byte, error)

	// Decode decompresses/reverts the payload.
	Decode(data []byte) ([]byte, error)
}

// Registry holds available encoders by their wire ID.
type Registry struct {
	byID   map[byte]Encoder
	byName map[string]Encoder
}

func NewRegistry() *Registry {
	return &Registry{
		byID:   make(map[byte]Encoder),
		byName: make(map[string]Encoder),
	}
}

func (r *Registry) Register(e Encoder) error {
	if e.EncodingID() == 0x00 {
		return errors.New("encoding ID 0x00 reserved for 'none'")
	}
	if _, exists := r.byID[e.EncodingID()]; exists {
		return fmt.Errorf("encoding ID 0x%02x already registered", e.EncodingID())
	}
	if _, exists := r.byName[e.Name()]; exists {
		return fmt.Errorf("encoding name %q already registered", e.Name())
	}
	r.byID[e.EncodingID()] = e
	r.byName[e.Name()] = e
	return nil
}

func (r *Registry) GetByID(id byte) (Encoder, bool) {
	if id == 0x00 {
		return &NullEncoder{}, true
	}
	e, ok := r.byID[id]
	return e, ok
}

func (r *Registry) GetByName(name string) (Encoder, bool) {
	if name == "none" {
		return &NullEncoder{}, true
	}
	e, ok := r.byName[name]
	return e, ok
}

// NullEncoder is the default no-op encoder (ID 0x00).
type NullEncoder struct{}

func (n *NullEncoder) Name() string                       { return "none" }
func (n *NullEncoder) EncodingID() byte                   { return 0x00 }
func (n *NullEncoder) Encode(data []byte) ([]byte, error) { return data, nil }
func (n *NullEncoder) Decode(data []byte) ([]byte, error) { return data, nil }

// GzipEncoder implements gzip compression (ID 0x01).
type GzipEncoder struct {
	level int
}

func NewGzipEncoder(level int) *GzipEncoder {
	if level < gzip.BestSpeed || level > gzip.BestCompression {
		level = gzip.DefaultCompression
	}
	return &GzipEncoder{level: level}
}

func (g *GzipEncoder) Name() string     { return "gzip" }
func (g *GzipEncoder) EncodingID() byte { return 0x01 }

func (g *GzipEncoder) Encode(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, g.level)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (g *GzipEncoder) Decode(data []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	decompressed, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	if err := zr.Close(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return decompressed, nil
}

// DeflateEncoder implements deflate compression (ID 0x02).
type DeflateEncoder struct{}

func NewDeflateEncoder() *DeflateEncoder {
	return &DeflateEncoder{}
}

func (d *DeflateEncoder) Name() string     { return "deflate" }
func (d *DeflateEncoder) EncodingID() byte { return 0x02 }

func (d *DeflateEncoder) Encode(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (d *DeflateEncoder) Decode(data []byte) ([]byte, error) {
	zr := flate.NewReader(bytes.NewReader(data))
	decompressed, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return decompressed, nil
}

// ReverseEncoder obfuscates payloads by reversing byte order (ID 0x04).
type ReverseEncoder struct{}

func NewReverseEncoder() *ReverseEncoder {
	return &ReverseEncoder{}
}

func (r *ReverseEncoder) Name() string     { return "reverse" }
func (r *ReverseEncoder) EncodingID() byte { return 0x04 }

func (r *ReverseEncoder) Encode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	out := make([]byte, len(data))
	for i, j := 0, len(data)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = data[j], data[i]
	}
	return out, nil
}

func (r *ReverseEncoder) Decode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[len(data)-1-i]
	}
	return out, nil
}

// ShiftEncoder applies a cyclic byte shift to each byte (ID 0x05).
// Out[i] = (data[i] + shift) mod 256; shift 0x00 is identity.
type ShiftEncoder struct {
	shift byte
}

func NewShiftEncoder(shift byte) *ShiftEncoder {
	return &ShiftEncoder{shift: shift}
}

func (s *ShiftEncoder) Name() string     { return "shift" }
func (s *ShiftEncoder) EncodingID() byte { return 0x05 }

func (s *ShiftEncoder) Encode(data []byte) ([]byte, error) {
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[i] + s.shift
	}
	return out, nil
}

func (s *ShiftEncoder) Decode(data []byte) ([]byte, error) {
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[i] - s.shift
	}
	return out, nil
}

// ZlibEncoder implements zlib compression (ID 0x08).
// Same DEFLATE core as gzip/deflate but with a zlib wrapper.
type ZlibEncoder struct{}

func NewZlibEncoder() *ZlibEncoder {
	return &ZlibEncoder{}
}

func (z *ZlibEncoder) Name() string     { return "zlib" }
func (z *ZlibEncoder) EncodingID() byte { return 0x08 }

func (z *ZlibEncoder) Encode(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (z *ZlibEncoder) Decode(data []byte) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	defer zr.Close()
	decompressed, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return decompressed, nil
}

// RandomXorEncoder implements per-message randomized XOR (ID 0x0D).
// Each Encode generates a fresh random key, so the same plaintext produces
// different ciphertext.
type RandomXorEncoder struct{}

func NewRandomXorEncoder() *RandomXorEncoder {
	return &RandomXorEncoder{}
}

func (r *RandomXorEncoder) Name() string     { return "randomxor" }
func (r *RandomXorEncoder) EncodingID() byte { return 0x0D }

func (r *RandomXorEncoder) Encode(data []byte) ([]byte, error) {
	key := make([]byte, 1)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	ct := make([]byte, len(data))
	for i := range data {
		ct[i] = data[i] ^ key[0]
	}
	out := make([]byte, 0, 1+len(ct))
	out = append(out, key[0])
	out = append(out, ct...)
	return out, nil
}

func (r *RandomXorEncoder) Decode(data []byte) ([]byte, error) {
	if len(data) < 1 {
		return nil, fmt.Errorf("%w: empty payload for randomized XOR", ErrDecodeFailed)
	}
	key := data[0]
	ct := data[1:]
	out := make([]byte, len(ct))
	for i := range ct {
		out[i] = ct[i] ^ key
	}
	return out, nil
}

// PolynomialScramblerEncoder implements a self-synchronizing LFSR scrambler (ID 0x0F).
// Uses a 16-bit maximal-length LFSR (polynomial x^16 + x^14 + x^13 + x^11 + 1)
// seeded per-message. The LFSR state is transmitted as a 2-byte seed prefix.
// Self-synchronizing: after 16 bytes of correct data, decoder recovers sync.
type PolynomialScramblerEncoder struct{}

func NewPolynomialScramblerEncoder() *PolynomialScramblerEncoder {
	return &PolynomialScramblerEncoder{}
}

func (p *PolynomialScramblerEncoder) Name() string     { return "polyscramble" }
func (p *PolynomialScramblerEncoder) EncodingID() byte { return 0x0F }

// LFSR polynomial: x^16 + x^14 + x^13 + x^11 + 1 (0x8000 | 0x2000 | 0x1000 | 0x0800 | 0x0001 = 0xB801)
// Maximal length (65535) for 16-bit LFSR
const lfsrPoly = 0xB801

func (p *PolynomialScramblerEncoder) Encode(data []byte) ([]byte, error) {
	// Generate random 16-bit seed (non-zero)
	seedBytes := make([]byte, 2)
	if _, err := rand.Read(seedBytes); err != nil {
		return nil, err
	}
	seed := uint16(seedBytes[0])<<8 | uint16(seedBytes[1])
	if seed == 0 {
		seed = 1 // LFSR cannot be zero
	}

	lfsr := seed
	ct := make([]byte, len(data))
	for i := range data {
		// Output bit is MSB of LFSR
		keystream := byte(lfsr >> 8)
		ct[i] = data[i] ^ keystream

		// Step LFSR
		bit := (lfsr & 1) != 0
		lfsr >>= 1
		if bit {
			lfsr ^= lfsrPoly
		}
	}

	// Prepend 2-byte seed (big-endian)
	out := make([]byte, 0, 2+len(ct))
	out = append(out, byte(seed>>8), byte(seed&0xFF))
	out = append(out, ct...)
	return out, nil
}

func (p *PolynomialScramblerEncoder) Decode(data []byte) ([]byte, error) {
	if len(data) < 2 {
		return nil, fmt.Errorf("%w: payload too short for seed", ErrDecodeFailed)
	}

	// Read 16-bit seed
	seed := uint16(data[0])<<8 | uint16(data[1])
	if seed == 0 {
		return nil, fmt.Errorf("%w: invalid zero seed", ErrDecodeFailed)
	}

	lfsr := seed
	ct := data[2:]
	out := make([]byte, len(ct))
	for i := range ct {
		keystream := byte(lfsr >> 8)
		out[i] = ct[i] ^ keystream

		// Step LFSR
		bit := (lfsr & 1) != 0
		lfsr >>= 1
		if bit {
			lfsr ^= lfsrPoly
		}
	}
	return out, nil
}

// Base64Encoder applies standard base64 encoding (ID 0x09).
// Not compression — it inflates by ~33% — but produces ASCII-safe text,
// useful for text-only transports.
type Base64Encoder struct{}

func NewBase64Encoder() *Base64Encoder {
	return &Base64Encoder{}
}

func (b *Base64Encoder) Name() string     { return "base64" }
func (b *Base64Encoder) EncodingID() byte { return 0x09 }

func (b *Base64Encoder) Encode(data []byte) ([]byte, error) {
	out := make([]byte, base64.StdEncoding.EncodedLen(len(data)))
	base64.StdEncoding.Encode(out, data)
	return out, nil
}

func (b *Base64Encoder) Decode(data []byte) ([]byte, error) {
	out := make([]byte, base64.StdEncoding.DecodedLen(len(data)))
	n, err := base64.StdEncoding.Decode(out, data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return out[:n], nil
}

// LzwEncoder implements LZW compression (ID 0x0A).
// LZW is the deflate-free compressor used in GIF/TIFF; it produces a
// reasonably compact token stream for this lightweight payload format.
type LzwEncoder struct{}

func NewLzwEncoder() *LzwEncoder {
	return &LzwEncoder{}
}

func (l *LzwEncoder) Name() string     { return "lzw" }
func (l *LzwEncoder) EncodingID() byte { return 0x0E }

func (l *LzwEncoder) Encode(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := lzw.NewWriter(&buf, lzw.LSB, 8)
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (l *LzwEncoder) Decode(data []byte) ([]byte, error) {
	zr := lzw.NewReader(bytes.NewReader(data), lzw.LSB, 8)
	defer zr.Close()
	decompressed, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return decompressed, nil
}

// Base32Encoder applies standard RFC 4648 base32 encoding (ID 0x0B).
// Like base64 but case-insensitive alphabet (A-Z, 2-7) — ~20% smaller output.
type Base32Encoder struct{}

func NewBase32Encoder() *Base32Encoder {
	return &Base32Encoder{}
}

func (b *Base32Encoder) Name() string     { return "base32" }
func (b *Base32Encoder) EncodingID() byte { return 0x0B }

func (b *Base32Encoder) Encode(data []byte) ([]byte, error) {
	out := make([]byte, base32.StdEncoding.EncodedLen(len(data)))
	base32.StdEncoding.Encode(out, data)
	return out, nil
}

func (b *Base32Encoder) Decode(data []byte) ([]byte, error) {
	out := make([]byte, base32.StdEncoding.DecodedLen(len(data)))
	n, err := base32.StdEncoding.Decode(out, data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return out[:n], nil
}

// HexEncoder applies hex encoding (ID 0x0C).
// Text-safe, case-insensitive decode, but expands by ~2x — typically only for
// debugging or text-only transports, not recommended for RF payload size.
type HexEncoder struct{}

func NewHexEncoder() *HexEncoder {
	return &HexEncoder{}
}

func (h *HexEncoder) Name() string     { return "hex" }
func (h *HexEncoder) EncodingID() byte { return 0x0C }

func (h *HexEncoder) Encode(data []byte) ([]byte, error) {
	out := make([]byte, hex.EncodedLen(len(data)))
	hex.Encode(out, data)
	return out, nil
}

func (h *HexEncoder) Decode(data []byte) ([]byte, error) {
	out := make([]byte, hex.DecodedLen(len(data)))
	n, err := hex.Decode(out, data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return out[:n], nil
}

// NibbleSwapEncoder swaps the high and low nibbles of each byte (ID 0x06).
// Its own inverse: swapping twice returns the original.
// Self-inverse, no allocation needed.
type NibbleSwapEncoder struct{}

func NewNibbleSwapEncoder() *NibbleSwapEncoder {
	return &NibbleSwapEncoder{}
}

func (n *NibbleSwapEncoder) Name() string     { return "nibbleswap" }
func (n *NibbleSwapEncoder) EncodingID() byte { return 0x06 }

func (n *NibbleSwapEncoder) Encode(data []byte) ([]byte, error) {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = (b << 4) | (b >> 4)
	}
	return out, nil
}

func (n *NibbleSwapEncoder) Decode(data []byte) ([]byte, error) {
	// Nibble swap is its own inverse
	return n.Encode(data)
}

// BitRotateEncoder rotates bits within each byte (ID 0x07).
// rot=1 moves each bit left by one position (LSB wraps to MSB).
// rot=2 moves two positions, etc. Default rot=1.
type BitRotateEncoder struct {
	rot byte
}

func NewBitRotateEncoder(rot byte) *BitRotateEncoder {
	return &BitRotateEncoder{rot: rot}
}

func (b *BitRotateEncoder) Name() string     { return "bitrotate" }
func (b *BitRotateEncoder) EncodingID() byte { return 0x07 }

func (b *BitRotateEncoder) Encode(data []byte) ([]byte, error) {
	out := make([]byte, len(data))
	for i, byteVal := range data {
		// Rotate left by b.rot positions within 8 bits
		result := (byteVal << b.rot) | (byteVal >> (8 - b.rot))
		out[i] = result
	}
	return out, nil
}

func (b *BitRotateEncoder) Decode(data []byte) ([]byte, error) {
	// Rotate right by b.rot positions to reverse the left rotation
	out := make([]byte, len(data))
	for i, byteVal := range data {
		result := (byteVal >> b.rot) | (byteVal << (8 - b.rot))
		out[i] = result
	}
	return out, nil
}

// XorEncoder implements fixed-key XOR (ID 0x03).
type XorEncoder struct {
	key byte
}

func NewXorEncoder(key byte) *XorEncoder {
	return &XorEncoder{key: key}
}

func (x *XorEncoder) Name() string     { return "xor" }
func (x *XorEncoder) EncodingID() byte { return 0x03 }

func (x *XorEncoder) Encode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[i] ^ x.key
	}
	return out, nil
}

func (x *XorEncoder) Decode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[i] ^ x.key
	}
	return out, nil
}

// DefaultRegistry is the global encoder registry with built-in encoders registered.
var DefaultRegistry = func() *Registry {
	r := NewRegistry()
	_ = r.Register(&NullEncoder{})
	_ = r.Register(NewGzipEncoder(gzip.BestCompression))
	_ = r.Register(NewDeflateEncoder())
	_ = r.Register(NewXorEncoder(0xAA))
	_ = r.Register(NewReverseEncoder())
	_ = r.Register(NewShiftEncoder(0x5A))
	_ = r.Register(NewNibbleSwapEncoder())
	_ = r.Register(NewBitRotateEncoder(1))
	_ = r.Register(NewLzwEncoder())
	_ = r.Register(NewBase32Encoder())
	_ = r.Register(NewHexEncoder())
	_ = r.Register(NewZlibEncoder())
	_ = r.Register(NewBase64Encoder())
	_ = r.Register(NewRandomXorEncoder())
	_ = r.Register(NewPolynomialScramblerEncoder())
	return r
}()

// EncodeWithHeader wraps payload with a single-byte encoding ID prefix.
// Wire format: [encoding_id][encoded_payload]
func EncodeWithHeader(reg *Registry, encodingName string, data []byte) ([]byte, error) {
	enc, ok := reg.GetByName(encodingName)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEncoding, encodingName)
	}
	encoded, err := enc.Encode(data)
	if err != nil {
		return nil, err
	}
	// Prepend encoding ID
	result := make([]byte, 1+len(encoded))
	result[0] = enc.EncodingID()
	copy(result[1:], encoded)
	return result, nil
}

// DecodeWithHeader reads encoding ID and decodes payload.
// Wire format: [encoding_id][encoded_payload]
func DecodeWithHeader(reg *Registry, data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, ErrDecodeFailed
	}
	encodingID := data[0]
	enc, ok := reg.GetByID(encodingID)
	if !ok {
		return nil, fmt.Errorf("%w: unknown encoding ID 0x%02x", ErrUnknownEncoding, encodingID)
	}
	return enc.Decode(data[1:])
}
