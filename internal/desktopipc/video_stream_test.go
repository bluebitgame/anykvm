package desktopipc

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"testing"
	"time"
)

type StreamTestWorker struct {
	TestDesktop
	Requests chan VideoOptions
}

func (w *StreamTestWorker) Video(o VideoOptions, r *VideoReply) error {
	select {
	case w.Requests <- o:
	default:
	}
	return nil
}

func TestGameStreamBridgeForwardsWorkerEncodingProfile(t *testing.T) {
	broker, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	worker := &StreamTestWorker{Requests: make(chan VideoOptions, 16)}
	stop := make(chan struct{})
	defer close(stop)
	env := broker.Environment()
	go func() { _ = Serve(env[AddressEnv], env[TokenEnv], worker, stop) }()
	d := broker.Device("screen:0")
	b := bridge.NewBridge([]*bridge.MachineSession{{Capture: d}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	profile := capture.VideoStreamOptions{Codec: "h264", Width: 1680, Height: 1050, FPS: 30, Bitrate: 4000,
		H264Profile: "baseline", DisableLowLatencyRateControl: true}
	if err := b.StartGameStream(0, profile); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-worker.Requests:
		if o.Decode || o.Codec != "h264" || o.Stream == nil || *o.Stream != profile {
			t.Fatalf("GameStream requested pixels or lost encoder settings: %+v", o)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("GameStream did not request worker capture")
	}
	// The next protocol must clear negotiated GameStream settings even though
	// it reuses the same service-side desktop Device.
	b.StopGameStream()
	b.ClaimWS()
	b.OnClientConnected()
	defer b.OnClientDisconnected()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case o := <-worker.Requests:
			if o.Stream == nil {
				return
			}
		case <-deadline:
			t.Fatal("GameStream profile leaked into Web capture")
		}
	}
}

func TestStreamProfileOwnsCallerValues(t *testing.T) {
	d := (&Broker{}).Device("screen:0")
	profile := capture.VideoStreamOptions{Codec: "h264", Bitrate: 4000}
	d.SetVideoStreamOptions(&profile)
	profile.Bitrate = 1
	if d.options.Stream.Bitrate != 4000 {
		t.Fatal("caller mutation changed the worker request")
	}
	d.SetVideoStreamOptions(nil)
	if d.options.Stream != nil {
		t.Fatal("profile reset failed")
	}
}

func TestWebVNCVideoConfigurationReachesDesktopWorker(t *testing.T) {
	for _, protocol := range []string{"web", "vnc"} {
		t.Run(protocol, func(t *testing.T) {
			broker, err := NewBroker()
			if err != nil {
				t.Fatal(err)
			}
			defer broker.Close()
			worker := &StreamTestWorker{Requests: make(chan VideoOptions, 16)}
			stop := make(chan struct{})
			defer close(stop)
			env := broker.Environment()
			go func() { _ = Serve(env[AddressEnv], env[TokenEnv], worker, stop) }()
			b := bridge.NewBridge([]*bridge.MachineSession{{Capture: broker.Device("screen:0")}}, "alt", 30, 0, 0)
			b.SetWebBitrate(4000)
			b.SetVNCBitrate(6000)
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			want := 4000
			if protocol == "web" {
				if err := b.StartWeb(0); err != nil {
					t.Fatal(err)
				}
			} else {
				b.ClaimVNC()
				b.SetPixelNeed(false) // H.264 negotiation needs no bitmap pixels.
				want = 6000
			}
			b.SetVideoWantsH264(true)
			b.OnClientConnected()
			defer b.OnClientDisconnected()
			select {
			case o := <-worker.Requests:
				if o.Codec != "h264" || o.Decode || o.Bitrate != want || o.Stream != nil || o.RDPAVC420 {
					t.Fatalf("%s lost native encoder configuration across RPC: %+v", protocol, o)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("native desktop configuration did not reach worker")
			}
		})
	}
}
