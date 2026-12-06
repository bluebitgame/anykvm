package rdp

import (
	"anykvm/internal/capture"
	"crypto/tls"
	"testing"
	"time"
)

func TestVideoEncodingApplyDoesNotBlockInputReader(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	h := &sourceRecordingHID{}
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "h264", HID: h, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}, OnVideoEncoding: func(p capture.VideoEncodingPolicy) (capture.VideoEncodingPolicy, error) {
		close(entered)
		<-release
		return p, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	dev, _ := NewSource("rdp://"+server.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
	source := dev.(*SourceClient)
	// Encoding control requires video; passthrough does not need a local decoder.
	source.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "h264"})
	defer source.Close()
	defer close(release)
	if err = source.SetVideoEncodingPolicy(capture.VideoEncodingPolicy{FPS: 30, Bitrate: 1100}); err != nil {
		t.Fatal(err)
	}
	if err = source.OpenWithFormat(64, 48, 30); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("video request not received")
	}
	if err = source.KeyDown(4); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		h.mu.Lock()
		keys := h.keys
		h.mu.Unlock()
		if keys > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("capture update blocked keyboard input")
		}
		time.Sleep(time.Millisecond)
	}
}
