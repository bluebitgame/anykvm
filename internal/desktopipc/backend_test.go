package desktopipc

import (
	"anykvm/internal/capture"
	"encoding/hex"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type BackendTestWorker struct {
	TestDesktop
	Backend                string
	Source, CaptureDisplay string
	DisplayID              uint32
	Fail                   atomic.Bool
	Closed                 atomic.Int32
	Calls                  atomic.Int32
}

func (w *BackendTestWorker) Video(o VideoOptions, r *VideoReply) error {
	w.Calls.Add(1)
	if o.Backend != w.Backend {
		return errors.New("wrong capture backend routed to worker")
	}
	if w.Source != "" && (o.Source != w.Source || o.CaptureDisplay != w.CaptureDisplay) {
		return errors.New("wrong display routed to worker")
	}
	if w.Fail.Load() {
		return errors.New("capture unavailable")
	}
	err := w.TestDesktop.Video(o, r)
	r.DesktopDisplayID = w.DisplayID
	return err
}
func (w *BackendTestWorker) CloseVideo(_ uint64, _ *bool) error { w.Closed.Add(1); return nil }

func connectBackendWorker(t *testing.T, b *Broker, worker *BackendTestWorker) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	env := b.Environment()
	go func() { _ = Serve(env[AddressEnv], env[TokenEnv], worker, stop) }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b.available() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("test worker did not connect")
}

func TestWGCVideoFallbackKeepsPrivilegedInput(t *testing.T) {
	system, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer system.Close()
	user, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	sysWorker := &BackendTestWorker{TestDesktop: TestDesktop{Value: 1}, Backend: "dxgi"}
	userWorker := &BackendTestWorker{TestDesktop: TestDesktop{Value: 2}, Backend: "wgc"}
	connectBackendWorker(t, system, sysWorker)
	connectBackendWorker(t, user, userWorker)
	d := system.Device("screen:0")
	d.PreferCapture(user)
	// Unspecified pixel/JPEG output also defaults to WGC.
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	check := func(value byte) {
		t.Helper()
		type result struct {
			frame *capture.Frame
			err   error
		}
		done := make(chan result, 1)
		go func() { frame, err := d.Capture(); done <- result{frame, err} }()
		var got result
		select {
		case got = <-done:
		case <-time.After(5 * time.Second):
			d.Close()
			<-done
			t.Fatal("backend routing did not produce a frame")
		}
		f, err := got.frame, got.err
		if err != nil || f == nil {
			t.Fatal("missing frame", err)
		}
		defer f.Release()
		if f.Format != capture.FormatRaw || f.Data[0] != value {
			t.Fatalf("wrong worker frame: %v", f.Data)
		}
	}
	check(2)
	id := d.options.ID
	_ = d.MouseMove(10, 10)
	if sysWorker.Inputs.Load() != 1 || userWorker.Inputs.Load() != 0 {
		t.Fatal("input escaped SYSTEM broker")
	}
	userWorker.Fail.Store(true)
	check(1)
	if userWorker.Closed.Load() != 1 || d.options.ID == id {
		t.Fatal("old WGC encoder was not retired on fallback")
	}
	userWorker.Fail.Store(false)
	d.retryPreferred = time.Time{}
	check(2)
	if sysWorker.Closed.Load() != 1 {
		t.Fatal("DXGI capture not closed before WGC resumed")
	}
	if err := user.ResetCredentials(); err != nil {
		t.Fatal(err)
	}
	check(1)
}

func TestExplicitDXGIBypassesAvailableWGCHelper(t *testing.T) {
	system, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer system.Close()
	user, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	sysWorker := &BackendTestWorker{TestDesktop: TestDesktop{Value: 1}, Backend: "dxgi"}
	userWorker := &BackendTestWorker{TestDesktop: TestDesktop{Value: 2}, Backend: "wgc"}
	connectBackendWorker(t, system, sysWorker)
	connectBackendWorker(t, user, userWorker)
	d := system.Device("screen:0")
	d.PreferCapture(user)
	if err := d.SetScreenBackend("dxgi"); err != nil {
		t.Fatal(err)
	}
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f, err := d.Capture()
	if err != nil || f == nil {
		t.Fatal("DXGI capture failed", err)
	}
	defer f.Release()
	if f.Data[0] != 1 || userWorker.Calls.Load() != 0 {
		t.Fatal("explicit DXGI attempted WGC")
	}
}

func TestAutomaticBackendPrefersWGCAcrossCodecsAndReopen(t *testing.T) {
	system, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer system.Close()
	user, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	connectBackendWorker(t, system, &BackendTestWorker{TestDesktop: TestDesktop{Value: 1}, Backend: "dxgi"})
	connectBackendWorker(t, user, &BackendTestWorker{TestDesktop: TestDesktop{Value: 2}, Backend: "wgc"})
	d := system.Device("screen:0")
	d.PreferCapture(user)
	for _, tc := range []struct {
		codec string
		value byte
	}{
		{"", 2}, {"h264", 2}, {"rawvideo", 2}, {"hevc", 2}, {"mjpeg", 2}, {"av1", 2}, {"nv12", 2},
	} {
		d.SetVideoCodec(tc.codec)
		if err := d.Open(); err != nil {
			t.Fatal(err)
		}
		f, err := d.Capture()
		if err != nil || f == nil {
			d.Close()
			t.Fatal("missing frame", err)
		}
		value := f.Data[0]
		f.Release()
		d.Close()
		if value != tc.value {
			t.Fatalf("codec %q used worker %d, want %d", tc.codec, value, tc.value)
		}
	}
}

func TestVirtualScreenDefaultsToWGCAfterDisplayAllocation(t *testing.T) {
	system, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer system.Close()
	user, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	sysWorker := &BackendTestWorker{TestDesktop: TestDesktop{Value: 1}, Source: "screen:virtual", DisplayID: 7}
	userWorker := &BackendTestWorker{TestDesktop: TestDesktop{Value: 2}, Backend: "wgc", Source: "screen:0", CaptureDisplay: `\\.\DISPLAY7`}
	connectBackendWorker(t, system, sysWorker)
	connectBackendWorker(t, user, userWorker)
	d := system.Device("screen:virtual")
	d.PreferCapture(user)
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i, want := range []byte{1, 2, 1, 2} {
		if i == 2 {
			userWorker.Fail.Store(true)
		} else if i == 3 {
			userWorker.Fail.Store(false)
			d.retryPreferred = time.Time{}
		}
		f, err := d.Capture()
		if err != nil || f == nil {
			t.Fatal("virtual screen capture failed", err)
		}
		got := f.Data[0]
		f.Release()
		if got != want {
			t.Fatalf("capture %d used worker %d, want %d", i, got, want)
		}
	}
	if err := d.MouseMove(10, 10); err != nil {
		t.Fatal(err)
	}
	if sysWorker.Inputs.Load() != 1 || userWorker.Inputs.Load() != 0 {
		t.Fatal("virtual screen input escaped SYSTEM broker")
	}
}

func TestCaptureCredentialRotationRejectsOldUser(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	old := b.Environment()
	connectBackendWorker(t, b, &BackendTestWorker{})
	if err := b.ResetCredentials(); err != nil {
		t.Fatal(err)
	}
	if b.available() || b.Environment()[TokenEnv] == old[TokenEnv] {
		t.Fatal("old helper capability retained")
	}
	c, err := net.Dial("tcp", old[AddressEnv])
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	secret, _ := hex.DecodeString(old[TokenEnv])
	c.SetDeadline(time.Now().Add(time.Second))
	if _, err := c.Write(secret); err != nil {
		t.Fatal(err)
	}
	var buf [1]byte
	if _, err := c.Read(buf[:]); err == nil {
		t.Fatal("revoked credential accepted")
	}
	if b.available() {
		t.Fatal("revoked helper replaced broker client")
	}
}
