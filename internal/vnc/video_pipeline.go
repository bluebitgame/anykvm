package vnc

import (
	"anykvm/internal/videopipe"
	"anykvm/internal/videotiming"
	"io"
	"time"
)

type pixelWriter interface {
	io.Writer
	WriteByte(byte) error
}

func (c *client) waitFrameSend() bool {
	if c.frameSend == nil {
		return true
	}
	_, err := c.frameSend.Wait()
	if err != nil {
		c.logf("video write: %v", err)
		c.close()
		return false
	}
	return true
}

type updateWriter struct {
	c                *client
	chunks           *videopipe.ChunkWriter
	pipe             *io.PipeWriter
	timing           videotiming.Delivery
	started          time.Time
	locked, finished bool
}

func (c *client) newUpdateWriter(timing videotiming.Delivery) *updateWriter {
	w := &updateWriter{c: c, timing: timing}
	w.chunks = videopipe.NewChunkWriter(w.emit)
	return w
}
func (w *updateWriter) emit(p []byte) error {
	c := w.c
	if c.frameSend == nil {
		if !w.locked {
			c.writeMu.Lock()
			w.locked = true
			w.started = time.Now()
		}
		return c.writeVideoChunk(p)
	}
	if w.pipe == nil {
		if !c.waitFrameSend() {
			return io.ErrClosedPipe
		}
		reader, writer := io.Pipe()
		w.pipe = writer
		timing := w.timing
		c.frameSend.Start(func() (_ struct{}, result error) {
			defer func() { reader.CloseWithError(result) }()
			c.writeMu.Lock()
			defer c.writeMu.Unlock()
			buf := make([]byte, videopipe.ChunkSize)
			var started time.Time
			for {
				n, err := reader.Read(buf)
				if n > 0 {
					if started.IsZero() {
						started = time.Now()
					}
					if e := c.writeVideoChunk(buf[:n]); e != nil {
						return struct{}{}, e
					}
				}
				if err == io.EOF {
					timing.Sent("vnc", started)
					return struct{}{}, nil
				}
				if err != nil {
					return struct{}{}, err
				}
			}
		})
	}
	_, err := w.pipe.Write(p)
	return err
}
func (w *updateWriter) finish() bool {
	if err := w.chunks.Flush(); err != nil {
		w.c.logf("video stream: %v", err)
		w.c.close()
		return false
	}
	if w.pipe != nil {
		w.pipe.Close()
	}
	if w.locked {
		w.timing.Sent("vnc", w.started)
		w.c.writeMu.Unlock()
		w.locked = false
	}
	w.finished = true
	return true
}
func (w *updateWriter) abort() {
	if w.finished {
		return
	}
	if w.pipe != nil {
		w.pipe.CloseWithError(io.ErrClosedPipe)
	}
	if w.locked {
		w.c.writeMu.Unlock()
		w.locked = false
	}
}

// The update writer holds writeMu for the complete RFB message, across chunks,
// so control/audio bytes cannot appear inside a declared rectangle payload.
func (c *client) writeVideoChunk(p []byte) error {
	if err := c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	for len(p) > 0 {
		n, err := c.conn.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
