package bridge

import (
	"testing"

	"anykvm/internal/capture"
)

type relayCapture struct {
	blockingCapture
	options *capture.RDPGFXOptions
	desktop capture.RDPDesktopRequest
}

func (d *relayCapture) SetRDPGFXPassthrough(options *capture.RDPGFXOptions) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options = options
}
func (d *relayCapture) SetRDPDesktop(request capture.RDPDesktopRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.desktop = request
	return nil
}

type relayFrameServer struct {
	takeoverServer
	options capture.RDPGFXOptions
}

func (s *relayFrameServer) SourceGraphicsOptions() *capture.RDPGFXOptions { return &s.options }

func TestRDPSourceRelayNegotiationAndDesktopStayIsolated(t *testing.T) {
	dev := &relayCapture{}
	b := NewBridge([]*MachineSession{{Capture: dev, CapW: 1920, CapH: 1080}}, "alt", 30, 0, 0)
	options := capture.RDPGFXOptions{Version: 0x80105, Flags: 0x10, Codecs: []uint16{0xb},
		Desktop: capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 1280, Height: 720, ScalePercent: 150}}}
	rdp := &relayFrameServer{options: options}
	rdp.close = b.OnClientDisconnected
	web, viewer := &takeoverServer{}, &takeoverServer{}
	b.SetRDP(rdp)
	b.SetWS(web, nil)
	b.SetViewer(viewer, nil)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err := b.TryStartRDPWithDesktop("h264", options.Desktop.Size); err != nil {
		t.Fatal(err)
	}
	dev.waitForRead(t)
	dev.mu.Lock()
	configured, opens := dev.options, dev.opens
	dev.mu.Unlock()
	if configured == nil || len(configured.Codecs) != 1 || configured.Codecs[0] != 0xb {
		t.Fatal("source did not receive the listener/client codec intersection")
	}
	request := capture.DesktopSize{Width: 800, Height: 600, ScalePercent: 200}
	rdp.options.Desktop = capture.RDPDesktopRequest{Size: request, Layout: []byte("original layout")}
	if err := b.ResizeRDPDesktopWithOptions(request); err != nil {
		t.Fatal(err)
	}
	dev.mu.Lock()
	if dev.opens != opens || dev.desktop.Size != request || string(dev.desktop.Layout) != "original layout" {
		t.Error("remote display was reopened or its original request was modified")
	}
	dev.mu.Unlock()
	b.pushFrame(Frame{Format: capture.FormatRDPGFX, RDPStreamID: 9, Width: 800, Height: 600, Data: []byte{1}}, nil)
	if len(rdp.frames) != 1 || len(web.frames) != 0 || len(viewer.frames) != 0 {
		t.Fatal("RDP graphics reached an incompatible consumer")
	}
	b.ClaimWS()
	b.OnClientConnected()
	dev.waitForRead(t)
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if dev.options != nil {
		t.Fatal("Web capture retained RDP graphics passthrough")
	}
}

func TestGameStreamRequestsUpstreamRDPDesktopSize(t *testing.T) {
	dev := &relayCapture{}
	b := NewBridge([]*MachineSession{{Capture: dev, CapW: 1920, CapH: 1080}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err := b.StartGameStream(0, capture.VideoStreamOptions{Width: 1280, Height: 720, FPS: 30}); err != nil {
		t.Fatal(err)
	}
	dev.waitForRead(t)
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if dev.openW != 1280 || dev.openH != 720 || dev.options != nil {
		t.Fatalf("opened upstream at %dx%d, relay options=%v", dev.openW, dev.openH, dev.options)
	}
}
