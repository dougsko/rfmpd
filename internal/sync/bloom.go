package sync

import (
	"encoding/hex"
	"hash/fnv"
	"math"
)

// BloomFilter is a simple bloom filter implementation for message ID set membership.
// Uses 2 hash functions (k=2) for a good balance of size vs false positive rate.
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
// Resizes the filter if the input size differs.
func (b *BloomFilter) FromBytes(data []byte) {
	if len(data) != len(b.bits) {
		b.bits = make([]byte, len(data))
		b.m = len(data) * 8
	}
	copy(b.bits, data)
}

// SizeBytes returns the filter size in bytes.
func (b *BloomFilter) SizeBytes() int {
	return len(b.bits)
}

// EstimatedFalsePositiveRate returns the approximate false positive rate
// for the current filter with n elements.
func (b *BloomFilter) EstimatedFalsePositiveRate(n int) float64 {
	if n == 0 {
		return 0
	}
	k := float64(b.k)
	m := float64(b.m)
	// p ≈ (1 - e^(-k*n/m))^k
	return math.Pow(1-math.Exp(-k*float64(n)/m), k)
}

// hash computes two 32-bit hash values using FNV-1a.
func (b *BloomFilter) hash(data []byte) (uint32, uint32) {
	h1 := fnv.New32a()
	h1.Write(data)
	h1.Write([]byte{0x01})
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

// ComputeOptimalSize calculates the optimal bloom filter size in bytes
// for a given number of elements to maintain target FPR.
// Uses k=2, target FPR=1% (0.01).
// Formula: m = -n * ln(p) / (ln(2)^2) ≈ 9.6 * n bits
func ComputeOptimalSize(messageCount int) int {
	if messageCount <= 0 {
		return 512 // 512 byte minimum
	}
	bits := int(math.Ceil(9.6 * float64(messageCount)))
	bytes := (bits + 7) / 8
	// Round up to power of 2
	bytes = nextPowerOfTwo(bytes)
	// Clamp between 512 bytes and 64KB.
	//
	// The minimum is 512 bytes on purpose: a sync frame carrying one bloom
	// filter of that size still fits in a single radio frame (modem73 long
	// frames carry 852 bytes). A sync frame that has to be split over
	// several radio frames is lost as soon as one of them is missed.
	if bytes < 512 {
		bytes = 512
	}
	if bytes > 65536 {
		bytes = 65536
	}
	return bytes
}

// nextPowerOfTwo returns the next power of 2 >= n
func nextPowerOfTwo(n int) int {
	if n <= 1 {
		return 1
	}
	n--
	n |= n >> 1
	n |= n >> 2
	n |= n >> 4
	n |= n >> 8
	n |= n >> 16
	return n + 1
}

// FilterCapacity returns the approximate number of elements
// this filter can hold while maintaining ~1% FPR.
func (b *BloomFilter) FilterCapacity() int {
	// For k=2, p=0.01: n ≈ m / 9.6
	return b.m / 10
}

// ShouldResize returns true if the filter should be resized
// based on current element count (at 70% capacity).
func (b *BloomFilter) ShouldResize(elementCount int) bool {
	return elementCount > b.FilterCapacity()*7/10
}
