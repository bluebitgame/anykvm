package rdp

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

type pointerWireConn struct {
	discardConn
	packets [][]byte
}

func (c *pointerWireConn) Close() error { return nil }

func (c *pointerWireConn) Write(p []byte) (int, error) {
	c.packets = append(c.packets, bytes.Clone(p))
	return len(p), nil
}

type pointerWireEvent struct {
	kind, flags uint16
	x, y        int
}

func (c *pointerWireConn) event(t *testing.T, index int) pointerWireEvent {
	t.Helper()
	if index >= len(c.packets) {
		t.Fatalf("wire event %d missing, have %d", index, len(c.packets))
	}
	p := c.packets[index]
	if len(p) < 12 {
		t.Fatal("truncated wire event")
	}
	p = p[len(p)-12:]
	e := pointerWireEvent{kind: le.Uint16(p[4:]), flags: le.Uint16(p[6:]), x: int(le.Uint16(p[8:])), y: int(le.Uint16(p[10:]))}
	if e.kind == 0x8004 {
		e.x, e.y = int(int16(e.x)), int(int16(e.y))
	}
	return e
}
func TestRelativeMouseSourceWireAndFallback(t *testing.T) {
	wire := &pointerWireConn{}
	s := &sourceSession{conn: wire, width: 100, height: 60, channel: 1003, user: 1002, share: shareID}
	s.relativeMouse.Store(true)
	c := &SourceClient{s: s}
	if err := c.MouseMoveRel(-32768, 32767); err != nil {
		t.Fatal(err)
	}
	if got := wire.event(t, 0); got != (pointerWireEvent{0x8004, 0x0800, -32768, 32767}) {
		t.Fatal(got)
	}
	_ = c.MouseMoveRel(40000, -40000)
	if a, b := wire.event(t, 1), wire.event(t, 2); a.x+b.x != 40000 || a.y+b.y != -40000 {
		t.Fatal("large delta truncated", a, b)
	}
	_ = c.MouseButton(1, true)
	if got := wire.event(t, 3); got != (pointerWireEvent{0x8004, 0x9000, 0, 0}) {
		t.Fatal("relative click repositioned pointer", got)
	}
	s.relativeMouse.Store(false)
	_ = c.MouseMoveRel(-100, 100)
	if got := wire.event(t, 4); got != (pointerWireEvent{0x8001, 0x0800, 0, 59}) {
		t.Fatal("absolute fallback", got)
	}
	s.relativeMouse.Store(true)
	c.SetMouseMode("absolute")
	_ = c.MouseMoveRel(10, -10)
	if got := wire.event(t, 5); got != (pointerWireEvent{0x8001, 0x0800, 10, 49}) {
		t.Fatal("Target absolute priority", got)
	}
	c.SetMouseMode("relative")
	before := len(wire.packets)
	_ = c.MouseMove(0, 0)
	if len(wire.packets) != before {
		t.Fatal("initial anchor moved pointer")
	}
	_ = c.MouseMove(32767, 32767)
	if got := wire.event(t, before); got != (pointerWireEvent{0x8004, 0x0800, 99, 59}) {
		t.Fatal("Target relative priority", got)
	}
}
func TestRelativeMouseCapabilitiesAndVersion(t *testing.T) {
	packet := join([]byte{2, 0xf0, 0x80}, sourceConnect(640, 480, 1, false))
	client, err := parseConnect(packet)
	if err != nil || client.protocolVersion != relativeMouseVersion {
		t.Fatalf("client version=%#x err=%v", client.protocolVersion, err)
	}
	for _, relative := range []bool{false, true} {
		wire := &pointerWireConn{}
		s := &sourceSession{conn: wire, width: 640, height: 480, user: 1002, channel: 1003}
		if err := s.activate(demandActiveInput(640, 480, relative)); err != nil {
			t.Fatal(err)
		}
		if s.relativeMouse.Load() != relative {
			t.Fatal("server capability ignored")
		}
		confirm := wire.packets[0]
		idx := bytes.Index(confirm, []byte{13, 0, 88, 0})
		if idx < 0 || le.Uint16(confirm[idx+4:])&inputFlagMouseRelative == 0 {
			t.Fatal("client support not advertised")
		}
	}
	input := make([]byte, 84)
	le.PutUint16(input, inputFlagMouseRelative)
	confirm := shareControl(3, join(u32(shareID), u16(userChannel), u16(0), u16(4+4+len(input)), u16(1), u16(0), capability(13, input)))
	caps, err := confirmActiveCapabilities(confirm)
	if err != nil || !caps.relativeMouse {
		t.Fatal("client relative capability not parsed", err)
	}
}

type pointerDelivery struct {
	kind         string
	x, y, button int
	down         bool
}
type relativeTestHID struct {
	sourceRecordingHID
	pointerMu         sync.Mutex
	events            []pointerDelivery
	mode              string
	target            *int
	relativeAvailable *bool
}

func (h *relativeTestHID) RDPRelativeMouseAvailable() bool {
	return h.relativeAvailable == nil || *h.relativeAvailable
}

func (h *relativeTestHID) MouseMove(x, y int) error {
	h.pointerMu.Lock()
	h.events = append(h.events, pointerDelivery{kind: "absolute", x: x, y: y})
	h.pointerMu.Unlock()
	return nil
}
func (h *relativeTestHID) MouseMoveRel(x, y int) error {
	h.pointerMu.Lock()
	h.events = append(h.events, pointerDelivery{kind: "relative", x: x, y: y})
	h.pointerMu.Unlock()
	return nil
}
func (h *relativeTestHID) MouseButton(button int, down bool) error {
	h.pointerMu.Lock()
	h.events = append(h.events, pointerDelivery{kind: "button", button: button, down: down})
	h.pointerMu.Unlock()
	return nil
}
func (h *relativeTestHID) RDPMousePolicy() (any, string) {
	mode := h.mode
	if mode == "" {
		mode = "auto"
	}
	return h.target, mode
}
func (h *relativeTestHID) next(t *testing.T) pointerDelivery {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		h.pointerMu.Lock()
		if len(h.events) > 0 {
			e := h.events[0]
			h.events = h.events[1:]
			h.pointerMu.Unlock()
			return e
		}
		h.pointerMu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("pointer delivery timeout")
		}
		time.Sleep(time.Millisecond)
	}
}
func slowRelative(flags uint16, dx, dy int16) []byte {
	return join(u16(1), u16(0), u32(0), u16(0x8004), u16(int(flags)), u16(int(uint16(dx))), u16(int(uint16(dy))))
}
func fastRelative(flags uint16, dx, dy int16) []byte {
	return join([]byte{4, 5 << 5}, u16(int(flags)), u16(int(uint16(dx))), u16(int(uint16(dy))))
}
func TestRelativeMouseReceivePathsAndTargetPolicy(t *testing.T) {
	h := &relativeTestHID{}
	i := &inputState{hid: h}
	i.geometry(100, 60, 100, 60)
	i.relativeMouse.Store(true)
	if err := i.slow(slowRelative(0x9800, -32768, 32767)); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t); got != (pointerDelivery{kind: "relative", x: -32768, y: 32767}) {
		t.Fatal("relative movement scaled or clamped", got)
	}
	if got := h.next(t); got != (pointerDelivery{kind: "button", button: 1, down: true}) {
		t.Fatal(got)
	}
	if err := i.fast(fastRelative(0x1000, 0, 0)); err != nil {
		t.Fatal(err)
	}
	_ = h.next(t)
	if got := h.next(t); got.down || got.button != 1 {
		t.Fatal(got)
	}
	h.mode = "absolute"
	if err := i.slow(slowRelative(0x0800, 12, 8)); err != nil {
		t.Fatal(err)
	}
	if got := h.next(t); got.kind != "absolute" || got.x <= 0 || got.y <= 0 {
		t.Fatal("Target absolute override lost", got)
	}
	h.mode = "relative"
	_ = i.mouse(0x0800, 10, 10, false)
	if got := h.next(t); got != (pointerDelivery{kind: "relative"}) {
		t.Fatal("anchor jumped", got)
	}
	_ = i.mouse(0x0800, 20, 15, false)
	if got := h.next(t); got != (pointerDelivery{kind: "relative", x: 10, y: 5}) {
		t.Fatal(got)
	}
	target := 1
	h.target = &target
	_ = i.mouse(0x0800, 70, 40, false)
	if got := h.next(t); got != (pointerDelivery{kind: "relative"}) {
		t.Fatal("Target switch reused old anchor", got)
	}
	i.geometry(200, 120, 200, 120)
	_ = i.mouse(0x0800, 100, 60, false)
	if got := h.next(t); got != (pointerDelivery{kind: "relative"}) {
		t.Fatal("resize reused old anchor", got)
	}
	i.relativeMouse.Store(false)
	if err := i.slow(slowRelative(0x0800, 1, 1)); err == nil {
		t.Fatal("unnegotiated slow relative event accepted")
	}
	if err := i.fast(fastRelative(0x0800, 1, 1)); err == nil {
		t.Fatal("unnegotiated fast relative event accepted")
	}
	i.relativeMouse.Store(true)
	bad := fastRelative(0x0800, 1, 1)
	bad[1] |= 1
	if err := i.fast(bad); err == nil {
		t.Fatal("invalid relative fast flags accepted")
	}
	available := false
	h.relativeAvailable = &available
	_ = i.mouse(0x0800, 80, 30, false)
	if got := h.next(t); got.kind != "absolute" || got.x <= 0 || got.y <= 0 {
		t.Fatal("unsupported upstream lost original absolute position", got)
	}
}

type relativeQueueHID struct {
	relativeTestHID
	entered, unblock chan struct{}
}

func (h *relativeQueueHID) KeyDown(uint8) error { close(h.entered); <-h.unblock; return nil }
func TestRelativeMouseQueuedCapabilitySnapshot(t *testing.T) {
	h := &relativeQueueHID{entered: make(chan struct{}), unblock: make(chan struct{})}
	c := &client{s: &Server{}, done: make(chan struct{}), conn: &pointerWireConn{}}
	c.input.activate(h)
	c.input.geometry(100, 60, 100, 60)
	c.input.relativeMouse.Store(true)
	c.startInputWorker()
	defer func() { close(c.done); c.stopInputWorker(); c.s.wg.Wait() }()
	key := join(u16(1), u16(0), u32(0), u16(4), u16(0), u16(0x1e), u16(0))
	if err := c.queueInput(key, false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.entered:
	case <-time.After(time.Second):
		close(h.unblock)
		t.Fatal("input worker did not enter blocked dispatch")
	}
	if err := c.queueInput(slowRelative(0x0800, -37, 29), false); err != nil {
		close(h.unblock)
		t.Fatal(err)
	}
	c.input.relativeMouse.Store(false)
	close(h.unblock)
	if got := h.next(t); got != (pointerDelivery{kind: "relative", x: -37, y: 29}) {
		t.Fatal("reactivation changed queued input capability", got)
	}
}
