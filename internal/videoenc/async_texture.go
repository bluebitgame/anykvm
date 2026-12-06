package videoenc

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/videotiming"
	"fmt"
	"sync"
)

type textureJob struct {
	handle   uintptr
	rotation int
	id       uint64
	force    bool
	qp       int
	release  func()
}

// texturePipeline bounds accepted work, including completed but unread output.
// The backend stays serialized on its own worker; capture may proceed concurrently.
type texturePipeline struct {
	Encoder
	mu            sync.Mutex
	jobs          chan textureJob
	done          chan struct{}
	packets       []*Packet
	pending       int
	closed        bool
	failure       error
	encode        func(uintptr, int, bool) (*framebuf.Buffer, bool, error)
	closeOnce     sync.Once
	submitNative  func(textureJob) (bool, error)
	receiveNative func(bool) (*Packet, error)
}

func newNativeTexturePipeline(base Encoder, submit func(textureJob) (bool, error), receive func(bool) (*Packet, error)) *texturePipeline {
	e := &texturePipeline{Encoder: base, jobs: make(chan textureJob, 2), done: make(chan struct{}), submitNative: submit, receiveNative: receive}
	go e.runNative()
	return e
}

func (e *texturePipeline) runNative() {
	defer close(e.done)
	var next *textureJob
	inflight := 0
	defer func() {
		if next != nil {
			next.release()
		}
	}()
	for {
		e.mu.Lock()
		stop := e.closed || e.failure != nil
		e.mu.Unlock()
		if stop {
			if next != nil {
				next.release()
				next = nil
			}
			for j := range e.jobs {
				j.release()
			}
			return
		}
		if next == nil {
			if inflight == 0 {
				j, ok := <-e.jobs
				if !ok {
					return
				}
				next = &j
			} else {
				select {
				case j, ok := <-e.jobs:
					if !ok {
						return
					}
					next = &j
				default:
				}
			}
		}
		if next != nil {
			accepted, err := e.submitNative(*next)
			if err != nil {
				e.mu.Lock()
				e.failure = err
				e.mu.Unlock()
				continue
			}
			if accepted {
				next.release()
				next = nil
				inflight++
			}
		}
		if inflight > 0 {
			p, err := e.receiveNative(next != nil || inflight == 2)
			if err != nil {
				e.mu.Lock()
				e.failure = err
				e.mu.Unlock()
				continue
			}
			if p != nil {
				inflight--
				e.mu.Lock()
				e.packets = append(e.packets, p)
				e.mu.Unlock()
			} else if next == nil && inflight < 2 {
				// Wait on SDK completion for at most 1 ms, then reconsider
				// newly queued input. No Sleep-based completion polling.
				p, err = e.receiveNative(true)
				if err != nil {
					e.mu.Lock()
					e.failure = err
					e.mu.Unlock()
					continue
				}
				if p != nil {
					inflight--
					e.mu.Lock()
					e.packets = append(e.packets, p)
					e.mu.Unlock()
				}
			}
		}
	}
}

func newTexturePipeline(base Encoder, encode func(uintptr, int, bool) (*framebuf.Buffer, bool, error)) *texturePipeline {
	e := &texturePipeline{Encoder: base, encode: encode, jobs: make(chan textureJob, 2), done: make(chan struct{})}
	go e.run()
	return e
}
func (e *texturePipeline) QSVMapStats() (int64, int64, int64) {
	if source, ok := e.Encoder.(interface{ QSVMapStats() (int64, int64, int64) }); ok {
		return source.QSVMapStats()
	}
	return 0, 0, 0
}
func (e *texturePipeline) CanSubmit() (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false, fmt.Errorf("texture pipeline closed")
	}
	return e.pending < 2 && e.failure == nil, e.failure
}
func (e *texturePipeline) Submit([]byte, int, int, string, uint64, bool) (bool, error) {
	return false, fmt.Errorf("asynchronous texture pipeline requires GPU input")
}
func (e *texturePipeline) SubmitD3D11Texture(handle uintptr, rotation int, id uint64, force bool, release func()) (bool, error) {
	return e.SubmitD3D11TextureControlled(handle, rotation, id, force, PictureControl{}, release)
}

func (e *texturePipeline) SubmitD3D11TextureControlled(handle uintptr, rotation int, id uint64, force bool, control PictureControl, release func()) (bool, error) {
	qp := -1
	if control.QPSet {
		validator, ok := e.Encoder.(interface {
			ValidatePictureControl(PictureControl) (int, error)
		})
		if !ok || e.submitNative == nil {
			return false, fmt.Errorf("per-picture QP is unavailable")
		}
		var err error
		qp, err = validator.ValidatePictureControl(control)
		if err != nil {
			return false, err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false, fmt.Errorf("texture pipeline closed")
	}
	if e.failure != nil {
		return false, e.failure
	}
	if e.pending == 2 {
		return false, nil
	}
	if handle == 0 || release == nil {
		return false, fmt.Errorf("invalid texture ownership")
	}
	e.pending++
	e.jobs <- textureJob{handle: handle, rotation: rotation, id: id, force: force, qp: qp, release: release}
	return true, nil
}
func (e *texturePipeline) run() {
	defer close(e.done)
	for j := range e.jobs {
		e.mu.Lock()
		skip := e.closed || e.failure != nil
		e.mu.Unlock()
		var b *framebuf.Buffer
		var err error
		var timing *videotiming.Native
		if !skip {
			var handled bool
			b, handled, err = e.encode(j.handle, j.rotation, j.force)
			if source, ok := e.Encoder.(interface{ LastNativeTiming() videotiming.Native }); ok {
				t := source.LastNativeTiming()
				timing = &t
			}
			if err == nil && !handled {
				err = fmt.Errorf("GPU texture input unavailable; CPU fallback disabled")
			}
		}
		j.release()
		e.mu.Lock()
		if err != nil {
			e.failure = err
		}
		if skip || err != nil || e.closed {
			if b != nil {
				b.Release()
			}
			e.pending--
		} else {
			p := &Packet{ID: j.id, Buffer: b, NativeTiming: timing}
			if b != nil {
				p.Data = b.Bytes()
			} else {
				p.Dropped = true
			}
			e.packets = append(e.packets, p)
		}
		e.mu.Unlock()
	}
}
func (e *texturePipeline) Receive() (*Packet, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.packets) == 0 {
		return nil, e.failure
	}
	p := e.packets[0]
	e.packets[0] = nil
	e.packets = e.packets[1:]
	e.pending--
	return p, nil
}
func (e *texturePipeline) Close() {
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		close(e.jobs)
		e.mu.Unlock()
		<-e.done
		e.mu.Lock()
		for _, p := range e.packets {
			p.Release()
		}
		e.packets = nil
		e.pending = 0
		e.mu.Unlock()
		e.Encoder.Close()
	})
}
