package desktopipc

import "anykvm/internal/capture"

type Cursor struct{ Broker *Broker }

// An absent native cursor requests the protocol's fallback pointer. A present
// empty state explicitly hides it, so those cases must survive serialization.
type CursorReply struct {
	Present bool
	State   capture.CursorState
}

func (c *Cursor) Open() error  { return nil }
func (c *Cursor) Close() error { return nil }
func (c *Cursor) Capture() (*capture.CursorState, error) {
	var reply CursorReply
	if err := c.Broker.call("Cursor", false, &reply); err != nil {
		return nil, nil
	}
	if !reply.Present {
		return nil, nil
	}
	return &reply.State, nil
}
func (c *Cursor) CaptureNative() (*capture.CursorState, error) { return c.Capture() }

type ClipboardRequest struct {
	Operation, Text string
	First, Second   []byte
}
type ClipboardReply struct {
	Text          string
	First, Second []byte
	Available     bool
	Revision      uint64
}
type Clipboard struct{ Broker *Broker }

func (c *Clipboard) exchange(q ClipboardRequest) (ClipboardReply, error) {
	var r ClipboardReply
	err := c.Broker.call("Clipboard", q, &r)
	c.Broker.mu.Lock()
	r.Revision ^= c.Broker.generation << 32
	c.Broker.mu.Unlock()
	return r, err
}
func (c *Clipboard) ReadText() (string, bool, uint64, error) {
	r, e := c.exchange(ClipboardRequest{Operation: "readText"})
	return r.Text, r.Available, r.Revision, e
}
func (c *Clipboard) WriteText(v string) (uint64, error) {
	r, e := c.exchange(ClipboardRequest{Operation: "writeText", Text: v})
	return r.Revision, e
}
func (c *Clipboard) ReadRichText() ([]byte, []byte, uint64, error) {
	r, e := c.exchange(ClipboardRequest{Operation: "readRich"})
	return r.First, r.Second, r.Revision, e
}
func (c *Clipboard) WriteRichText(a, b []byte) (uint64, error) {
	r, e := c.exchange(ClipboardRequest{Operation: "writeRich", First: a, Second: b})
	return r.Revision, e
}
func (c *Clipboard) ReadImage() ([]byte, uint64, error) {
	r, e := c.exchange(ClipboardRequest{Operation: "readImage"})
	return r.First, r.Revision, e
}
func (c *Clipboard) WriteImage(v []byte) (uint64, error) {
	r, e := c.exchange(ClipboardRequest{Operation: "writeImage", First: v})
	return r.Revision, e
}
