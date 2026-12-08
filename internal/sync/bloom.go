package sync

import (
	"encoding/hex"
	"hash/fnv"
)

// BloomFilter is a simple bloom filter implementation for message ID set membership.
// Uses 2 hash functions (k=2) for a good balance of size vs false positive rate.
// With 1024 bytes (8192 bits) and 2 hashes, false positive rate ~0.4% at 1000 elements.
type BloomFilter struct {
	bits []byte
	k    int // number of hash functions
	m    int // size in bits
}

// NewBloomFilter creates a bloom filter with the given size in bytes.
// Default: 1024 bytes (8192 bits) with 2 hash functions.
func NewBloomFilter(sizeBytes int) *BloomFilter {
	if sizeBytes <= 0 {
		sizeBytes = 1024
	}
	return &BloomFilter{
		bits: make([]byte, sizeBytes),
		k:    2,
		m:    sizeBytes * 8,
	}
}

// Add adds an element to the bloom filter.
func (b *BloomFilter) Add(data []byte) {
	h1, h2 := b.hash(data)
	b.setBit(h1)
	b.setBit(h2)
}

// Test checks if an element might be in the set.
// Returns true if possibly present, false if definitely not present.
func (b *BloomFilter) Test(data []byte) bool {
	h1, h2 := b.hash(data)
	return b.getBit(h1) && b.getBit(h2)
}

// AddHex adds a hex-encoded element to the bloom filter.
func (b *BloomFilter) AddHex(hexStr string) {
	data, _ := hex.DecodeString(hexStr)
	b.Add(data)
}

// TestHex tests a hex-encoded element.
func (b *BloomFilter) TestHex(hexStr string) bool {
	data, _ := hex.DecodeString(hexStr)
	return b.Test(data)
}

// Merge merges another bloom filter into this one (bitwise OR).
func (b *BloomFilter) Merge(other *BloomFilter) {
	if len(other.bits) != len(b.bits) {
		return // Size mismatch, can't merge
	}
	for i := range b.bits {
		b.bits[i] |= other.bits[i]
	}
}

// ToBytes returns the raw bloom filter bytes.
func (b *BloomFilter) ToBytes() []byte {
	return b.bits
}

// FromBytes loads a bloom filter from raw bytes.
func (b *BloomFilter) FromBytes(data []byte) {
	if len(data) != len(b.bits) {
		// Resize if needed
		b.bits = make([]byte, len(data))
		b.m = len(data) * 8
	}
	copy(b.bits, data)
}

// hash computes two 32-bit hash values using FNV-1a.
func (b *BloomFilter) hash(data []byte) (uint32, uint32) {
	h1 := fnv.New32a()
	h1.Write(data)
	h1.Write([]byte{0x01}) // Different seed for second hash
	v1 := h1.Sum32()

	h2 := fnv.New32a()
	h2.Write(data)
	h2.Write([]byte{0x02})
	v2 := h2.Sum32()

	return v1 % uint32(b.m), v2 % uint32(b.m)
}

func (b *BloomFilter) setBit(pos uint32) {
	b.bits[pos/8] |= 1 << (pos % 8)
}

func (b *BloomFilter) getBit(pos uint32) bool {
	return (b.bits[pos/8] & (1 << (pos % 8))) != 0
}
