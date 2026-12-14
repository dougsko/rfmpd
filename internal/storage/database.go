package storage

import (
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dougsko/rfmpd/internal/protocol"
	_ "modernc.org/sqlite"
)

var _ Store = (*Database)(nil)

type Database struct {
	db       *sql.DB
	mu       sync.Mutex
	txNotify chan struct{}
}

func Open(path string) (*Database, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(1)

	// SQLite settings
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA synchronous=NORMAL")
	db.Exec("PRAGMA foreign_keys=ON")
	db.Exec("PRAGMA busy_timeout=5000")

	d := &Database{db: db, txNotify: make(chan struct{}, 1)}
	if err := d.createTables(); err != nil {
		db.Close()
		return nil, err
	}
	return d, nil
}

func (d *Database) Close() error {
	return d.db.Close()
}

func (d *Database) createTables() error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS messages (
			id TEXT PRIMARY KEY,
			from_node TEXT NOT NULL,
			author TEXT,
			timestamp TEXT NOT NULL,
			channel TEXT NOT NULL,
			reply_to TEXT,
			body TEXT NOT NULL,
			received_at INTEGER NOT NULL,
			transmitted_at INTEGER,
			rebroadcast_count INTEGER DEFAULT 0,
			seq INTEGER,
			delta_seq INTEGER DEFAULT 0,
			raw_frame TEXT DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_channel ON messages(channel)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_from_node ON messages(from_node)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_received_at ON messages(received_at)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_timestamp ON messages(timestamp DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_from_node_seq ON messages(from_node, seq)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_from_node_seq_unique ON messages(from_node, seq) WHERE seq IS NOT NULL`,
		`CREATE TABLE IF NOT EXISTS fragments (
			message_id TEXT NOT NULL,
			idx INTEGER NOT NULL,
			total INTEGER NOT NULL,
			data BLOB NOT NULL,
			received_at INTEGER NOT NULL,
			PRIMARY KEY (message_id, idx)
		)`,
		`CREATE TABLE IF NOT EXISTS seen_cache (
			message_id TEXT NOT NULL,
			fragment_idx INTEGER NOT NULL DEFAULT -1,
			seen_at INTEGER NOT NULL,
			rebroadcast INTEGER DEFAULT 0,
			PRIMARY KEY (message_id, fragment_idx)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_seen_cache_cleanup ON seen_cache(seen_at)`,
		`CREATE TABLE IF NOT EXISTS transmission_queue (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			frame_type TEXT NOT NULL,
			frame_data TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			attempts INTEGER DEFAULT 0,
			created_at INTEGER NOT NULL,
			scheduled_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tx_queue_status ON transmission_queue(status, scheduled_at)`,
		`CREATE TABLE IF NOT EXISTS nodes (
			callsign TEXT PRIMARY KEY,
			first_seen INTEGER NOT NULL,
			last_seen INTEGER NOT NULL,
			last_sync INTEGER,
			message_count INTEGER DEFAULT 0,
			sync_count INTEGER DEFAULT 0,
			req_count INTEGER DEFAULT 0,
			filter_size INTEGER DEFAULT 1024,
			last_delta_seq INTEGER DEFAULT 0,
			metadata TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS channels (
			name TEXT PRIMARY KEY,
			first_message INTEGER NOT NULL,
			last_message INTEGER NOT NULL,
			message_count INTEGER DEFAULT 0,
			unique_nodes INTEGER DEFAULT 0,
			metadata TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS users (
			username TEXT PRIMARY KEY,
			first_seen INTEGER NOT NULL,
			last_seen INTEGER NOT NULL,
			message_count INTEGER DEFAULT 0,
			last_activity TEXT,
			metadata TEXT
		)`,
	}

	for _, stmt := range statements {
		if _, err := d.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to execute %q: %w", stmt[:50], err)
		}
	}

	d.migrate()
	return nil
}

// safeAlter adds a column if it doesn't already exist (SQLite compatible).
// Ignores "duplicate column" errors; logs other errors.
func safeAlter(db *sql.DB, table, column, colType string) {
	_, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colType))
	if err != nil {
		// Only ignore "duplicate column name" errors; log others
		if !strings.Contains(err.Error(), "duplicate column") {
			slog.Warn("safeAlter failed", "table", table, "column", column, "err", err)
		}
	}
}

func (d *Database) migrate() {
	// Add columns that may be missing from older databases (safe: check existence first)
	safeAlter(d.db, "messages", "transmitted_at", "INTEGER")
	safeAlter(d.db, "messages", "rebroadcast_count", "INTEGER DEFAULT 0")
	safeAlter(d.db, "messages", "delta_seq", "INTEGER DEFAULT 0")
	safeAlter(d.db, "nodes", "metadata", "TEXT")
	safeAlter(d.db, "nodes", "filter_size", "INTEGER DEFAULT 1024")
	safeAlter(d.db, "nodes", "last_delta_seq", "INTEGER DEFAULT 0")
	safeAlter(d.db, "channels", "metadata", "TEXT")

	// Recreate seen_cache on startup to ensure clean state
	d.db.Exec("DROP TABLE IF EXISTS seen_cache")
	d.db.Exec(`CREATE TABLE IF NOT EXISTS seen_cache (
		message_id TEXT NOT NULL,
		fragment_idx INTEGER NOT NULL DEFAULT -1,
		seen_at INTEGER NOT NULL,
		rebroadcast INTEGER DEFAULT 0,
		PRIMARY KEY (message_id, fragment_idx)
	)`)
	d.db.Exec("CREATE INDEX IF NOT EXISTS idx_seen_cache_cleanup ON seen_cache(seen_at)")

	// Drop legacy tables from earlier protocol versions
	d.db.Exec("DROP TABLE IF EXISTS bloom_windows")
	d.db.Exec("DROP TABLE IF EXISTS request_tracking")
}

type MessageRow struct {
	ID            string
	FromNode      string
	Author        *string
	Timestamp     string
	Channel       string
	ReplyTo       *string
	Body          string
	ReceivedAt    int64
	TransmittedAt *int64
	Seq           *int
}

func (d *Database) SaveMessage(msg map[string]interface{}) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	result, err := d.db.Exec(`INSERT OR IGNORE INTO messages (id, from_node, author, timestamp, channel, reply_to, body, received_at, seq, raw_frame) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg["id"], msg["from_node"], msg["author"], msg["timestamp"], msg["channel"],
		msg["reply_to"], msg["body"],
		time.Now().Unix(), msg["seq"], msg["raw_frame"],
	)
	if err != nil {
		return false, err
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return false, nil
	}

	d.updateChannelStats(msg["channel"].(string), msg["from_node"].(string))
	d.UpdateNodeStats(msg["from_node"].(string), "message")
	return true, nil
}

func (d *Database) SaveMessageWithSeq(msg map[string]interface{}, fromNode string) (bool, int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var nextSeq int
	err := d.db.QueryRow("SELECT COALESCE(MAX(seq), 0) + 1 FROM messages WHERE from_node = ?", fromNode).Scan(&nextSeq)
	if err != nil {
		return false, 0, err
	}

	msg["seq"] = nextSeq
	now := time.Now().Unix()

	_, err = d.db.Exec(`INSERT INTO messages (id, from_node, author, timestamp, channel, reply_to, body, received_at, seq, raw_frame) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg["id"], msg["from_node"], msg["author"], msg["timestamp"], msg["channel"],
		msg["reply_to"], msg["body"], now, nextSeq, msg["raw_frame"],
	)
	if err != nil {
		return false, 0, err
	}

	d.updateChannelStats(msg["channel"].(string), fromNode)
	d.UpdateNodeStats(fromNode, "message")
	return true, nextSeq, nil
}

func (d *Database) GetMessage(id string) (*MessageRow, error) {
	row := d.db.QueryRow("SELECT id, from_node, author, timestamp, channel, reply_to, body, received_at, transmitted_at, seq FROM messages WHERE id = ?", id)
	msg := &MessageRow{}
	err := row.Scan(&msg.ID, &msg.FromNode, &msg.Author, &msg.Timestamp, &msg.Channel, &msg.ReplyTo, &msg.Body, &msg.ReceivedAt, &msg.TransmittedAt, &msg.Seq)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return msg, nil
}

func (d *Database) GetRecentMessages(limit int, channel, fromNode *string, before string) ([]*MessageRow, error) {
	query := "SELECT id, from_node, author, timestamp, channel, reply_to, body, received_at, transmitted_at, seq FROM messages"
	var args []interface{}
	var conditions []string

	if channel != nil {
		conditions = append(conditions, "channel = ?")
		args = append(args, *channel)
	}
	if fromNode != nil {
		conditions = append(conditions, "from_node = ?")
		args = append(args, *fromNode)
	}

	if before != "" {
		lastColon := strings.LastIndex(before, ":")
		if lastColon >= 0 {
			cursorTs := before[:lastColon]
			cursorId := before[lastColon+1:]
			conditions = append(conditions, "(timestamp < ? OR (timestamp = ? AND id < ?))")
			args = append(args, cursorTs)
			args = append(args, cursorTs)
			args = append(args, cursorId)
		}
	}

	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY timestamp DESC, id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*MessageRow
	for rows.Next() {
		msg := &MessageRow{}
		if err := rows.Scan(&msg.ID, &msg.FromNode, &msg.Author, &msg.Timestamp, &msg.Channel, &msg.ReplyTo, &msg.Body, &msg.ReceivedAt, &msg.TransmittedAt, &msg.Seq); err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

func (d *Database) GetMessageCount() (int, error) {
	var count int
	err := d.db.QueryRow("SELECT COUNT(*) FROM messages").Scan(&count)
	return count, err
}

func (d *Database) MarkSeen(messageID string, fragmentIdx *int, rebroadcast bool) error {
	actualIdx := -1
	if fragmentIdx != nil {
		actualIdx = *fragmentIdx
	}
	rebroadcastInt := 0
	if rebroadcast {
		rebroadcastInt = 1
	}
	_, err := d.db.Exec(`INSERT OR REPLACE INTO seen_cache (message_id, fragment_idx, seen_at, rebroadcast) VALUES (?, ?, ?, ?)`,
		messageID, actualIdx, time.Now().Unix(), rebroadcastInt)
	return err
}

func (d *Database) MarkSeenIfNew(messageID string, fragmentIdx *int) (bool, error) {
	actualIdx := -1
	if fragmentIdx != nil {
		actualIdx = *fragmentIdx
	}
	now := time.Now().Unix()
	result, err := d.db.Exec(`INSERT OR IGNORE INTO seen_cache (message_id, fragment_idx, seen_at, rebroadcast) VALUES (?, ?, ?, 0)`,
		messageID, actualIdx, now)
	if err != nil {
		return false, err
	}
	rows, _ := result.RowsAffected()
	return rows > 0, nil
}

func (d *Database) GetVectorClock() (map[string]int, error) {
	rows, err := d.db.Query("SELECT from_node, MAX(seq) as max_seq FROM messages WHERE seq IS NOT NULL GROUP BY from_node")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	clock := make(map[string]int)
	for rows.Next() {
		var node string
		var maxSeq int
		if err := rows.Scan(&node, &maxSeq); err != nil {
			return nil, err
		}
		if maxSeq > 0 {
			clock[node] = maxSeq
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return clock, nil
}

// GetAllSequences returns all sequence numbers for a given node, sorted.
func (d *Database) GetAllSequences(fromNode string) ([]int, error) {
	rows, err := d.db.Query("SELECT seq FROM messages WHERE from_node = ? AND seq IS NOT NULL ORDER BY seq", fromNode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var seqs []int
	for rows.Next() {
		var seq int
		if err := rows.Scan(&seq); err != nil {
			return nil, err
		}
		seqs = append(seqs, seq)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return seqs, nil
}

// GetAllMessageIDs returns all message IDs for a given node.
func (d *Database) GetAllMessageIDs(fromNode string) ([][6]byte, error) {
	rows, err := d.db.Query("SELECT id FROM messages WHERE from_node = ?", fromNode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids [][6]byte
	for rows.Next() {
		var idStr string
		if err := rows.Scan(&idStr); err != nil {
			return nil, err
		}
		id, err := protocol.IDFromHex(idStr)
		if err != nil {
			continue // Skip invalid IDs
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// GetMessageIDsNewestFirst returns the message IDs for a node, newest
// first. Used when pushing messages to a peer: the most recent messages
// are the interesting ones and a large backlog must not starve them.
func (d *Database) GetMessageIDsNewestFirst(fromNode string) ([][6]byte, error) {
	rows, err := d.db.Query("SELECT id FROM messages WHERE from_node = ? ORDER BY COALESCE(seq, 0) DESC, received_at DESC", fromNode)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids [][6]byte
	for rows.Next() {
		var idStr string
		if err := rows.Scan(&idStr); err != nil {
			return nil, err
		}
		id, err := protocol.IDFromHex(idStr)
		if err != nil {
			continue // Skip invalid IDs
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// GetMessagesByIDs returns messages matching the given message IDs.
func (d *Database) GetMessagesByIDs(ids [][6]byte) ([]*MessageRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	// Build placeholders for IN clause
	placeholders := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = protocol.IDToHex(id)
	}

	query := fmt.Sprintf("SELECT id, from_node, author, timestamp, channel, reply_to, body, received_at, transmitted_at, seq FROM messages WHERE id IN (%s)", joinPlaceholders(placeholders))

	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*MessageRow
	for rows.Next() {
		msg := &MessageRow{}
		if err := rows.Scan(&msg.ID, &msg.FromNode, &msg.Author, &msg.Timestamp, &msg.Channel, &msg.ReplyTo, &msg.Body, &msg.ReceivedAt, &msg.TransmittedAt, &msg.Seq); err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

// joinPlaceholders joins placeholder strings with commas
func joinPlaceholders(placeholders []string) string {
	return strings.Join(placeholders, ",")
}

// GetMessageIDsSince returns message IDs for a node with delta_seq > sinceDeltaSeq.
func (d *Database) GetMessageIDsSince(fromNode string, sinceDeltaSeq uint64) ([][6]byte, error) {
	rows, err := d.db.Query("SELECT id FROM messages WHERE from_node = ? AND delta_seq > ?", fromNode, sinceDeltaSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids [][6]byte
	for rows.Next() {
		var idStr string
		if err := rows.Scan(&idStr); err != nil {
			return nil, err
		}
		id, err := protocol.IDFromHex(idStr)
		if err != nil {
			continue // Skip invalid IDs
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// GetMessageIDsBetween returns message IDs for a node with delta_seq in [startDeltaSeq, endDeltaSeq].
func (d *Database) GetMessageIDsBetween(fromNode string, startDeltaSeq, endDeltaSeq uint64) ([][6]byte, error) {
	rows, err := d.db.Query("SELECT id FROM messages WHERE from_node = ? AND delta_seq BETWEEN ? AND ?", fromNode, startDeltaSeq, endDeltaSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids [][6]byte
	for rows.Next() {
		var idStr string
		if err := rows.Scan(&idStr); err != nil {
			return nil, err
		}
		id, err := protocol.IDFromHex(idStr)
		if err != nil {
			continue // Skip invalid IDs
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// SetMessageDeltaSeq updates the delta_seq for a batch of message IDs.
func (d *Database) SetMessageDeltaSeq(ids [][6]byte, deltaSeq uint64) error {
	if len(ids) == 0 {
		return nil
	}

	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE messages SET delta_seq = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range ids {
		_, err := stmt.Exec(deltaSeq, protocol.IDToHex(id))
		if err != nil {
			return err
		}
	}

	return tx.Commit()
}

// GetFilterSize returns the bloom filter size for a node.
func (d *Database) GetFilterSize(node string) (int, error) {
	var size int
	err := d.db.QueryRow("SELECT filter_size FROM nodes WHERE callsign = ?", node).Scan(&size)
	if err == sql.ErrNoRows {
		return 512, nil // default
	}
	if err != nil {
		return 512, err
	}
	if size <= 0 {
		return 512, nil
	}
	return size, nil
}

// SetFilterSize updates the bloom filter size for a node.
func (d *Database) SetFilterSize(node string, size int) error {
	_, err := d.db.Exec("UPDATE nodes SET filter_size = ? WHERE callsign = ?", size, node)
	return err
}

// GetLastDeltaSeq returns the last delta sequence number for a node.
func (d *Database) GetLastDeltaSeq(node string) (uint64, error) {
	var seq uint64
	err := d.db.QueryRow("SELECT last_delta_seq FROM nodes WHERE callsign = ?", node).Scan(&seq)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// SetLastDeltaSeq updates the last delta sequence number for a node.
func (d *Database) SetLastDeltaSeq(node string, seq uint64) error {
	_, err := d.db.Exec("UPDATE nodes SET last_delta_seq = ? WHERE callsign = ?", seq, node)
	return err
}

func (d *Database) GetMessagesAfterSeq(fromNode string, afterSeq int) ([]*MessageRow, error) {
	rows, err := d.db.Query("SELECT id, from_node, author, timestamp, channel, reply_to, body, received_at, transmitted_at, seq FROM messages WHERE from_node = ? AND seq > ? ORDER BY seq", fromNode, afterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []*MessageRow
	for rows.Next() {
		msg := &MessageRow{}
		if err := rows.Scan(&msg.ID, &msg.FromNode, &msg.Author, &msg.Timestamp, &msg.Channel, &msg.ReplyTo, &msg.Body, &msg.ReceivedAt, &msg.TransmittedAt, &msg.Seq); err != nil {
			return nil, err
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

func (d *Database) QueueTransmission(frameType, frameData string, delaySeconds float64) error {
	now := time.Now().Unix()
	scheduled := now + int64(round64(delaySeconds))
	if scheduled < now {
		scheduled = now
	}
	_, err := d.db.Exec(`INSERT INTO transmission_queue (frame_type, frame_data, status, created_at, scheduled_at) VALUES (?, ?, 'pending', ?, ?)`,
		frameType, frameData, now, scheduled)
	if err == nil {
		select {
		case d.txNotify <- struct{}{}:
		default:
		}
	}
	return err
}

func (d *Database) TxNotify() <-chan struct{} {
	return d.txNotify
}
func (d *Database) GetNextTransmission() (map[string]interface{}, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	now := time.Now().Unix()
	row := d.db.QueryRow(`SELECT id, frame_type, frame_data, created_at FROM transmission_queue WHERE status = 'pending' AND scheduled_at <= ? ORDER BY scheduled_at ASC LIMIT 1`, now)

	var id int64
	var frameType, frameData string
	var createdAt int64
	err := row.Scan(&id, &frameType, &frameData, &createdAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	d.db.Exec("UPDATE transmission_queue SET status = 'transmitting' WHERE id = ?", id)

	return map[string]interface{}{
		"id":         id,
		"frame_type": frameType,
		"frame_data": frameData,
		"created_at": createdAt,
	}, nil
}

func (d *Database) MarkTransmitted(id int64) error {
	_, err := d.db.Exec("UPDATE transmission_queue SET status = 'sent' WHERE id = ?", id)
	return err
}

func (d *Database) MarkTransmissionFailed(id int64, maxRetries int) error {
	var attempts int
	d.db.QueryRow("SELECT attempts FROM transmission_queue WHERE id = ?", id).Scan(&attempts)

	if attempts >= maxRetries-1 {
		_, err := d.db.Exec("UPDATE transmission_queue SET status = 'failed', attempts = attempts + 1 WHERE id = ?", id)
		return err
	}
	now := time.Now().Unix()
	_, err := d.db.Exec("UPDATE transmission_queue SET status = 'pending', attempts = attempts + 1, scheduled_at = ? WHERE id = ?", now+60, id)
	return err
}

func (d *Database) CleanupTransmissionQueue() error {
	now := time.Now().Unix()
	if _, err := d.db.Exec("DELETE FROM transmission_queue WHERE status = 'sent' AND created_at < ?", now-3600); err != nil {
		slog.Error("cleanup: failed to delete sent items", "err", err)
	}
	if _, err := d.db.Exec("UPDATE transmission_queue SET status = 'pending' WHERE status = 'transmitting' AND scheduled_at < ?", now-60); err != nil {
		slog.Error("cleanup: failed to reset stale transmitting items", "err", err)
	}
	if _, err := d.db.Exec("DELETE FROM transmission_queue WHERE status = 'failed' AND created_at < ?", now-86400); err != nil {
		slog.Error("cleanup: failed to delete failed items", "err", err)
	}
	return nil
}

// GetNodeLastSeen returns the last time we heard from each known node.
func (d *Database) GetNodeLastSeen() (map[string]int64, error) {
	rows, err := d.db.Query("SELECT callsign, last_seen FROM nodes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]int64)
	for rows.Next() {
		var callsign string
		var lastSeen int64
		if err := rows.Scan(&callsign, &lastSeen); err != nil {
			return nil, err
		}
		seen[callsign] = lastSeen
	}
	return seen, rows.Err()
}

// RescheduleTransmission pushes a queued transmission further into the
// future. Used when the channel is busy and a frame has to wait.
//
// The status is reset to 'pending': the row was already claimed by the
// transmission loop, so without this it would never be picked up again.
func (d *Database) RescheduleTransmission(id int64, delaySeconds float64) error {
	now := time.Now().Unix()
	scheduled := now + int64(round64(delaySeconds))
	if scheduled < now {
		scheduled = now
	}
	_, err := d.db.Exec("UPDATE transmission_queue SET status = 'pending', scheduled_at = ? WHERE id = ?", scheduled, id)
	return err
}

// GetKnownNodes returns every callsign we have ever heard from.
func (d *Database) GetKnownNodes() ([]string, error) {
	rows, err := d.db.Query("SELECT callsign FROM nodes ORDER BY callsign")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []string
	for rows.Next() {
		var callsign string
		if err := rows.Scan(&callsign); err != nil {
			return nil, err
		}
		nodes = append(nodes, callsign)
	}
	return nodes, rows.Err()
}

// PurgePendingTransmissions drops queued transmissions left over from a
// previous run. They are stale (often the result of a runaway fragment
// loop) and would otherwise be transmitted on startup.
func (d *Database) PurgePendingTransmissions() (int64, error) {
	res, err := d.db.Exec("DELETE FROM transmission_queue WHERE status IN ('pending', 'transmitting')")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *Database) GetActiveNodes(sinceSec int64) ([]map[string]interface{}, error) {
	cutoff := time.Now().Unix() - sinceSec
	rows, err := d.db.Query("SELECT callsign, first_seen, last_seen, last_sync, message_count, sync_count, req_count FROM nodes WHERE last_seen > ?", cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []map[string]interface{}
	for rows.Next() {
		var callsign string
		var firstSeen, lastSeen int64
		var lastSync *int64
		var msgCount, syncCount, reqCount int
		if err := rows.Scan(&callsign, &firstSeen, &lastSeen, &lastSync, &msgCount, &syncCount, &reqCount); err != nil {
			return nil, err
		}
		node := map[string]interface{}{
			"callsign":      callsign,
			"first_seen":    firstSeen,
			"last_seen":     lastSeen,
			"last_sync":     lastSync,
			"message_count": msgCount,
			"sync_count":    syncCount,
			"req_count":     reqCount,
		}
		nodes = append(nodes, node)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return nodes, nil
}

func (d *Database) GetChannels() ([]map[string]interface{}, error) {
	rows, err := d.db.Query("SELECT name, first_message, last_message, message_count, unique_nodes FROM channels ORDER BY last_message DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var channels []map[string]interface{}
	for rows.Next() {
		var name string
		var firstMsg, lastMsg int64
		var msgCount, uniqueNodes int
		if err := rows.Scan(&name, &firstMsg, &lastMsg, &msgCount, &uniqueNodes); err != nil {
			return nil, err
		}
		channels = append(channels, map[string]interface{}{
			"name":          name,
			"first_message": firstMsg,
			"last_message":  lastMsg,
			"message_count": msgCount,
			"unique_nodes":  uniqueNodes,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return channels, nil
}

func (d *Database) CleanupSeenCache(ttlSeconds int64) error {
	cutoff := time.Now().Unix() - ttlSeconds
	_, err := d.db.Exec("DELETE FROM seen_cache WHERE seen_at < ?", cutoff)
	return err
}

func (d *Database) updateChannelStats(channel, fromNode string) {
	now := time.Now().Unix()
	if _, err := d.db.Exec(`INSERT INTO channels (name, first_message, last_message, message_count, unique_nodes) VALUES (?, ?, ?, 1, 1) ON CONFLICT(name) DO UPDATE SET last_message = ?, message_count = message_count + 1`, channel, now, now, now); err != nil {
		slog.Error("updateChannelStats: insert/update failed", "channel", channel, "err", err)
	}
	if _, err := d.db.Exec(`UPDATE channels SET unique_nodes = (SELECT COUNT(DISTINCT from_node) FROM messages WHERE channel = ?) WHERE name = ?`, channel, channel); err != nil {
		slog.Error("updateChannelStats: unique_nodes update failed", "channel", channel, "err", err)
	}
}

func (d *Database) UpdateNodeStats(callsign, eventType string) {
	now := time.Now().Unix()
	var err error
	switch eventType {
	case "message":
		_, err = d.db.Exec(`INSERT INTO nodes (callsign, first_seen, last_seen, message_count, sync_count, req_count) VALUES (?, ?, ?, 1, 0, 0) ON CONFLICT(callsign) DO UPDATE SET last_seen = ?, message_count = message_count + 1`, callsign, now, now, now)
	case "sync":
		_, err = d.db.Exec(`INSERT INTO nodes (callsign, first_seen, last_seen, last_sync, message_count, sync_count, req_count) VALUES (?, ?, ?, ?, 0, 1, 0) ON CONFLICT(callsign) DO UPDATE SET last_seen = ?, last_sync = ?, sync_count = sync_count + 1`, callsign, now, now, now, now, now)
	}
	if err != nil {
		slog.Error("updateNodeStats failed", "callsign", callsign, "event", eventType, "err", err)
	}
}

func (d *Database) GetMessageForAPI(id string) (map[string]interface{}, error) {
	msg, err := d.GetMessage(id)
	if err != nil || msg == nil {
		return nil, err
	}
	return msgRowToMap(msg), nil
}

func (d *Database) GetRecentMessagesForAPI(limit int, channel, fromNode *string, before string) ([]map[string]interface{}, error) {
	rows, err := d.GetRecentMessages(limit, channel, fromNode, before)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		result = append(result, msgRowToMap(row))
	}
	return result, nil
}

func msgRowToMap(msg *MessageRow) map[string]interface{} {
	m := map[string]interface{}{
		"id":          msg.ID,
		"from_node":   msg.FromNode,
		"author":      msg.Author,
		"timestamp":   msg.Timestamp,
		"channel":     msg.Channel,
		"reply_to":    msg.ReplyTo,
		"body":        msg.Body,
		"received_at": time.Unix(msg.ReceivedAt, 0).UTC().Format("20060102T150405.000Z"),
	}
	if msg.Seq != nil {
		m["seq"] = *msg.Seq
	}
	if msg.TransmittedAt != nil {
		m["transmitted_at"] = time.Unix(*msg.TransmittedAt, 0).UTC().Format("20060102T150405.000Z")
	} else {
		m["transmitted_at"] = nil
	}
	return m
}

// Fragment persistence

func (d *Database) SaveFragment(messageID string, idx, total int, data []byte) error {
	_, err := d.db.Exec(`INSERT OR IGNORE INTO fragments (message_id, idx, total, data, received_at) VALUES (?, ?, ?, ?, ?)`,
		messageID, idx, total, data, time.Now().Unix())
	return err
}

func (d *Database) CleanupOldFragments(maxAgeSec int64) error {
	cutoff := time.Now().Unix() - maxAgeSec
	_, err := d.db.Exec("DELETE FROM fragments WHERE received_at < ?", cutoff)
	return err
}

// User stats tracking

func (d *Database) UpdateUserStats(username string) {
	now := time.Now().Unix()
	if _, err := d.db.Exec(`INSERT INTO users (username, first_seen, last_seen, message_count) VALUES (?, ?, ?, 1)
		ON CONFLICT(username) DO UPDATE SET last_seen = ?, message_count = message_count + 1`,
		username, now, now, now); err != nil {
		slog.Error("UpdateUserStats failed", "username", username, "err", err)
	}
}

// UpdateNodeSync updates sync-specific stats for a node
func (d *Database) UpdateNodeSync(callsign string) {
	d.UpdateNodeStats(callsign, "sync")
}

// Channel creation

func (d *Database) CreateChannel(name string) error {
	now := time.Now().Unix()
	_, err := d.db.Exec(`INSERT OR IGNORE INTO channels (name, first_message, last_message, message_count, unique_nodes) VALUES (?, ?, ?, 0, 0)`,
		name, now, now)
	return err
}

func (d *Database) DeleteChannel(name string) error {
	var count int
	if err := d.db.QueryRow("SELECT COUNT(*) FROM messages WHERE channel = ?", name).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("channel has messages")
	}
	result, err := d.db.Exec("DELETE FROM channels WHERE name = ?", name)
	if err != nil {
		return err
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("channel not found")
	}
	return nil
}

// Mark message as transmitted

func (d *Database) MarkMessageTransmitted(id string) error {
	now := time.Now().Unix()
	_, err := d.db.Exec("UPDATE messages SET transmitted_at = ? WHERE id = ?", now, id)
	return err
}

func (d *Database) IncrementRebroadcastCount(id string) error {
	_, err := d.db.Exec("UPDATE messages SET rebroadcast_count = rebroadcast_count + 1 WHERE id = ?", id)
	return err
}

func round64(f float64) int64 {
	if f < 0 {
		return int64(f - 0.5)
	}
	return int64(f + 0.5)
}
