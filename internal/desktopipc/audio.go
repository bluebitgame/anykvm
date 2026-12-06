package desktopipc

import (
	"anykvm/internal/capture"
	"net"
	"net/rpc"
	"sync"
	"time"
)

type AudioRequest struct {
	ID     uint64
	Source string
}
type AudioReply struct {
	PCM                  []byte
	SampleRate, Channels int
	CapturedAt           time.Time
	Timestamp            int64
	Epoch                uint64
	Discontinuity        bool
}
type Audio struct {
	broker                                     *Broker
	mu                                         sync.Mutex
	request                                    AudioRequest
	stop                                       chan struct{}
	workerGeneration, sourceEpoch, outputEpoch uint64
}

func (b *Broker) Audio(source string) *Audio {
	return &Audio{broker: b, request: AudioRequest{Source: source}}
}
func (d *Device) AudioDevice() capture.AudioDevice { return d.broker.Audio("wasapi") }
func (a *Audio) Open() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		close(a.stop)
	}
	a.stop = make(chan struct{})
	a.request.ID = deviceIDs.Add(1)
	a.workerGeneration = 0
	return nil
}
func (a *Audio) Close() error {
	a.mu.Lock()
	if a.stop != nil {
		close(a.stop)
		a.stop = nil
	}
	id := a.request.ID
	a.mu.Unlock()
	go func() { var r bool; _ = a.broker.call("CloseAudio", id, &r) }()
	return nil
}
func (a *Audio) Capture() (*capture.AudioFrame, error) {
	a.mu.Lock()
	q, stop := a.request, a.stop
	a.mu.Unlock()
	if stop == nil {
		return nil, net.ErrClosed
	}
	for {
		c, g, err := a.broker.current(stop)
		if err != nil {
			return nil, err
		}
		var r AudioReply
		select {
		case <-stop:
			return nil, net.ErrClosed
		case result := <-c.Go("Desktop.Audio", q, &r, make(chan *rpc.Call, 1)).Done:
			if result.Error == nil {
				if len(r.PCM) == 0 {
					return nil, nil
				}
				a.mu.Lock()
				if a.stop != stop {
					a.mu.Unlock()
					return nil, net.ErrClosed
				}
				gap := r.Discontinuity || a.outputEpoch == 0 || a.workerGeneration != g || a.sourceEpoch != r.Epoch
				if gap {
					a.outputEpoch++
				}
				a.workerGeneration, a.sourceEpoch = g, r.Epoch
				epoch := a.outputEpoch
				a.mu.Unlock()
				return &capture.AudioFrame{PCM: r.PCM, SampleRate: r.SampleRate, Channels: r.Channels,
					CapturedAt: r.CapturedAt, Timestamp: r.Timestamp, Epoch: epoch, Discontinuity: gap}, nil
			}
			if _, ok := result.Error.(rpc.ServerError); !ok {
				a.broker.failed(c)
			}
		}
		select {
		case <-stop:
			return nil, net.ErrClosed
		case <-time.After(100 * time.Millisecond):
		}
	}
}
