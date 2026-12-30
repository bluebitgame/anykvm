package desktopipc

import (
	"anykvm/internal/capture"
	"testing"
)

type streamWorkerDevice struct {
	virtualWorkerDevice
	profile *capture.VideoStreamOptions
	want    *capture.VideoStreamOptions
	t       *testing.T
}

func (d *streamWorkerDevice) SetVideoStreamOptions(o *capture.VideoStreamOptions) { d.profile = o }
func (d *streamWorkerDevice) OpenWithDesktopSize(_ *capture.DesktopSize, _, _, _ int) error {
	if (d.want == nil) != (d.profile == nil) || (d.want != nil && *d.want != *d.profile) {
		d.t.Fatal("worker opened before applying or clearing the negotiated profile")
	}
	return nil
}

func TestWorkerAppliesAndClearsStreamBeforeRetainedDesktopOpen(t *testing.T) {
	d := &streamWorkerDevice{t: t}
	w := &Worker{videos: make(map[uint64]*workerVideo), desktops: map[uint64]*workerDesktop{9: {device: d, modeConfigured: true}}}
	profile := capture.VideoStreamOptions{Codec: "h264", Width: 1680, Height: 1050, FPS: 30, Bitrate: 4000,
		H264Profile: "baseline", DisableLowLatencyRateControl: true}
	for i, stream := range []*capture.VideoStreamOptions{&profile, nil} {
		d.want = stream
		id := uint64(i + 1)
		if err := w.Video(VideoOptions{ID: id, DesktopID: 9, Source: "screen:virtual", Stream: stream}, &VideoReply{}); err != nil {
			t.Fatal(err)
		}
		var closed bool
		if err := w.CloseVideo(id, &closed); err != nil {
			t.Fatal(err)
		}
	}
}
