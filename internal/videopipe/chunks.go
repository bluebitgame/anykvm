package videopipe

// ChunkSize bounds transport staging independently of picture size.
const ChunkSize = 32 << 10

// ChunkWriter emits a full chunk immediately, including from a single large
// Write. emit must consume or copy its borrowed bytes before returning. Flush
// emits a short final chunk; errors are sticky so encoders using WriteByte or
// historically infallible buffers cannot accidentally lose a transport error.
type ChunkWriter struct {
	buf  []byte
	emit func([]byte) error
	err  error
}

func NewChunkWriter(emit func([]byte) error) *ChunkWriter {
	return &ChunkWriter{buf: make([]byte, 0, ChunkSize), emit: emit}
}
func (w *ChunkWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 && w.err == nil {
		if len(w.buf) == 0 && len(p) >= ChunkSize {
			w.err = w.emit(p[:ChunkSize])
			p = p[ChunkSize:]
			written += ChunkSize
			continue
		}
		n := min(ChunkSize-len(w.buf), len(p))
		w.buf = append(w.buf, p[:n]...)
		p = p[n:]
		written += n
		if len(w.buf) == ChunkSize {
			w.Flush()
		}
	}
	return written, w.err
}
func (w *ChunkWriter) WriteByte(b byte) error { _, err := w.Write([]byte{b}); return err }
func (w *ChunkWriter) Flush() error {
	if w.err == nil && len(w.buf) > 0 {
		w.err = w.emit(w.buf)
		w.buf = w.buf[:0]
	}
	return w.err
}
func (w *ChunkWriter) Err() error { return w.err }
