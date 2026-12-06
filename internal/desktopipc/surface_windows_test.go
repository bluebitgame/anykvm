package desktopipc

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"bytes"
	"encoding/gob"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type surfaceTestDevice struct {
	capture.Device
	gpu      bool
	freed    atomic.Int32
	captured time.Time
	pts      int64
}

func TestNTVideoHandleLifetime(t *testing.T) {
	original, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(original)
	r := VideoReply{Format: capture.FormatSurface, Width: 64, Height: 64, Surface: &VideoSurface{Lease: 1, Handle: uint64(original), Width: 64, Height: 64, NTHandle: true}}
	if _, err := remoteVideoFrame(r, nil, 1, true); err == nil {
		t.Fatal("unsupervised NT handle was accepted")
	}
	f, err := remoteVideoFrame(r, nil, 1, true, uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	copyHandle := windows.Handle(f.Surface.SharedTexture)
	if !f.Surface.SharedNTHandle || copyHandle == original {
		t.Fatal("NT handle was not duplicated")
	}
	retained := f.Buffer.Retain()
	f.Release()
	if _, err := windows.WaitForSingleObject(copyHandle, 0); err != nil {
		t.Fatal("queued reference lost its NT handle")
	}
	retained.Release()
	if _, err := windows.WaitForSingleObject(copyHandle, 0); err == nil {
		t.Fatal("consumer NT handle leaked")
	}
	if err := windows.SetEvent(original); err != nil {
		t.Fatal("consumer closed the producer handle")
	}
}

func TestBrokerSupervisedProcessBinding(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	pid := uint32(os.Getpid())
	b.SetWorkerProcessID(pid)
	stop := connectTestWorker(t, b, 1)
	defer close(stop)
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if b.connectionProcessID(c) != pid {
		t.Fatal("supervised PID was not bound to connection")
	}
	b.SetWorkerProcessID(pid + 1)
	if b.connectionProcessID(c) != pid {
		t.Fatal("old connection adopted replacement PID")
	}
	if err := b.ResetCredentials(); err != nil {
		t.Fatal(err)
	}
	if b.connectionProcessID(c) != 0 {
		t.Fatal("revoked connection retained a process capability")
	}
}

func (d *surfaceTestDevice) SetGPUSurface(v bool) { d.gpu = v }
func (d *surfaceTestDevice) Close() error         { return nil }
func (d *surfaceTestDevice) Capture() (*capture.Frame, error) {
	if !d.gpu {
		return &capture.Frame{CapturedAt: d.captured, PresentationPTS: d.pts, Format: capture.FormatRaw, Data: make([]byte, 64*64*4), Width: 64, Height: 64}, nil
	}
	return &capture.Frame{CapturedAt: d.captured, PresentationPTS: d.pts, Format: capture.FormatSurface, Width: 64, Height: 64, Surface: &gpuconv.Surface{Width: 64, Height: 64, SharedTexture: 0x123456789, AdapterLUID: 0x123456789abcdef}, Buffer: framebuf.New(nil, func() { d.freed.Add(1) })}, nil
}

func TestWorkerPreservesCaptureClockRawAndSurface(t *testing.T) {
	for _, gpu := range []bool{false, true} {
		d := &surfaceTestDevice{captured: time.Now().Add(-3 * time.Second), pts: 123456789012345}
		w := &Worker{videos: map[uint64]*workerVideo{1: {device: d}}}
		defer w.Close()
		var reply, received VideoReply
		if err := w.Video(VideoOptions{ID: 1, Source: "screen:0", GPUSurface: gpu}, &reply); err != nil {
			t.Fatal(err)
		}
		var wire bytes.Buffer
		if err := gob.NewEncoder(&wire).Encode(reply); err != nil {
			t.Fatal(err)
		}
		if err := gob.NewDecoder(&wire).Decode(&received); err != nil {
			t.Fatal(err)
		}
		f, err := remoteVideoFrame(received, nil, 1, gpu)
		if err != nil {
			t.Fatal(err)
		}
		if !f.CapturedAt.Equal(d.captured) || f.PresentationPTS != d.pts {
			t.Fatalf("gpu=%t: source clock replaced by RPC receive time: %v/%d", gpu, f.CapturedAt, f.PresentationPTS)
		}
		f.Release()
	}
}

type surfaceTestImporter struct{ pins atomic.Int32 }

func (p *surfaceTestImporter) Pin(*gpuconv.Surface) (func(), error) {
	p.pins.Add(1)
	return func() { p.pins.Add(-1) }, nil
}
func (*surfaceTestImporter) Close() {}

func TestWorkerSurfaceLeaseBoundAndClose(t *testing.T) {
	d := &surfaceTestDevice{}
	w := &Worker{videos: map[uint64]*workerVideo{1: {device: d}}}
	for i := 0; i < 5; i++ {
		var r VideoReply
		if err := w.Video(VideoOptions{ID: 1, Source: "screen:0", GPUSurface: true}, &r); err != nil {
			t.Fatal(err)
		}
		if i < 4 && (r.Surface == nil || len(r.Data) != 0 || r.Surface.Lease != uint64(i+1)) {
			t.Fatal("snapshot not retained as metadata")
		}
		if i == 4 && r.Surface != nil {
			t.Fatal("snapshot lease bound exceeded")
		}
	}
	if d.freed.Load() != 1 {
		t.Fatal("dropped snapshot not released")
	}
	var closed bool
	if err := w.CloseVideo(1, &closed); err != nil {
		t.Fatal(err)
	}
	if d.freed.Load() != 1 {
		t.Fatal("capture close destroyed queued snapshots")
	}
	var released bool
	w.ReleaseVideoSurface(ReleaseVideoSurfaceRequest{1, 1}, &released)
	if !released || d.freed.Load() != 2 {
		t.Fatal("late release after capture close was lost")
	}
	w.ReleaseVideoSurface(ReleaseVideoSurfaceRequest{1, 1}, &released)
	if released || d.freed.Load() != 2 {
		t.Fatal("duplicate release freed another lease")
	}
	w.Close()
	if d.freed.Load() != 5 {
		t.Fatal("connection close leaked snapshot leases")
	}
}

type SurfaceTestRPC struct {
	TestDesktop
	inner  *Worker
	source *surfaceTestDevice
}

func (w *SurfaceTestRPC) Video(o VideoOptions, r *VideoReply) error {
	w.inner.mu.Lock()
	if w.inner.videos[o.ID] == nil {
		w.inner.videos[o.ID] = &workerVideo{device: w.source}
	}
	w.inner.mu.Unlock()
	return w.inner.Video(o, r)
}
func (w *SurfaceTestRPC) CloseVideo(id uint64, r *bool) error { return w.inner.CloseVideo(id, r) }
func (w *SurfaceTestRPC) ReleaseVideoSurface(q ReleaseVideoSurfaceRequest, r *bool) error {
	return w.inner.ReleaseVideoSurface(q, r)
}
func (w *SurfaceTestRPC) Close() error { return w.inner.Close() }
func startSurfaceTestRPC(t *testing.T, b *Broker) (*SurfaceTestRPC, func()) {
	t.Helper()
	w := &SurfaceTestRPC{inner: &Worker{videos: make(map[uint64]*workerVideo)}, source: &surfaceTestDevice{}}
	stop := make(chan struct{})
	var once sync.Once
	closeWorker := func() { once.Do(func() { close(stop) }) }
	t.Cleanup(closeWorker)
	env := b.Environment()
	b.mu.Lock()
	generation := b.generation
	b.mu.Unlock()
	go func() { _ = Serve(env[AddressEnv], env[TokenEnv], w, stop) }()
	waitSurfaceTest(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.generation > generation })
	return w, closeWorker
}
func waitSurfaceTest(t *testing.T, ready func() bool) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		if ready() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("snapshot operation did not complete")
}

func TestSurfaceRPCOwnershipAndReplacement(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	first, stopFirst := startSurfaceTestRPC(t, b)
	d := b.Device("screen:0")
	d.SetGPUSurface(true)
	importer := &surfaceTestImporter{}
	d.surfaceImporter = importer
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	f, err := d.Capture()
	if err != nil {
		t.Fatal(err)
	}
	if f.Format != capture.FormatSurface || len(f.Data) != 0 || f.Surface.SharedTexture != 0x123456789 || f.Surface.AdapterLUID != 0x123456789abcdef {
		t.Fatal("wire descriptor changed")
	}
	retained := f.Buffer.Retain()
	f.Release()
	if first.source.freed.Load() != 0 || importer.pins.Load() != 1 {
		t.Fatal("queue retain did not own remote snapshot")
	}
	stopFirst()
	second, _ := startSurfaceTestRPC(t, b)
	next, err := d.Capture()
	if err != nil {
		t.Fatal(err)
	}
	retained.Release()
	waitSurfaceTest(t, func() bool { return first.source.freed.Load() == 1 })
	if second.source.freed.Load() != 0 || importer.pins.Load() != 1 {
		t.Fatal("late old-connection release reached new worker")
	}
	next.Release()
	waitSurfaceTest(t, func() bool { return second.source.freed.Load() == 1 })
	if importer.pins.Load() != 0 {
		t.Fatal("imported texture pin leaked")
	}
}

func TestSurfaceReplyValidation(t *testing.T) {
	for _, kind := range []string{"unsolicited", "pixels", "format", "lease", "geometry", "handle"} {
		t.Run(kind, func(t *testing.T) {
			r := VideoReply{Format: capture.FormatSurface, Width: 64, Height: 64, Surface: &VideoSurface{Lease: 1, Handle: 1, Width: 64, Height: 64}}
			want := true
			switch kind {
			case "unsolicited":
				want = false
			case "pixels":
				r.Data = []byte{1}
			case "format":
				r.Format = capture.FormatRaw
			case "lease":
				r.Surface.Lease = 0
			case "geometry":
				r.Surface.Width = 0
			case "handle":
				r.Surface.Handle = 0
			}
			if _, err := remoteVideoFrame(r, nil, 1, want); err == nil {
				t.Fatal(fmt.Sprintf("invalid %s snapshot accepted", kind))
			}
		})
	}
}
