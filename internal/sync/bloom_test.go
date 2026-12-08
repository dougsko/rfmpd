package sync

import (
	"testing"
)

func TestBloomFilterBasic(t *testing.T) {
	b := NewBloomFilter(1024)

	// Add some test data
	testData := [][]byte{
		[]byte("message1"),
		[]byte("message2"),
		[]byte("message3"),
	}

	for _, data := range testData {
		b.Add(data)
	}

	// Test that added items are present
	for _, data := range testData {
		if !b.Test(data) {
			t.Errorf("Expected %s to be in bloom filter", string(data))
		}
	}

	// Test that non-added items are likely not present (allowing false positives)
	falsePositives := 0
	for i := 0; i < 100; i++ {
		data := []byte("notadded" + string(rune(i)))
		if b.Test(data) {
			falsePositives++
		}
	}
	// With 1024 bytes and 3 elements, false positive rate should be very low
	if falsePositives > 5 {
		t.Errorf("Too many false positives: %d", falsePositives)
	}
}

func TestBloomFilterMerge(t *testing.T) {
	b1 := NewBloomFilter(1024)
	b2 := NewBloomFilter(1024)

	b1.Add([]byte("a"))
	b1.Add([]byte("b"))
	b2.Add([]byte("c"))
	b2.Add([]byte("d"))

	b1.Merge(b2)

	// All elements should be present
	for _, data := range [][]byte{[]byte("a"), []byte("b"), []byte("c"), []byte("d")} {
		if !b1.Test(data) {
			t.Errorf("Expected %s to be in merged bloom filter", string(data))
		}
	}
}

func TestBloomFilterSerialization(t *testing.T) {
	b := NewBloomFilter(1024)
	b.Add([]byte("test1"))
	b.Add([]byte("test2"))

	// Serialize and deserialize
	bytes := b.ToBytes()
	b2 := NewBloomFilter(1024)
	b2.FromBytes(bytes)

	if !b2.Test([]byte("test1")) || !b2.Test([]byte("test2")) {
		t.Error("Deserialized bloom filter doesn't match")
	}
}

func TestBloomFilterHex(t *testing.T) {
	b := NewBloomFilter(1024)
	b.AddHex("deadbeef")
	b.AddHex("cafebabe")

	if !b.TestHex("deadbeef") || !b.TestHex("cafebabe") {
		t.Error("Hex test failed")
	}
}
