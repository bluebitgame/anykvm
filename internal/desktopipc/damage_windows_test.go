package desktopipc

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"
	"image"
	"testing"
)

type damageWorkerDevice struct {
	capture.Device
	enabled bool
}

func (d *damageWorkerDevice) SetDesktopDamage(v bool) { d.enabled = v }
func (d *damageWorkerDevice) Capture() (*capture.Frame, error) {
	metadata := &jpegcodec.DesktopDamage{Stream: 7, Previous: 1, Sequence: 2, SourceWidth: 1, SourceHeight: 1, Valid: true, Rects: []image.Rectangle{image.Rect(0, 0, 1, 1)}}
	if !d.enabled {
		metadata = nil
	}
	pixels := []byte{1, 2, 3, 255}
	buffer := framebuf.New(pixels, func() {
		if metadata != nil {
			metadata.Rects[0] = image.Rectangle{}
		}
	})
	return &capture.Frame{Data: pixels, Buffer: buffer, Damage: metadata, Width: 1, Height: 1, Format: capture.FormatRaw}, nil
}
func TestDesktopWorkerDamageBeforeLeaseRelease(t *testing.T) {
	d := &damageWorkerDevice{}
	w := &Worker{videos: map[uint64]*workerVideo{1: {device: d}}}
	var reply VideoReply
	if err := w.Video(VideoOptions{ID: 1, Source: "screen:0", DesktopDamage: true}, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Damage == nil || reply.Damage.Rects[0] != image.Rect(0, 0, 1, 1) {
		t.Fatal("worker lost metadata on release")
	}
	if err := w.Video(VideoOptions{ID: 1, Source: "screen:0"}, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Damage != nil {
		t.Fatal("worker did not update damage configuration")
	}
}
