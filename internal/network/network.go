package network

import "context"

// NetworkClient is the interface that all modem clients must implement.
// It abstracts over Direwolf and Modem73 (or any future modem) so the
// daemon and API layers can work with any implementation.
type NetworkClient interface {
	// IsConnected reports whether the client is currently connected
	// to the modem's TCP port.
	IsConnected() bool
	// Connect establishes a TCP connection to the modem (port 8001
	// by default) and resets the KISS protocol.
	Connect(ctx context.Context) error
	// Run starts the client's receive loop (blocks until ctx is done).
	Run(ctx context.Context)
	// Close closes the TCP connection, if any.
	Close()
	// SendFrame takes an AX.25 frame's payload and sends it as a
	// KISS data frame over the connection.
	SendFrame(info []byte) error
	// SetOnFrame sets the callback invoked for each received KISS data
	// frame containing an AX.25 UI frame.
	SetOnFrame(func([]byte))
}
