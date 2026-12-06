package desktopipc

import (
	"anykvm/internal/capture"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type TestDesktop struct {
	Value  byte
	Inputs atomic.Int32
}

func (w *TestDesktop) Input(_ InputRequest, _ *bool) error {
	w.Inputs.Add(1)
	return errors.New("desktop changed during SendInput")
}
func (w *TestDesktop) Cursor(_ bool, r *CursorReply) error { r.Present = w.Value != 0; return nil }
func (w *TestDesktop) Keyframe(id uint64, r *bool) error {
	if id == 0 {
		return errors.New("missing capture ID")
	}
	*r = true
	return nil
}

func TestKeyframeForwardingKeepsCaptureID(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := b.Device("screen:0")
	if err := d.RequestKeyframe(); err == nil {
		t.Fatal("closed capture accepted request")
	}
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	id := d.options.ID
	stop := connectTestWorker(t, b, 1)
	defer close(stop)
	if err := d.RequestKeyframe(); err != nil {
		t.Fatal(err)
	}
	if d.options.ID != id {
		t.Fatal("keyframe restarted capture")
	}
}

func TestCursorAbsenceIsNotAnExplicitHide(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	first := connectTestWorker(t, b, 0)
	c := &Cursor{Broker: b}
	state, err := c.Capture()
	if err != nil || state != nil {
		t.Fatal("absent cursor became an explicit hide", state, err)
	}
	close(first)
	second := connectTestWorker(t, b, 1)
	defer close(second)
	state, err = c.Capture()
	if err != nil || state == nil || state.Width != 0 {
		t.Fatal("explicit hidden cursor was lost", state, err)
	}
}

func (w *TestDesktop) Video(_ VideoOptions, r *VideoReply) error {
	*r = VideoReply{Data: []byte{w.Value, 0, 0, 255}, Width: 1, Height: 1, Format: capture.FormatRaw}
	return nil
}
func (w *TestDesktop) CloseVideo(_ uint64, r *bool) error { return nil }

func connectTestWorker(t *testing.T, b *Broker, value byte) chan struct{} {
	t.Helper()
	stop := make(chan struct{})
	env := b.Environment()
	b.mu.Lock()
	generation := b.generation
	b.mu.Unlock()
	go func() { _ = Serve(env[AddressEnv], env[TokenEnv], &TestDesktop{Value: value}, stop) }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		ready := b.generation > generation
		b.mu.Unlock()
		if ready {
			return stop
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("worker did not connect")
	return nil
}

func TestInputDuringTransitionDoesNotTerminateSession(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := b.Device("screen:0")
	if err := d.KeyDown(4); err != nil {
		t.Fatal("missing worker terminated input session", err)
	}
	stop := connectTestWorker(t, b, 1)
	defer close(stop)
	if err := d.MouseMove(100, 100); err != nil {
		t.Fatal("desktop switch error terminated input session", err)
	}
}
func TestCaptureSurvivesWorkerReplacement(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := b.Device("screen:0")
	d.Open()
	defer d.Close()
	first := connectTestWorker(t, b, 1)
	frame, err := d.Capture()
	if err != nil || frame.Data[0] != 1 {
		t.Fatalf("first frame: %v", err)
	}
	close(first)
	// The same open capture device waits for a different desktop worker.
	result := make(chan *capture.Frame, 1)
	go func() { f, _ := d.Capture(); result <- f }()
	select {
	case <-result:
		t.Fatal("capture ended before a replacement worker")
	case <-time.After(50 * time.Millisecond):
	}
	second := connectTestWorker(t, b, 2)
	defer close(second)
	select {
	case f := <-result:
		if f == nil || f.Data[0] != 2 {
			t.Fatal("stale or missing frame")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("replacement did not resume capture")
	}
}
func TestCaptureCloseWhileWorkerAbsent(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := b.Device("screen:0")
	d.Open()
	result := make(chan error, 1)
	go func() { _, err := d.Capture(); result <- err }()
	d.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("closed capture returned success")
		}
	case <-time.After(time.Second):
		t.Fatal("close blocked on missing worker")
	}
}
func TestUnauthenticatedWorkerCannotReplaceDesktop(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	stop := connectTestWorker(t, b, 7)
	defer close(stop)
	conn, err := net.Dial("tcp", b.Environment()[AddressEnv])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write(make([]byte, 32))
	conn.SetReadDeadline(time.Now().Add(time.Second))
	var reply [1]byte
	if _, err = conn.Read(reply[:]); err == nil {
		t.Fatal("unauthenticated connection accepted")
	}
	d := b.Device("screen:0")
	d.Open()
	defer d.Close()
	f, err := d.Capture()
	if err != nil || f.Data[0] != 7 {
		t.Fatal("unauthenticated worker displaced desktop")
	}
}
