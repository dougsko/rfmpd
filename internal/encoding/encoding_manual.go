package encoding

import (
	"fmt"
	"encoding/hex"
	"github.com/dougsko/rfmpd/internal/protocol"
	"time"
)

func main() {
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
		panic(err)
	}
	fmt.Printf("Raw protobuf (%d bytes): %s\n", len(encoded), hex.EncodeToString(encoded))

	enc, _ := DefaultRegistry.GetByName("gzip")
	gzipped, err := enc.Encode(encoded)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Gzipped (%d bytes): %s\n", len(gzipped), hex.EncodeToString(gzipped))

	wrapped, _ := EncodeWithHeader(DefaultRegistry, "gzip", encoded)
	fmt.Printf("With header (%d bytes): %s\n", len(wrapped), hex.EncodeToString(wrapped))

	xorEnc, _ := DefaultRegistry.GetByName("randomxor")
	xored, _ := xorEnc.Encode(encoded)
	fmt.Printf("RandomXOR (%d bytes): %s\n", len(xored), hex.EncodeToString(xored))

	wrapped2, _ := EncodeWithHeader(DefaultRegistry, "randomxor", encoded)
	fmt.Printf("RandomXOR with header (%d bytes): %s\n", len(wrapped2), hex.EncodeToString(wrapped2))
}
