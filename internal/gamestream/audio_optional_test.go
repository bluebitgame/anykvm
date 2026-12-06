package gamestream

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"anykvm/internal/capture"
)

type optionalAudioEncoder struct {
	frames chan []byte
	closed bool
}

func (e *optionalAudioEncoder) Encode(p []byte) ([]byte, error) {
	e.frames <- append([]byte(nil), p...)
	return nil, nil
}
func (e *optionalAudioEncoder) Close() { e.closed = true }

func TestConfiguredAudioCreatesEncoderOnlyForCompletePCM(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x := &streamSession{server: &Server{cfg: Config{MachineAudio: []bool{true}}}, ctx: ctx, audio: make(chan capture.AudioFrame, 4)}
	x.options.AudioDuration = 5
	enc := &optionalAudioEncoder{frames: make(chan []byte, 8)}
	created := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- x.nativeAudioLoop(func() (nativeOpusEncoder, error) {
			created <- struct{}{}
			return enc, nil
		})
	}()
	select {
	case <-created:
		t.Fatal("configured audio created an encoder without PCM")
	case <-time.After(20 * time.Millisecond):
	}
	pcm := bytes.Repeat([]byte{1, 2, 3, 4}, 240)
	x.audio <- capture.AudioFrame{PCM: pcm[:400]}
	select {
	case <-enc.frames:
		t.Fatal("encoded an incomplete PCM packet")
	case <-time.After(40 * time.Millisecond):
	}
	x.audio <- capture.AudioFrame{PCM: pcm[400:]}
	select {
	case got := <-enc.frames:
		if !bytes.Equal(got, pcm) {
			t.Fatal("PCM was padded or lost")
		}
	case <-time.After(time.Second):
		t.Fatal("did not encode PCM")
	}
	select {
	case <-enc.frames:
		t.Fatal("encoded synthetic silence after input stopped")
	case <-time.After(40 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("audio loop did not stop")
	}
	if !enc.closed {
		t.Fatal("encoder not closed")
	}
}

func TestAudioEncoderFailurePreservesSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x := &streamSession{server: &Server{cfg: Config{MachineAudio: []bool{true}}}, ctx: ctx, audio: make(chan capture.AudioFrame, 1)}
	x.options.AudioDuration = 5
	x.audio <- capture.AudioFrame{PCM: make([]byte, 960)}
	failure := errors.New("encoder unavailable")
	err := x.nativeAudioLoop(func() (nativeOpusEncoder, error) { return nil, failure })
	if !errors.Is(err, failure) {
		t.Fatalf("got %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("audio failure canceled video session")
	}
}

func TestUnconfiguredAudioDoesNotCreateEncoder(t *testing.T) {
	for _, enabled := range [][]bool{nil, {false}} {
		x := &streamSession{server: &Server{cfg: Config{MachineAudio: enabled}}}
		err := x.nativeAudioLoop(func() (nativeOpusEncoder, error) {
			t.Fatal("unconfigured audio created encoder")
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAudioLoopPreservesNetworkBurst(t *testing.T) {
	for _, rate := range []int{44100, 48000} {
		testAudioBurst(t, rate)
	}
}
func testAudioBurst(t *testing.T, rate int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	x := &streamSession{server: &Server{cfg: Config{MachineAudio: []bool{true}}}, ctx: ctx, audio: make(chan capture.AudioFrame, 4)}
	x.options.AudioDuration = 5
	enc := &optionalAudioEncoder{frames: make(chan []byte, 128)}
	done := make(chan error, 1)
	go func() { done <- x.nativeAudioLoop(func() (nativeOpusEncoder, error) { return enc, nil }) }()
	defer func() { cancel(); <-done }()
	pcm := make([]byte, 32768*3)
	for i := range pcm {
		pcm[i] = byte(i * 13)
	}
	for off := 0; off < len(pcm); off += 32768 {
		x.audio <- capture.AudioFrame{PCM: pcm[off : off+32768], SampleRate: rate, Channels: 2, Bursty: true}
	}
	var converter stereo44100Converter
	want := pcm
	if rate == 44100 {
		want = converter.appendPCM(nil, pcm)
	}
	timeout := time.After(3 * time.Second)
	for len(want) >= 960 {
		select {
		case frame := <-enc.frames:
			if !bytes.Equal(frame, want[:960]) {
				t.Fatal("burst lost or reordered PCM")
			}
			want = want[960:]
		case <-timeout:
			t.Fatal("failed to drain complete burst")
		}
	}
}
