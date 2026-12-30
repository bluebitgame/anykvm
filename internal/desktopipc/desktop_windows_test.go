package desktopipc

import (
	"anykvm/internal/capture"
	"errors"
	"testing"
)

type virtualWorkerDevice struct {
	capture.Device
	sizes                        []capture.DesktopSize
	closes, restores, topologies int
	restoreErr                   error
}

type virtualInputMethods interface {
	KeyDown(uint8) error
	KeyRelease(uint8) error
	KeyUp() error
	MouseMove(int, int) error
	MouseMoveRel(int, int) error
	MouseButton(int, bool) error
	MouseWheel(int) error
}
type virtualWorkerInput struct {
	virtualInputMethods
	display    uint32
	selections int
}

func (i *virtualWorkerInput) SetDisplayID(id uint32) { i.display = id; i.selections++ }

func (*virtualWorkerDevice) SetDecodeImage(bool) {}
func (*virtualWorkerDevice) SetJPEGQuality(int)  {}
func (d *virtualWorkerDevice) OpenWithDesktopSize(size *capture.DesktopSize, _, _, _ int) error {
	d.sizes = append(d.sizes, *size)
	return nil
}
func (*virtualWorkerDevice) Capture() (*capture.Frame, error) { return nil, nil }
func (d *virtualWorkerDevice) Close() error                   { d.closes++; return nil }
func (*virtualWorkerDevice) DesktopDisplayID() uint32         { return 7 }
func (*virtualWorkerDevice) SetDesktopSize(size capture.DesktopSize) (capture.DesktopSize, error) {
	return size, nil
}
func (d *virtualWorkerDevice) RestoreDesktopSize() error     { d.restores++; return d.restoreErr }
func (d *virtualWorkerDevice) RestoreDesktopTopology() error { d.topologies++; return nil }

func TestVirtualWorkerRetainsDesktopAcrossVideoRestart(t *testing.T) {
	d := &virtualWorkerDevice{}
	input := &virtualWorkerInput{}
	w := &Worker{videos: make(map[uint64]*workerVideo), desktops: map[uint64]*workerDesktop{9: {device: d, modeConfigured: true}}, input: input}
	for i, size := range []capture.DesktopSize{{Width: 1532, Height: 1007}, {Width: 1280, Height: 720}} {
		var reply VideoReply
		id := uint64(i + 1)
		if err := w.Video(VideoOptions{ID: id, DesktopID: 9, Source: "screen:virtual", Scale: 1, Desktop: &size}, &reply); err != nil {
			t.Fatal(err)
		}
		if input.display != 7 {
			t.Fatal("input did not select the virtual display")
		}
		if input.selections != i+1 {
			t.Fatal("same-ID desktop resize did not refresh input geometry")
		}
		var closed bool
		if err := w.CloseVideo(id, &closed); err != nil {
			t.Fatal(err)
		}
		if d.restores != 0 || w.desktops[9] == nil || w.desktops[9].device != d {
			t.Fatal("codec close released desktop snapshot")
		}
	}
	if len(d.sizes) != 2 || d.sizes[0].Height != 1007 || d.sizes[1].Width != 1280 {
		t.Fatalf("client mode lost: %+v", d.sizes)
	}
	var restored bool
	if err := w.RestoreDesktop(DesktopRequest{ID: 9}, &restored); err != nil || d.topologies != 1 {
		t.Fatal("early topology restoration failed", err)
	}
	d.restoreErr = errors.New("retry restoration")
	if err := w.RestoreDesktop(DesktopRequest{ID: 9, Release: true}, &restored); err == nil || w.desktops[9] == nil || w.desktops[9].device != d {
		t.Fatal("failed restoration discarded snapshot")
	}
	d.restoreErr = nil
	if err := w.RestoreDesktop(DesktopRequest{ID: 9, Release: true}, &restored); err != nil || w.desktops[9] != nil {
		t.Fatal("disconnect did not release desktop", err)
	}
	if input.display != 0 {
		t.Fatal("input retained a removed display")
	}
}

func TestVirtualOddDesktopRejectsVideoCodecBeforeOpening(t *testing.T) {
	d := (&Broker{}).Device("screen:virtual")
	d.SetVideoCodec("h264")
	size := capture.DesktopSize{Width: 1532, Height: 1007}
	if err := d.OpenWithDesktopSize(&size, 1532, 1007, 30); err == nil || d.stop != nil {
		t.Fatal("odd AVC desktop committed before codec fallback")
	}
	d.SetVideoCodec("progressive")
	if err := d.OpenWithDesktopSize(&size, 1532, 1007, 30); err != nil {
		t.Fatal(err)
	}
	if d.options.Desktop.Height != 1007 {
		t.Fatal("desktop height rounded")
	}
}

type autoWorkerDevice struct {
	virtualWorkerDevice
	headless    bool
	virtual     bool
	displayName string
	modes       []string
	opens       int
}

func (d *autoWorkerDevice) SelectDesktop() error {
	d.virtual = d.headless
	if d.virtual {
		d.displayName = ""
	} else {
		d.displayName = `\\.\DISPLAY2`
	}
	return nil
}
func (d *autoWorkerDevice) IsVirtualDesktop() bool      { return d.virtual }
func (d *autoWorkerDevice) SelectedDisplayName() string { return d.displayName }
func (d *autoWorkerDevice) SetCaptureMode(m string) error {
	d.modes = append(d.modes, m)
	return nil
}
func (d *autoWorkerDevice) OpenWithFormat(_, _, _ int) error {
	d.opens++
	return nil
}

func TestAutoScreenWorkerSelectionAndModeConfiguration(t *testing.T) {
	dev := &autoWorkerDevice{headless: false}
	input := &virtualWorkerInput{}
	w := &Worker{
		videos:   make(map[uint64]*workerVideo),
		desktops: map[uint64]*workerDesktop{11: {device: dev}},
		input:    input,
	}
	var sel SelectDesktopReply
	if err := w.SelectDesktop(SelectDesktopRequest{ID: 11, Source: "screen"}, &sel); err != nil {
		t.Fatal(err)
	}
	if sel.Virtual || sel.Display != `\\.\DISPLAY2` {
		t.Fatalf("unexpected physical select reply: %+v", sel)
	}
	var reply VideoReply
	if err := w.Video(VideoOptions{ID: 1, DesktopID: 11, Source: "screen", Mode: "0.5", Scale: 1}, &reply); err != nil {
		t.Fatal(err)
	}
	if len(dev.modes) != 1 || dev.modes[0] != "0.5" || dev.opens != 1 || input.display != 0 {
		t.Fatalf("physical auto open mismatch: modes=%v opens=%d input=%d", dev.modes, dev.opens, input.display)
	}
	var released bool
	if err := w.RestoreDesktop(DesktopRequest{ID: 11, Release: true}, &released); err != nil || w.desktops[11] != nil {
		t.Fatalf("physical auto release failed: err=%v entry=%v", err, w.desktops[11])
	}

	dev = &autoWorkerDevice{headless: true}
	w.desktops[12] = &workerDesktop{device: dev}
	sel = SelectDesktopReply{}
	if err := w.SelectDesktop(SelectDesktopRequest{ID: 12, Source: "screen"}, &sel); err != nil {
		t.Fatal(err)
	}
	if !sel.Virtual || sel.Display != "" {
		t.Fatalf("unexpected virtual select reply: %+v", sel)
	}
	size := capture.DesktopSize{Width: 1920, Height: 1080}
	if err := w.Video(VideoOptions{ID: 2, DesktopID: 12, Source: "screen", Backend: "dxgi", Scale: 1, Desktop: &size}, &reply); err != nil {
		t.Fatal(err)
	}
	if len(dev.sizes) != 1 || dev.sizes[0] != size || reply.DesktopDisplayID != 7 || input.display != 7 {
		t.Fatalf("virtual auto open mismatch: sizes=%+v replyID=%d input=%d", dev.sizes, reply.DesktopDisplayID, input.display)
	}
}
