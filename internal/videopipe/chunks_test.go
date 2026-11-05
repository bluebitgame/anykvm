package videopipe

import (
	"bytes"
	"errors"
	"testing"
)

func TestChunkWriterEmitsBeforeFinalFlush(t *testing.T) {
	var chunks [][]byte
	w := NewChunkWriter(func(p []byte) error {
		if len(p) > ChunkSize {
			t.Fatal("unbounded chunk")
		}
		chunks = append(chunks, bytes.Clone(p))
		return nil
	})
	data := bytes.Repeat([]byte{23}, ChunkSize*3+17)
	if n, err := w.Write(data); n != len(data) || err != nil {
		t.Fatal(n, err)
	}
	if len(chunks) != 3 {
		t.Fatal("full chunks waited for final flush", len(chunks))
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.Join(chunks, nil), data) {
		t.Fatal("chunk boundaries changed bytes")
	}
}
func TestChunkWriterStopsAfterFailure(t *testing.T) {
	failure := errors.New("socket failed")
	calls := 0
	w := NewChunkWriter(func([]byte) error { calls++; return failure })
	if _, err := w.Write(make([]byte, ChunkSize*4)); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	w.WriteByte(1)
	w.Flush()
	if calls != 1 || !errors.Is(w.Err(), failure) {
		t.Fatal("continued after error")
	}
}

func TestChunkWriterBorrowsFullChunks(t *testing.T) {
	data := make([]byte, ChunkSize*2+9)
	calls := 0
	w := NewChunkWriter(func(p []byte) error {
		if calls < 2 && &p[0] != &data[calls*ChunkSize] {
			t.Fatal("full payload chunk was copied")
		}
		calls++
		return nil
	})
	if n, err := w.Write(data); err != nil || n != len(data) {
		t.Fatal(n, err)
	}
	if err := w.Flush(); err != nil || calls != 3 {
		t.Fatal(calls, err)
	}
}
