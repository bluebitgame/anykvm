package rdpext

import (
	"anykvm/internal/capture"
	"anykvm/internal/hid"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type Client struct {
	mu                                    sync.Mutex
	writeMu                               sync.Mutex
	write                                 func([]byte) error
	states                                [hid.MaxGamepads]hid.GamepadReport
	queue                                 [][hid.MaxGamepads]hid.GamepadReport
	capabilities                          uint32
	allowed                               uint32
	slots                                 uint16
	ready                                 bool
	cursor                                bool
	cursorID                              uint32
	cursorPending                         bool
	cursorResponseID                      uint32
	cursorStatus                          uint32
	cursorApplied                         atomic.Bool
	video                                 capture.VideoEncodingPolicy
	videoEffective                        capture.VideoEncodingPolicy
	videoID, videoResponseID, videoStatus uint32
	videoPending                          bool
	inputQueue                            [][]byte
	extendedFeedback                      func(hid.ExtendedInput)
	feedback                              func(hid.GamepadVibration) bool
	done                                  <-chan struct{}
	wake                                  chan struct{}
	once                                  sync.Once
}

func NewClient(done <-chan struct{}, allowed uint32, feedback func(hid.GamepadVibration) bool) *Client {
	c := &Client{done: done, allowed: allowed, feedback: feedback, wake: make(chan struct{}, 1), cursorResponseID: ^uint32(0)}
	for index := range c.states {
		c.states[index].Index = uint8(index)
	}
	return c
}
func (c *Client) Open(write func([]byte) error) {
	c.writeMu.Lock()
	c.write = write
	c.writeMu.Unlock()
	c.once.Do(func() { go c.run() })
}
func (c *Client) Close() {
	c.writeMu.Lock()
	c.write = nil
	c.writeMu.Unlock()
	c.mu.Lock()
	c.ready = false
	c.capabilities = 0
	c.queue = nil
	c.inputQueue = nil
	c.mu.Unlock()
	c.cursorApplied.Store(false)
	c.signal()
}
func (c *Client) CursorApplied() bool { return c.cursorApplied.Load() }
func (c *Client) ExtendedCapabilities() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready {
		return 0
	}
	return c.capabilities >> 4
}
func (c *Client) SetExtendedFeedback(handler func(hid.ExtendedInput)) {
	c.mu.Lock()
	c.extendedFeedback = handler
	c.mu.Unlock()
}
func (c *Client) SendExtended(e hid.ExtendedInput) error {
	if err := e.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.allowed&(e.Capability()<<4) == 0 || c.ready && c.capabilities&(e.Capability()<<4) == 0 {
		return hid.ErrExtendedInputUnsupported
	}
	if len(c.inputQueue) >= 256 {
		return fmt.Errorf("extended input queue full")
	}
	if n := len(c.inputQueue); n > 0 {
		last := c.inputQueue[n-1]
		if last[5] == InputEvent {
			if previous, err := ReadExtended(last[HeaderSize:]); err == nil && e.Replaces(previous) {
				c.inputQueue[n-1] = ExtendedMessage(InputEvent, e)
				c.signal()
				return nil
			}
		}
	}
	c.inputQueue = append(c.inputQueue, ExtendedMessage(InputEvent, e))
	c.signal()
	return nil
}
func (c *Client) ResetExtended() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready || c.capabilities&(hid.CapExtended<<4) == 0 {
		return nil
	}
	// A reset supersedes all queued device events and must remain deliverable.
	c.inputQueue = [][]byte{Message(InputReset, nil)}
	c.signal()
	return nil
}
func (c *Client) CursorResult() (bool, uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready || c.capabilities&CursorComposition == 0 {
		return false, Unsupported
	}
	return c.cursorResponseID == c.cursorID, c.cursorStatus
}
func (c *Client) SetCursor(enabled bool) {
	c.mu.Lock()
	c.cursor = enabled
	c.cursorID++
	c.cursorPending = true
	c.mu.Unlock()
	c.signal()
}

func (c *Client) SetVideo(policy capture.VideoEncodingPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	c.video = policy
	c.videoID++
	if c.videoID == 0 {
		c.videoID++
	}
	c.videoPending = true
	c.mu.Unlock()
	c.signal()
	return nil
}
func (c *Client) VideoResult() (bool, uint32, capture.VideoEncodingPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ready {
		return false, Unsupported, capture.VideoEncodingPolicy{}
	}
	if c.capabilities&VideoEncoding == 0 {
		return true, Unsupported, capture.VideoEncodingPolicy{}
	}
	return c.videoResponseID == c.videoID && c.videoID != 0, c.videoStatus, c.videoEffective
}
func (c *Client) SetState(g hid.GamepadReport) error {
	if g.Index >= hid.MaxGamepads {
		return fmt.Errorf("invalid controller index")
	}
	if !g.Connected {
		g = hid.GamepadReport{Index: g.Index}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[g.Index] == g {
		return nil
	}
	c.states[g.Index] = g
	if !c.ready || c.capabilities&Controllers == 0 {
		return nil
	}
	// Only motion may overwrite the last pending snapshot. Preserve button and
	// connection transitions even when a later state arrives before the writer.
	coalesce := len(c.queue) > 0
	if coalesce {
		last := c.queue[len(c.queue)-1]
		for index, s := range c.states {
			if s.Buttons != last[index].Buttons || s.Connected != last[index].Connected {
				coalesce = false
				break
			}
		}
	}
	if coalesce {
		c.queue[len(c.queue)-1] = c.states
	} else {
		if len(c.queue) >= 128 {
			return fmt.Errorf("AnyKVM extension controller queue full")
		}
		c.queue = append(c.queue, c.states)
	}
	c.signal()
	return nil
}
func (c *Client) send(p []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.done:
		return nil
	default:
	}
	if c.write == nil {
		return nil
	}
	return c.write(p)
}
func (c *Client) Handle(p []byte) error {
	k, p, err := Parse(p)
	if err != nil {
		return err
	}
	if k == ServerHello {
		caps, slots, err := ReadHello(p)
		if err != nil {
			return err
		}
		c.mu.Lock()
		if c.ready {
			c.mu.Unlock()
			return fmt.Errorf("repeated extension hello")
		}
		caps &= c.allowed
		if caps&Controllers == 0 {
			slots = 0
		}
		c.capabilities, c.slots = caps, slots
		c.mu.Unlock()
		if err = c.send(Hello(ClientHello, caps, slots)); err != nil {
			return err
		}
		c.mu.Lock()
		c.ready = true
		c.queue = append(c.queue, c.states)
		c.cursorPending = c.cursorPending || c.cursor
		c.mu.Unlock()
		c.signal()
		return nil
	}
	c.mu.Lock()
	ready, caps, slots, id, enabled := c.ready, c.capabilities, c.slots, c.cursorID, c.cursor
	c.mu.Unlock()
	if !ready {
		return fmt.Errorf("extension message before hello")
	}
	switch k {
	case InputFeedback:
		e, err := ReadExtended(p)
		if err != nil {
			return err
		}
		if e.Capability()&hid.CapControllerFeedback == 0 || caps&(e.Capability()<<4) == 0 {
			return fmt.Errorf("unnegotiated extended feedback")
		}
		c.mu.Lock()
		handler := c.extendedFeedback
		c.mu.Unlock()
		if handler != nil {
			handler(e.Clone())
		}
	case Vibration:
		if caps&Rumble == 0 {
			return fmt.Errorf("vibration capability not negotiated")
		}
		v, err := ReadVibration(p, slots)
		if err != nil {
			return err
		}
		if c.feedback != nil {
			c.feedback(v)
		}
	case CursorResult:
		if caps&CursorComposition == 0 {
			return fmt.Errorf("cursor capability not negotiated")
		}
		request, status, err := ReadCursor(p)
		if err != nil || status > Failed {
			return fmt.Errorf("invalid cursor result")
		}
		if request == id {
			c.mu.Lock()
			c.cursorResponseID, c.cursorStatus = request, status
			c.mu.Unlock()
			c.cursorApplied.Store(status == Applied && enabled)
		}
	case VideoResult:
		if caps&VideoEncoding == 0 {
			return fmt.Errorf("video capability not negotiated")
		}
		request, status, policy, err := ReadVideoResult(p)
		if err != nil {
			return err
		}
		c.mu.Lock()
		if request == c.videoID {
			if request == 0 || status == Applied && (policy.FPS > c.video.FPS || policy.Bitrate > c.video.Bitrate) {
				c.mu.Unlock()
				return fmt.Errorf("video result exceeds requested policy")
			}
			c.videoResponseID, c.videoStatus, c.videoEffective = request, status, policy
		}
		c.mu.Unlock()
	case Snapshot, CursorRequest, VideoRequest, ClientHello, InputEvent, InputReset:
		return fmt.Errorf("invalid extension message direction")
	}
	return nil
}
func (c *Client) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}
func (c *Client) run() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		refresh := false
		select {
		case <-c.done:
			c.Close()
			return
		case <-c.wake:
		case <-tick.C:
			refresh = true
		}
		for {
			c.mu.Lock()
			ready, caps, slots := c.ready, c.capabilities, c.slots
			var p []byte
			if ready && c.videoPending && caps&VideoEncoding != 0 {
				p = VideoRequestMessage(c.videoID, c.video)
				c.videoPending = false
			} else if ready && c.cursorPending && caps&CursorComposition != 0 {
				value := uint32(0)
				if c.cursor {
					value = 1
				}
				p = CursorMessage(CursorRequest, c.cursorID, value)
				c.cursorPending = false
			} else if ready && len(c.inputQueue) > 0 {
				p = c.inputQueue[0]
				c.inputQueue = c.inputQueue[1:]
				if p[5] == InputEvent && caps&(hid.ExtendedInput{Kind: p[HeaderSize]}.Capability()<<4) == 0 {
					c.mu.Unlock()
					continue
				}
			} else if ready && caps&Controllers != 0 && len(c.queue) > 0 {
				states := c.queue[0]
				c.queue = c.queue[1:]
				p = StateMessage(states, slots)
			} else if ready && caps&Controllers != 0 && refresh {
				for _, g := range c.states {
					if g.Connected {
						p = StateMessage(c.states, slots)
						break
					}
				}
			}
			c.mu.Unlock()
			refresh = false
			if p == nil {
				break
			}
			if err := c.send(p); err != nil {
				c.Close()
				break
			}
		}
	}
}
