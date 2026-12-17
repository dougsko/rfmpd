# RF Microblog Protocol (RFMP) Specification

This document defines the RFMP wire format, encoding rules, and protocol behavior
independent of any particular implementation language.

---

## 1. Overview

RFMP is a decentralized, append-only microblogging protocol for packet radio networks.
Messages propagate via AX.25 UI (unconnected) frames over half-duplex radio links.

**Layer stack:**
```
RFMP payload (Protocol Buffers binary)
  inside
AX.25 UI frame (info field)
  inside
KISS framing (TCP or serial to TNC)
```

**Protocol evolution**: RFMP uses Protocol Buffers (proto3) for wire encoding.
Field numbers in the `Frame` oneof (1=MSG, 2=FRAG, 3=SVEC, 4=REQ) provide
forward/backward compatibility. New frame types are added as new field numbers;
unknown fields are ignored by older implementations. There is no version byte
on the wire — the daemon binary version (from `VERSION`) tracks implementation
releases.

---

## 2. RFMP Frame Wire Format

### 2.1 General Structure

Every RFMP frame is a Protocol Buffers v3 binary-encoded `Frame` message:

```protobuf
syntax = "proto3";
package rfmp;

message Frame {
  oneof payload {
    Msg msg = 1;
    Frag frag = 2;
    Svec svec = 3;
    Req req = 4;
  }
}
```

The `oneof` discriminator identifies the frame type without a magic byte prefix.
A single `proto.Marshal` / `proto.Unmarshal` handles encoding and dispatch.

### 2.2 Binary Encoding

All frames are binary (not text). The protobuf wire format provides:
- Variable-length integer encoding (varints) for small numbers
- Length-delimited fields for strings and bytes
- No explicit field ordering requirement

---

## 3. Frame Types

### 3.1 MSG (Message)

```protobuf
message Msg {
  bytes id = 1;           // 6 bytes — message identifier
  string from_node = 2;   // sender callsign (e.g. "N0CALL-1")
  uint64 timestamp = 3;   // Unix epoch milliseconds (UTC)
  string channel = 4;     // channel name (ASCII, no uppercase)
  bytes reply_to = 5;     // 6 bytes or empty (no reply)
  string body = 6;        // UTF-8 message text
  uint32 seq = 7;         // per-node sequence number; 0 = not set
  string author = 8;      // human-readable display name (optional)
}
```

| Field | Type | Constraints |
|-------|------|-------------|
| `id` | bytes | Exactly 6 bytes |
| `from_node` | string | Radio callsign |
| `timestamp` | uint64 | Unix epoch milliseconds (UTC) |
| `channel` | string | ASCII, no uppercase letters |
| `reply_to` | bytes | 6 bytes if replying, empty otherwise |
| `body` | string | UTF-8 |
| `seq` | uint32 | >= 1 if set; 0 means unset |
| `author` | string | Human-readable display name (optional) |

### 3.2 FRAG (Fragment)

```protobuf
message Frag {
  bytes msg_id = 1;       // 6 bytes — ID of the message being fragmented
  uint32 idx = 2;         // fragment index (0-based)
  uint32 total = 3;       // total number of fragments
  bytes data = 4;         // raw protobuf bytes of the fragmented frame
}
```

| Field | Type | Constraints |
|-------|------|-------------|
| `msg_id` | bytes | 6 bytes |
| `idx` | uint32 | 0 <= idx < total |
| `total` | uint32 | > 0, MUST NOT exceed 255 |
| `data` | bytes | Raw serialized frame chunk (NOT base64) |

**What `data` contains:** The complete frame (MSG, SVEC, REQ, or another non-FRAG frame) is serialized to protobuf bytes, optionally wrapped in a payload encoding, then split into chunks. Each chunk is placed directly in a FRAG's `data` field. No base64 encoding. A FRAG frame is never fragmented again.

### 3.3 SVEC (State Vector)

```protobuf
message Svec {
  string              from_node = 1;
  map<string, bytes>  bloom_filters = 2;     // node -> full bloom filter bytes
  map<string, bytes>  bloom_deltas = 3;      // node -> delta bloom filter bytes
  map<string, uint64> delta_seq = 4;         // node -> delta sequence number
}
```

| Field | Type | Constraints |
|-------|------|-------------|
| `from_node` | string | Non-empty |
| `bloom_filters` | map<string, bytes> | Full bloom filters per node |
| `bloom_deltas` | map<string, bytes> | Delta (incremental) bloom filters per node |
| `delta_seq` | map<string, uint64> | Delta sequence numbers per node |

Bloom filters are raw `bytes` on the protobuf wire. Base64 appears only in internal
dictionary/queue representations and must not be documented as the protobuf wire encoding.

### 3.4 REQ (Request)

```protobuf
message Req {
  string from_node = 1;
  string target_node = 2;
  repeated bytes message_ids = 3;        // Specific message IDs to request
  repeated DeltaGap missing_deltas = 4;  // Missing delta sequence ranges
}

message DeltaGap {
  string node = 1;
  uint64 start_seq = 2;
  uint64 end_seq = 3;
}
```

| Field | Type | Constraints |
|-------|------|-------------|
| `from_node` | string | Requesting node's callsign |
| `target_node` | string | Node being asked |
| `message_ids` | repeated bytes | 6-byte message IDs to fetch |
| `missing_deltas` | repeated DeltaGap | Inclusive delta sequence ranges to fetch |

---

## 4. Message ID Generation

```
input  = sender (UTF-8 bytes)
       + timestamp (8 bytes, big-endian uint64 epoch milliseconds)
       + body (UTF-8 bytes)
hash   = SHA-256(input)
id     = first 6 bytes of hash
```

- **Wire format:** 6 raw bytes
- **Display format:** 12 lowercase hex characters
- **Collision resistance:** 48 bits (sufficient for low-volume packet radio)

**Sender selection:** For locally authored messages with a nonempty `author` field,
the `author` value (rather than the `from_node` callsign) is used as the sender
input to the ID hash. This allows a human-readable display name to participate
in message identity.

The same body from the same sender at the same millisecond produces the same ID
(intentional deduplication for retransmissions).

---

## 5. Timestamp Format

**Wire format:** `uint64` Unix epoch milliseconds (UTC). Valid range covers
approximately year 292,000,000,000.

**API/Display format:** ISO 8601 `YYYYMMDDTHHMMSS.sssZ` (millisecond precision,
23 characters, UTC). Conversion between epoch and ISO happens at the protocol
boundary. The wire format is authoritative.

---

## 6. Synchronization (Bloom Filter SVEC Protocol)

Nodes periodically broadcast SVEC frames containing bloom filters representing
their message stores, enabling store-and-forward propagation without a central
server.

### 6.1 Bloom Filter Representation

Each node maintains a bloom filter per represented node (callsign). A bloom filter
is a compact probabilistic set membership structure: `bytes` on the wire, with
membership tests that may yield false positives but never false negatives.
Receivers also maintain a cumulative filter per sending peer and represented
node to track what that peer knows.

- **Full filter:** Complete representation of all message IDs known for a node.
- **Delta filter:** Only message IDs added since the previous delta, not all IDs
  added since the last full filter.
- **Delta sequence (`delta_seq`):** Monotonically increasing counter per node,
  incremented only when a nonempty delta filter is emitted. Full filters restart
  delta sequencing so the next expected delta is 1 for that node.

Up to 100 delta-history entries per node are retained for gap recovery.

### 6.2 Sync Algorithm

On receiving an SVEC frame from a remote node:

1. For each node represented in the received SVEC:
   a. Let `cumulative_filter` be the per-peer filter tracking what the sending
      peer knows about this represented node.
   b. If the SVEC contains a delta filter (`bloom_deltas`) and its `delta_seq`
      is the expected next sequence for that node:
      - Merge the delta into `cumulative_filter`.
      - Push locally held message IDs that the updated `cumulative_filter` does
        not contain.
      - Advance the expected delta sequence.
   c. If the delta sequence is greater than the expected next sequence (a gap):
      - Emit a REQ for the missing inclusive range (`missing_deltas`).
      - Do not merge the out-of-order delta immediately; wait for the gap to be
        filled. Stale deltas are ignored, while a delta with no baseline can
        establish the baseline.
   d. When a full filter (`bloom_filters`) is processed:
      - Use the received full filter to identify and push locally held message
        IDs that the remote peer does not contain.
      - Merge the received full filter into `cumulative_filter`; do not replace
        the existing cumulative filter. Create a compatible filter first if one
        does not exist or the filter size changed.
      - Reset the expected delta sequence for that node to 1.
   e. If the remote full filter is empty or all zero:
      - Treat it as an empty remote set. Identify and push locally held IDs for
        the represented node rather than suppressing synchronization.
2. For nodes known locally but absent from the remote SVEC:
   - If the local filter for that node is stale (not updated within the stale
     window, default 6 hours), omit it from future SVECs.
3. Skip pushing messages whose `from_node` equals the SVEC sender (echo prevention).

### 6.3 Full vs. Delta Sync

- A **full filter** is sent on first contact/startup for a node and periodically
  under `full_sync_interval` (default: every 60 SVECs).
- **Delta filters** contain only new message IDs since the previous delta.
- The sequence advances only when a nonempty delta is emitted; full filters reset
  delta sequencing.
- Receivers merge full and delta filters into cumulative filters per peer/node
  and push locally held IDs that the remote filter does not contain.
- A sender with a known node but no stored IDs can advertise an empty filter
  once. A receiver uses that empty advertisement to discover IDs the peer lacks.

### 6.4 Backoff and Activity

SVEC broadcast interval uses **linear backoff**:
- Base interval (default 60s), then base+base, base+2×base, … up to max interval
  (default 120s).
- Any receive activity (MSG, FRAG, SVEC, or REQ frame) since the previous
  heartbeat restores the base interval for the next tick.
- A callsign-derived channel phase plus randomized send delays distribute
  transmissions across the shared medium.

### 6.5 REQ Handling

- **Message-ID REQs** (specific IDs): answered by the push manager from local storage.
- **Delta-gap REQs** (missing delta sequences): answered from retained delta history
  with delta SVECs.
- Invalid or out-of-range requests are silently ignored.

---

## 7. Fragmentation and Reassembly

RFMP has two fragmentation entry points, but both use the **same reassembled
wire representation**: a complete protobuf `Frame`, optionally surrounded by the
existing payload-encoding wrapper. A raw, unwrapped `Msg` is not a valid FRAG
payload representation.

### 7.1 Message Fragmentation (`FragmentMessage`)

Applies to locally originated MSG frames before they enter the transmission pipeline:

1. Serialize the MSG as a complete `Frame{msg: ...}` protobuf message.
2. If the encoded length is at most `fragment_threshold`, no early fragmentation
   is needed; the MSG follows the normal transmission-queue path.
3. Otherwise, pass the complete encoded `Frame` to `FragmentFrame` and split it
   into chunks of `fragment_size = threshold - 15`.
4. Each chunk becomes a `Frag` with sequential `idx` and shared `msg_id` (the MSG ID).
5. Wrap each `Frag` in `Frame{frag: ...}` and transmit.

### 7.2 Generic Frame Fragmentation (`FragmentFrame`)

Applies to **any non-FRAG frame** (MSG, SVEC, REQ) entering the transmission queue:

1. Protobuf-encode the complete `Frame`.
2. Apply optional payload encoding, which adds a single-byte wire ID prefix.
3. Split the resulting bytes into chunks of `fragment_size = threshold - 15`.
4. Each chunk becomes a `Frag`:
   - For MSG: `msg_id` is the MSG ID.
   - For non-MSG: `msg_id` is derived from the encoded frame hash with the high
     bit set (to avoid collision with MSG IDs).
5. Wrap each `Frag` in `Frame{frag: ...}` and transmit sequentially.
6. Already-FRAG frames are **never** fragmented again.

Thus early MSG fragmentation carries an unwrapped complete `Frame`, while the
generic queue path can carry a payload-encoded complete `Frame`. The receiver
handles both through the same unwrap-and-`Frame`-decode algorithm; no additional
FRAG payload-format discriminator is required.

### 7.3 Common Parameters

| Parameter | Value |
|-----------|-------|
| Fragment index | Zero-based |
| Fragment size | `threshold - 15` (minimum 1 byte payload) |
| Max fragments | 255 (receivers reject `total > 255`) |
| Collector timeout | 5 minutes from first fragment (cleanup runs periodically) |

### 7.4 Reassembly (Receiver Side)

1. On receiving a FRAG, look up or create a collector keyed by `msg_id`.
2. Validate that `frag.total` matches the collector's expected total.
3. Validate that `frag.idx` has not already been received.
4. Store fragment data indexed by `idx`.
5. When all fragments have been received:
   - Concatenate in index order.
   - Unwrap the optional payload encoding, if present.
   - Unmarshal the result as a complete `Frame` protobuf message.
   - If unwrapping or unmarshaling fails, discard it.
   - Process the reassembled frame as if received whole.
6. Collectors expire 5 minutes after first sight; cleanup is periodic.

---

## 8. AX.25 Framing

### 8.1 Address Format (7 bytes)

```
Bytes 0-5: callsign characters, each left-shifted 1 bit, space-padded to 6
Byte 6:    SSID byte
```

**Callsign encoding:**
- Uppercase only (6 chars max, right-padded with spaces)
- Each byte: `encoded = ord(character) << 1`

**SSID byte:**
```
Bit 7:   0 (reserved)
Bit 6:   1 (reserved, always set)
Bit 5:   1 (reserved, always set)
Bits 4-1: SSID value (0-15), shifted left 1
Bit 0:   Address extension bit (1 = last address, 0 = more follow)
```

Formula: `ssid_byte = 0x60 | (ssid << 1) | (1 if last else 0)`

### 8.2 UI Frame Structure

```
[Destination: 7 bytes][Source: 7 bytes][Digipeaters: 7 bytes each, 0+][Control: 0x03][PID: 0xF0][Info: N bytes]
```

- Control `0x03` = UI (Unnumbered Information) frame
- PID `0xF0` = No Layer 3 protocol
- Default destination for RFMP: `RFMP` (callsign)
- The last address in the address field has bit 0 of its SSID byte set to 1

### 8.3 String Representation

- SSID 0: just the callsign (e.g., `N0CALL`)
- SSID 1-15: callsign-SSID (e.g., `N0CALL-1`)

---

## 9. KISS Framing

### 9.1 Special Bytes

| Name | Value | Purpose |
|------|-------|---------|
| FEND | 0xC0 | Frame delimiter |
| FESC | 0xDB | Escape prefix |
| TFEND | 0xDC | Escaped FEND |
| TFESC | 0xDD | Escaped FESC |

### 9.2 Frame Structure

```
FEND [command_byte] [escaped payload] FEND
```

**Command byte:** `(port << 4) | command_code`

| Command | Code |
|---------|------|
| DATA_FRAME | 0x00 |
| TX_DELAY | 0x01 |
| PERSISTENCE | 0x02 |
| SLOT_TIME | 0x03 |
| TX_TAIL | 0x04 |
| FULL_DUPLEX | 0x05 |
| SET_HARDWARE | 0x06 |
| RETURN | 0x0F |

### 9.3 Byte Stuffing

On encode (applied to command byte + payload):

| Byte | Replaced with |
|------|--------------|
| 0xC0 | 0xDB 0xDC |
| 0xDB | 0xDB 0xDD |

On decode:

| Sequence | Decoded as |
|----------|-----------|
| 0xDB 0xDC | 0xC0 |
| 0xDB 0xDD | 0xDB |
| 0xDB + other | Invalid frame |
| 0xDB at end | Invalid frame |

### 9.4 Protocol Behavior

- Only DATA_FRAME (0x00) frames carry AX.25 data; all others are TNC control commands.
- Partial frames are buffered until a complete FEND-to-FEND sequence arrives.

---

## 10. Deduplication

Messages are deduplicated by their `id` field (6 bytes, primary key in storage).
Fragments are deduplicated by `(msg_id, idx)` pair.

A time-limited "seen cache" provides fast dedup without querying the message store.
The cache has a configurable TTL (default: 1 hour). The persistent message store
provides ultimate dedup regardless of cache expiry.

---

## 11. Wire Size Budget

At 1200 baud VHF, each byte costs 8ms of airtime. At 300 baud HF, 26ms/byte.
Typical frame sizes with protobuf encoding:

| Frame | Typical Size |
|-------|-------------|
| MSG (short body) | 40-50 bytes |
| MSG (140 chars) | ~180 bytes |
| FRAG (per fragment) | ~200 bytes (threshold) |
| SVEC (5 nodes) | ~70 bytes |

These represent 30-50% savings over the previous text-based wire format (v0.3).

---

## 12. Conformance Testing

The file `test_vectors.json` in this repository contains **legacy** test vectors
covering an earlier protocol version (RFMP v0.4, vector-clock SVEC). It does NOT
cover current fields: bloom filters (`bloom_filters`, `bloom_deltas`, `delta_seq`),
REQ/DeltaGap, MSG `author` (field 8), uint64 timestamps, or generic frame
fragmentation. Unit tests separately exercise some current bloom/REQ behavior,
but that is not the same as cross-language test-vector conformance.

Until current test vectors are regenerated and automated, the protocol docs and
README must not present `test_vectors.json` as comprehensive current conformance
coverage.
