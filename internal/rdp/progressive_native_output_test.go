package rdp

import (
	"bytes"
	"testing"
	"time"
)

type borrowedReadyFrame struct {
	released   bool
	afterFlush func() error
}

func (f *borrowedReadyFrame) Plan() (progressivePlannedFrame, error) {
	return progressivePlannedFrame{first: 3}, nil
}
func (f *borrowedReadyFrame) Stream(_ uint32, context bool, emit func([]byte, int, bool) error) (bool, error) {
	arena := bytes.Repeat([]byte{0x53}, 512)
	for _, p := range [][]byte{arena[:256], arena[256:]} {
		if err := emit(p, 0, false); err != nil {
			return context, err
		}
	}
	if err := emit(nil, 0, false); err != nil {
		return context, err
	}
	if err := f.afterFlush(); err != nil {
		return context, err
	}
	clear(arena)
	if err := emit(bytes.Repeat([]byte{0x71}, 256), 0, true); err != nil {
		return context, err
	}
	return true, nil
}
func (f *borrowedReadyFrame) Release() { f.released = true }

// Native packet arenas may be reused as soon as a ready batch is flushed.
// Small packets must be sent before that boundary, without waiting for the
// rest of the frame, and the final batch must retain its END_FRAME marker.
func TestNativeOutputFlushesBorrowedReadyBatch(t *testing.T) {
	c := channelTestClient()
	c.codec, c.sent, c.suspendAck = codecProgressive, 0, true
	conn := &graphicsRecordingConn{}
	c.conn = conn
	frame := &borrowedReadyFrame{}
	frame.afterFlush = func() error {
		if !bytes.Contains(conn.data.Bytes(), bytes.Repeat([]byte{0x53}, 256)) {
			t.Error("ready data was not sent before its arena was reused")
		}
		return nil
	}
	encoder := referenceProgressiveEncoder(progressiveEncoder{planner: &gpuProgressiveCodec{}})
	var flights progressiveFlights
	defer flights.close()
	writer, err := c.submitNativeOutput(encoder, &flights, frame, 64, 64, false, false, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := flights.reap(true); err != nil {
		t.Fatal(err)
	}
	if !frame.released || writer.started.IsZero() || writer.ended.IsZero() {
		t.Fatal("native frame did not finish and release")
	}
	if !bytes.Contains(conn.data.Bytes(), bytes.Repeat([]byte{0x71}, 256)) || !bytes.Contains(conn.data.Bytes(), gfxPDU(0xc, u32(writer.id))) {
		t.Fatal("final packet or END_FRAME was lost")
	}
}
