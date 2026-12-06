package capture

import "sync/atomic"

// RDPInputTrace identifies one selected downstream input handler. Its metadata
// is immutable; upstream writes increment Forwarded only after a successful
// transport write. It contains key codes, never the raw input packet.
type RDPInputTrace struct {
	ID         uint64
	Peer, Path string
	Forwarded  atomic.Uint32
}
