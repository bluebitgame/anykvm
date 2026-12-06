//go:build cgo

// ENet deadlines and socket waits both use milliseconds. Pass the full remaining
// budget to the blocking wait; short waits must not become zero-delay polling.
#include "third_party/enet/protocol.c"
