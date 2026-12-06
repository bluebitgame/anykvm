package capture

import "testing"

type readyAudioBackend struct{ ready chan struct{} }

func (d *readyAudioBackend) Open() error                   { return nil }
func (d *readyAudioBackend) Close() error                  { return nil }
func (d *readyAudioBackend) Capture() (*AudioFrame, error) { return nil, nil }
func (d *readyAudioBackend) AudioReady() <-chan struct{}   { return d.ready }
func TestFallbackAudioForwardsReadiness(t *testing.T) {
	backend := &readyAudioBackend{ready: make(chan struct{}, 1)}
	d := &fallbackAudioDevice{backends: []AudioDevice{backend}}
	if d.AudioReady() != nil {
		t.Fatal("unopened backend exposed readiness")
	}
	if err := d.Open(); err != nil {
		t.Fatal(err)
	}
	if d.AudioReady() != backend.ready {
		t.Fatal("selected backend notification was lost")
	}
}

type readyVideoBackend struct {
	Device
	ready chan struct{}
}

func (d *readyVideoBackend) CaptureReady() <-chan struct{} { return d.ready }

func TestSmartDeviceForwardsOnlyOutputReadiness(t *testing.T) {
	source := &readyVideoBackend{ready: make(chan struct{}, 1)}
	d := &smartDevice{dev: source}
	if d.CaptureReady() != source.ready {
		t.Fatal("active backend notification was lost")
	}
	// An asynchronous pipe encoder has input readiness, but no output notifier.
	// Keep its fallback rather than waiting only for the next source frame.
	d.dev = newPipeEncoderDevice(source, "h264", 30)
	if d.CaptureReady() != nil {
		t.Fatal("input-only readiness escaped the encoder")
	}
}
