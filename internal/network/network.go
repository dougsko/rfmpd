package network

import (
	"context"
	"time"
)

// NetworkClient is the interface that all modem clients must implement.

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

// Modem73Controller is implemented by clients that expose a Modem73-style
// control port (length-prefixed JSON over TCP). The daemon and API layers
// type-assert a NetworkClient to this interface to use control features,
// which keeps the base NetworkClient interface free of modem-specific
// concerns.
type Modem73Controller interface {
	// ControlSendCommand sends a command to the modem's control port.
	// The command is sent as 4-byte big-endian length prefix + JSON payload.
	ControlSendCommand(cmd interface{}) error
	// ControlRequest sends a command and waits for a response with a timeout.
	// Returns the raw JSON response from the modem.
	ControlRequest(cmd interface{}, timeout time.Duration) ([]byte, error)
	// IsControlConnected reports whether the control connection is active.
	IsControlConnected() bool
	// ControlPortNumber returns the configured control port.
	ControlPortNumber() int
}

var _ Modem73Controller = (*Modem73Client)(nil)
