package storage

// Store defines the interface for message storage operations.
// Implementations include Database (SQLite) and MemoryStore (in-memory for tests).
type Store interface {
    // Messages
    SaveMessage(msg map[string]interface{}) (bool, error)
    SaveMessageWithSeq(msg map[string]interface{}, fromNode string) (bool, int, error)
    GetMessage(id string) (*MessageRow, error)
    GetRecentMessages(limit int, channel, fromNode *string, before string) ([]*MessageRow, error)
    GetMessageCount() (int, error)
    MarkSeen(messageID string, fragmentIdx *int, rebroadcast bool) error
    MarkSeenIfNew(messageID string, fragmentIdx *int) (bool, error)
    GetVectorClock() (map[string]int, error)
    GetAllSequences(fromNode string) ([]int, error)
    GetAllMessageIDs(fromNode string) ([][6]byte, error)
    GetMessageIDsNewestFirst(fromNode string) ([][6]byte, error)
    GetMessagesByIDs(ids [][6]byte) ([]*MessageRow, error)
    GetMessageIDsSince(fromNode string, sinceDeltaSeq uint64) ([][6]byte, error)
    GetMessageIDsBetween(fromNode string, startDeltaSeq, endDeltaSeq uint64) ([][6]byte, error)
    SetMessageDeltaSeq(ids [][6]byte, deltaSeq uint64) error
    GetMessagesAfterSeq(fromNode string, afterSeq int) ([]*MessageRow, error)
    
    // Fragments
    SaveFragment(messageID string, idx, total int, data []byte) error
    CleanupOldFragments(maxAgeSec int64) error
    
    // Transmission queue
    QueueTransmission(frameType, frameData string, delaySeconds float64) error
    TxNotify() <-chan struct{}
    GetNextTransmission() (map[string]interface{}, error)
    MarkTransmitted(id int64) error
    MarkTransmissionFailed(id int64, maxRetries int) error
    CleanupTransmissionQueue() error
    PurgePendingTransmissions() (int64, error)
    RescheduleTransmission(id int64, delaySeconds float64) error
    
    // Nodes
    GetNodeLastSeen() (map[string]int64, error)
    GetKnownNodes() ([]string, error)
    GetActiveNodes(sinceSec int64) ([]map[string]interface{}, error)
    UpdateNodeStats(callsign, eventType string)
    UpdateNodeSync(callsign string)
    GetFilterSize(node string) (int, error)
    SetFilterSize(node string, size int) error
    GetLastDeltaSeq(node string) (uint64, error)
    SetLastDeltaSeq(node string, seq uint64) error
    
    // Channels
    GetChannels() ([]map[string]interface{}, error)
    CreateChannel(name string) error
    DeleteChannel(name string) error
    
    // Users
    UpdateUserStats(username string)
    
    // Message transmission tracking
    MarkMessageTransmitted(messageID string) error
    IncrementRebroadcastCount(messageID string) error
    
    // Cleanup
    CleanupSeenCache(ttlSeconds int64) error
    
    // API-specific methods (return map for JSON serialization)
    GetMessageForAPI(id string) (map[string]interface{}, error)
    GetRecentMessagesForAPI(limit int, channel, fromNode *string, before string) ([]map[string]interface{}, error)
    
    // DB management
    Close() error
}
