package desktopipc

import (
	"anykvm/internal/capture"
	"testing"
	"time"
)

type timingAudioDevice struct {
	capture.AudioDevice
	frames []capture.AudioFrame
}

func (d *timingAudioDevice) Capture() (*capture.AudioFrame, error) {
	if len(d.frames) == 0 {
		return nil, nil
	}
	f := d.frames[0]
	d.frames = d.frames[1:]
	return &f, nil
}
func (d *timingAudioDevice) Close() error { return nil }

func TestAudioTimingAndDiscontinuitySurviveWorkerRPC(t *testing.T) {
	b, err := NewBroker()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a := b.Audio("wasapi")
	if err := a.Open(); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	acquired := time.Now().Add(-500 * time.Millisecond).Round(0)
	frame := func(epoch uint64, gap bool) capture.AudioFrame {
		return capture.AudioFrame{PCM: []byte{1, 2, 3, 4}, SampleRate: 48000, Channels: 2,
			CapturedAt: acquired, Timestamp: 12345, Epoch: epoch, Discontinuity: gap}
	}
	connect := func(frames ...capture.AudioFrame) {
		t.Helper()
		w := &Worker{audios: map[uint64]*workerAudio{a.request.ID: {device: &timingAudioDevice{frames: frames}}}}
		stop := make(chan struct{})
		t.Cleanup(func() { close(stop) })
		env := b.Environment()
		b.mu.Lock()
		generation := b.generation
		b.mu.Unlock()
		go func() { _ = Serve(env[AddressEnv], env[TokenEnv], w, stop) }()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			b.mu.Lock()
			ready := b.generation > generation
			b.mu.Unlock()
			if ready {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("audio worker did not connect")
	}
	read := func() *capture.AudioFrame {
		t.Helper()
		f, err := a.Capture()
		if err != nil || f == nil {
			t.Fatal("audio frame missing", err)
		}
		if !f.CapturedAt.Equal(acquired) || f.Timestamp != 12345 || len(f.PCM) != 4 || f.SampleRate != 48000 || f.Channels != 2 {
			t.Fatal("audio metadata lost across RPC", f)
		}
		return f
	}
	connect(frame(10, false), frame(11, true), frame(11, false), frame(11, true))
	first, gap, continuous, explicit := read(), read(), read(), read()
	if first.Epoch == gap.Epoch || !gap.Discontinuity || continuous.Epoch != gap.Epoch || continuous.Discontinuity {
		t.Fatal("source gap was lost or repeated")
	}
	if explicit.Epoch == continuous.Epoch || !explicit.Discontinuity {
		t.Fatal("explicit gap with stable source epoch lost")
	}
	connect(frame(11, false))
	replacement := read()
	if replacement.Epoch == explicit.Epoch || !replacement.Discontinuity {
		t.Fatal("worker replacement concealed gap")
	}
}
