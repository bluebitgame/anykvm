package rdp

import (
	"bytes"
	"fmt"
	"os"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

type presentationFrame struct {
	id        uint32
	timestamp uint32
}
type presentationConn struct {
	displayActivationConn
	client  *client
	frames  chan presentationFrame
	pending *presentationFrame
}

func (c *presentationConn) Write(p []byte) (int, error) {
	// The fixture frames are small, but a solid fill and END_FRAME can be
	// flushed separately. Use the timestamp from the matching START_FRAME.
	marker := []byte{0xb, 0, 0, 0, 16, 0, 0, 0}
	start := bytes.Index(p, marker)
	end := len(p) - 12
	if start >= 0 && len(p)-start >= 16 {
		if c.pending != nil {
			return 0, fmt.Errorf("frame %d has no END_FRAME", c.pending.id)
		}
		c.pending = &presentationFrame{id: le.Uint32(p[start+12:]), timestamp: le.Uint32(p[start+8:])}
	}
	if end >= 0 && le.Uint16(p[end:]) == 0xc && le.Uint32(p[end+4:]) == 12 {
		id := le.Uint32(p[end+8:])
		if c.pending == nil || c.pending.id != id {
			return 0, fmt.Errorf("END_FRAME %d has no matching START_FRAME", id)
		}
		if err := c.client.acknowledgeFrame(id, 0); err != nil {
			return 0, err
		}
		c.frames <- *c.pending
		c.pending = nil
	}
	return len(p), nil
}

func TestPresentationPTSOnRDPCodecWires(t *testing.T) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native-scalar")
	origin := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	for _, codec := range []displayCodec{codecHEVC420, codecAVC420, codecProgressive, codecPlanar, codecClear} {
		t.Run(codec.String(), func(t *testing.T) {
			c := channelTestClient()
			c.codec, c.sent = codec, 0
			c.frames = make(chan bridge.Frame, 4)
			conn := &presentationConn{client: c, frames: make(chan presentationFrame, 16)}
			c.conn = conn
			result := make(chan error, 1)
			go func() { result <- c.videoLoop() }()
			t.Cleanup(func() {
				close(c.done)
				if err := <-result; err != nil {
					t.Error(err)
				}
			})
			for i := 0; i < 3; i++ {
				f := bridge.Frame{Format: capture.FormatRaw, Width: 64, Height: 48, CaptureFPS: 60, CapturedAt: origin.Add(time.Duration(i) * time.Hour), PresentationPTS: 1000000 + int64(i)*16667, Data: make([]byte, 64*48*4)}
				for off := 0; off < len(f.Data); off += 4 {
					f.Data[off], f.Data[off+1], f.Data[off+2], f.Data[off+3] = byte(i*60), byte(i*60), byte(i*60), 255
				}
				if codec == codecAVC420 {
					f.Format = capture.FormatH264
					f.Data = []byte{0, 0, 0, 1, 0x67, 66, 0, 31, 0x80, 0, 0, 1, 0x68, 0xce, 0, 0, 1, 0x65, 0x80}
				}
				if codec == codecHEVC420 {
					data, err := os.ReadFile("../testdata/passthrough.hevc")
					if err != nil {
						t.Fatal(err)
					}
					f.Data = nil
					for nal := range annexNALs(data) {
						kind := nal[0] >> 1 & 63
						if kind == 33 {
							info, err := parseHEVCSPS(nal)
							if err != nil {
								t.Fatal(err)
							}
							f.Width, f.Height = info.Width, info.Height
						}
						if kind >= 32 && kind <= 34 || kind == 19 || kind == 20 {
							f.Data = join(f.Data, []byte{0, 0, 0, 1}, nal)
						}
					}
					f.Format = capture.FormatHEVC
				}
				c.frames <- f
				select {
				case frame := <-conn.frames:
					want := graphicsTimestamp(origin.Add(time.Duration(i) * time.Second / 60))
					if frame.timestamp != want {
						t.Fatalf("picture %d: wire timestamp=%#x, want source PTS %#x", i, frame.timestamp, want)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("source picture was not transmitted")
				}
			}
		})
	}
}

func TestProgressiveUpgradeTimestampRelativeToFIRST(t *testing.T) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native-scalar")
	first := time.Date(2026, 10, 27, 23, 59, 59, 980000000, time.UTC)
	started := time.Unix(100, 0)
	var clock graphicsRefinementClock
	if !clock.timestamp(started).IsZero() {
		t.Fatal("uninitialized FIRST clock")
	}
	clock.begin(first, started)
	for _, offset := range []time.Duration{0, 17 * time.Millisecond, 42 * time.Millisecond, 200 * time.Millisecond} {
		got := clock.timestamp(started.Add(offset))
		if !got.Equal(first.Add(offset)) {
			t.Fatalf("UPGRADE relative offset %s: %s", offset, got)
		}
	}
	next := first.Add(500 * time.Millisecond)
	clock.begin(next, started.Add(time.Second))
	if !clock.timestamp(started.Add(time.Second + 20*time.Millisecond)).Equal(next.Add(20 * time.Millisecond)) {
		t.Fatal("new FIRST did not reset refinement origin")
	}

	// Check an actual UPGRADE wire packet. Host time and source UTC deliberately
	// have unrelated epochs; UTC must come from FIRST plus monotonic elapsed.
	e := referenceProgressiveEncoder(progressiveEncoder{first: true, quantization: 6, refineBits: 2})
	defer e.close()
	pixels := progressivePixels(64, 64, "gradient")
	if _, err := e.encode(pixels, 64, 64, []bitmapRect{{0, 0, 64, 64}}, 1); err != nil {
		t.Fatal(err)
	}
	conn := &dvcRecordingConn{}
	c := channelTestClient()
	c.conn = conn
	c.refinementClock.begin(first, time.Now().Add(-50*time.Millisecond))
	if n, _, _, _, err := c.sendProgressiveRefinement(e, time.Now()); err != nil || n != 1 {
		t.Fatalf("UPGRADE: tiles=%d err=%v", n, err)
	}
	messages := recordedDVC(t, conn)
	marker := []byte{0xb, 0, 0, 0, 16, 0, 0, 0}
	off := bytes.Index(messages[0], marker)
	if off < 0 {
		t.Fatal("missing START_FRAME")
	}
	stamp := le.Uint32(messages[0][off+8:])
	minStamp := graphicsTimestamp(first.Add(50 * time.Millisecond))
	maxStamp := graphicsTimestamp(first.Add(500 * time.Millisecond))
	if stamp < minStamp || stamp > maxStamp {
		t.Fatalf("UPGRADE timestamp=%#x, expected FIRST+elapsed in [%#x,%#x]", stamp, minStamp, maxStamp)
	}
}

// A stalled worker may consume an old reference followed by a fresh IDR after
// native queue recovery. The elapsed capture gap must not be slept a second time.
func TestLiveCompressedRecoveryDoesNotReplayCaptureGap(t *testing.T) {
	c := channelTestClient()
	c.codec, c.sent = codecAVC420, 0
	c.frames = make(chan bridge.Frame, 4)
	conn := &presentationConn{client: c, frames: make(chan presentationFrame, 16)}
	c.conn = conn
	result := make(chan error, 1)
	go func() { result <- c.videoLoop() }()
	t.Cleanup(func() {
		close(c.done)
		if err := <-result; err != nil {
			t.Error(err)
		}
	})
	origin := time.Now().Add(-600 * time.Millisecond)
	for _, offset := range []time.Duration{0, 600 * time.Millisecond, 616 * time.Millisecond} {
		c.frames <- bridge.Frame{
			Format: capture.FormatH264, Width: 64, Height: 48, CaptureFPS: 60,
			CapturedAt: origin.Add(offset), PresentationPTS: 1000000 + offset.Microseconds(),
			Data: []byte{0, 0, 0, 1, 0x67, 66, 0, 31, 0x80, 0, 0, 1, 0x68, 0xce, 0, 0, 1, 0x65, 0x80},
		}
		deadline := 3 * time.Second // allow initial graphics activation
		if offset != 0 {
			deadline = 300 * time.Millisecond
		}
		select {
		case frame := <-conn.frames:
			if want := graphicsTimestamp(origin.Add(offset)); frame.timestamp != want {
				t.Fatalf("source PTS changed: got %#x want %#x", frame.timestamp, want)
			}
		case <-time.After(deadline):
			t.Fatalf("live frame at source offset %s waited for an already elapsed capture gap", offset)
		}
	}
}
