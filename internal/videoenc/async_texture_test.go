package videoenc

import (
	"anykvm/internal/framebuf"
	"sync/atomic"
	"testing"
	"time"
)

type pipelineBase struct{ closed bool }

func (e *pipelineBase) Name() string                        { return "fixture" }
func (e *pipelineBase) Close()                              { e.closed = true }
func (e *pipelineBase) Encode([]byte, bool) ([]byte, error) { panic("unexpected synchronous input") }

func TestTexturePipelineBackpressureAndOwnership(t *testing.T) {
	base := &pipelineBase{}
	gate := make(chan struct{})
	var released atomic.Int32
	e := newTexturePipeline(base, func(h uintptr, r int, force bool) (*framebuf.Buffer, bool, error) {
		<-gate
		if force != (h == 2) {
			t.Errorf("keyframe association lost")
		}
		return framebuf.New([]byte{byte(h)}, nil), true, nil
	})
	defer e.Close()
	for i := 1; i <= 2; i++ {
		if ok, err := e.SubmitD3D11Texture(uintptr(i), 0, uint64(i), i == 2, func() { released.Add(1) }); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if ok, err := e.SubmitD3D11Texture(3, 0, 3, false, func() { t.Error("rejected ownership released") }); ok || err != nil {
		t.Fatal(ok, err)
	}
	if p, err := e.Receive(); p != nil || err != nil {
		t.Fatal(p, err)
	}
	close(gate)
	for id := uint64(1); id <= 2; id++ {
		deadline := time.Now().Add(time.Second)
		for {
			p, err := e.Receive()
			if err != nil {
				t.Fatal(err)
			}
			if p != nil {
				if p.ID != id || p.Data[0] != byte(id) {
					t.Fatal("completion mismatch")
				}
				p.Release()
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("completion timed out")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if released.Load() != 2 {
		t.Fatal("input lifetime leak")
	}
	e.Close()
	e.Close()
	if !base.closed {
		t.Fatal("backend not closed")
	}
}

func TestTexturePipelineCloseWaitsForInput(t *testing.T) {
	entered, gate := make(chan struct{}), make(chan struct{})
	var released atomic.Int32
	e := newTexturePipeline(&pipelineBase{}, func(uintptr, int, bool) (*framebuf.Buffer, bool, error) {
		close(entered)
		<-gate
		return framebuf.New([]byte{1}, nil), true, nil
	})
	e.SubmitD3D11Texture(1, 0, 1, false, func() { released.Add(1) })
	<-entered
	done := make(chan struct{})
	go func() { e.Close(); close(done) }()
	select {
	case <-done:
		t.Fatal("closed while input in use")
	case <-time.After(10 * time.Millisecond):
	}
	if released.Load() != 0 {
		t.Fatal("premature release")
	}
	close(gate)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close stalled")
	}
	if released.Load() != 1 {
		t.Fatal("input not released")
	}
}

func TestNativeTexturePipelineSubmitsBeforeCompletion(t *testing.T) {
	var ids []uint64
	var released atomic.Int32
	completed := 0
	e := newNativeTexturePipeline(&pipelineBase{}, func(j textureJob) (bool, error) {
		if j.force != (j.id == 2) {
			t.Error("IDR association lost")
		}
		ids = append(ids, j.id)
		return true, nil
	}, func(wait bool) (*Packet, error) {
		if len(ids) < 2 {
			return nil, nil
		}
		if completed == 2 {
			return nil, nil
		}
		id := ids[completed]
		completed++
		return &Packet{ID: id, Data: []byte{byte(id)}}, nil
	})
	defer e.Close()
	for id := uint64(1); id <= 2; id++ {
		if ok, err := e.SubmitD3D11Texture(uintptr(id), 0, id, id == 2, func() { released.Add(1) }); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for id := uint64(1); id <= 2; {
		p, err := e.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if p != nil {
			if p.ID != id {
				t.Fatal("out of order")
			}
			id++
			p.Release()
			continue
		}
		if time.Now().After(deadline) {
			t.Fatal("pipeline waited for first completion before second submission")
		}
		time.Sleep(time.Millisecond)
	}
	if released.Load() != 2 {
		t.Fatal("GPU input ownership leak")
	}
}
