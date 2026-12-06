package spice

import "testing"

func TestPlaybackPublishesGapWithUnchangedInputEpoch(t *testing.T) {
	s := &fakeSession{audioActive: true}
	d := &Device{session: s, generation: 1}
	a := d.AudioDevice()
	if err := a.Open(); err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	firstPacket := packet(100, 100, 200, 200)
	nextPacket := packet(300, 300, 400, 400)
	nextPacket.sample = 100
	continuous := packet(500, 500)
	continuous.sample = 102
	s.audioQueue = []audioPacket{firstPacket, nextPacket, continuous}
	first, err := a.Capture()
	if err != nil || first == nil {
		t.Fatal(err)
	}
	gap, err := a.Capture()
	if err != nil || gap == nil {
		t.Fatal(err)
	}
	if gap.Epoch == first.Epoch || !gap.Discontinuity || gap.Timestamp != 100*1000000/48000 {
		t.Fatal("same input epoch concealed dropped samples", first, gap)
	}
	last, err := a.Capture()
	if err != nil || last == nil {
		t.Fatal(err)
	}
	if last.Epoch != gap.Epoch || last.Discontinuity {
		t.Fatal("continuous samples reset playback again")
	}
}
