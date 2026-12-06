package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/hid"
	"anykvm/internal/logging"
	"anykvm/internal/rdpei"
	"anykvm/internal/rdpext"
	"fmt"
	"sync"
	"time"
)

const gamepadChannel = 3
const cursorChannel = 4
const videoChannel = 5
const inputChannel = 6

type cursorCompositionController interface {
	SupportsCursorComposition() bool
	RequestCursorComposition(bool) error
}
type serverExtension struct {
	requested                                   bool // DVC reader only.
	mu                                          sync.Mutex
	open, closed, ready                         bool
	allowed, capabilities                       uint32
	slots                                       uint16
	states                                      [hid.MaxGamepads]hid.GamepadReport
	queue                                       [][hid.MaxGamepads]hid.GamepadReport
	dirty                                       bool
	last                                        time.Time
	vibration                                   [hid.MaxGamepads]hid.GamepadVibration
	pending                                     uint16
	cursorID                                    uint32
	cursorEnabled, cursorPending, cursorApplied bool
	cursorTouched                               bool
	videoID                                     uint32
	videoPolicy                                 capture.VideoEncodingPolicy
	videoPending                                bool
	inputEvents                                 []hid.ExtendedInput
	inputReset                                  bool
	feedbackEvents                              map[uint16]hid.ExtendedInput
	extendedBound                               bool
	fragments                                   sourceFragments // DVC reader only.
	wake                                        chan struct{}
}

func newServerExtension() *serverExtension { return &serverExtension{wake: make(chan struct{}, 1)} }
func (g *serverExtension) close() {
	g.mu.Lock()
	g.open = false
	g.closed = true
	g.mu.Unlock()
	g.signal()
}
func (g *serverExtension) signal() {
	if g.wake != nil {
		select {
		case g.wake <- struct{}{}:
		default:
		}
	}
}
func (g *serverExtension) feedback(v hid.GamepadVibration) {
	if v.Index >= hid.MaxGamepads {
		return
	}
	g.mu.Lock()
	if g.ready && g.capabilities&rdpext.Rumble != 0 && uint16(v.Index) < g.slots {
		g.vibration[v.Index] = v
		g.pending |= 1 << v.Index
	}
	g.mu.Unlock()
	g.signal()
}

func (c *client) createExtensionChannels() error {
	extended := uint32(0)
	if sender, ok := c.s.cfg.HID.(hid.ExtendedInputSender); ok {
		extended = sender.ExtendedInputCapabilities()
	}
	gamepad := false
	if _, ok := c.s.cfg.HID.(hid.GamepadSender); ok {
		gamepad = true
	}
	if support, ok := c.s.cfg.HID.(interface{ GamepadSupported() bool }); ok {
		gamepad = support.GamepadSupported()
	}
	if gamepad || extended&(hid.CapControllerInput|hid.CapControllerFeedback) != 0 {
		if c.gamepad == nil {
			c.gamepad = newServerExtension()
		}
		c.gamepad.requested = true
		c.gamepad.allowed = (extended & (hid.CapControllerInput | hid.CapControllerFeedback)) << 4
		if gamepad {
			c.gamepad.allowed |= rdpext.Controllers | rdpext.Rumble
		}
		if err := c.sendVC(join(sourceDVCHeader(1, gamepadChannel), []byte(rdpext.GamepadChannelName+"\x00"))); err != nil {
			return err
		}
	}
	if controller, ok := c.s.cfg.HID.(cursorCompositionController); ok && controller.SupportsCursorComposition() {
		if c.cursorExtension == nil {
			c.cursorExtension = newServerExtension()
		}
		c.cursorExtension.requested = true
		c.cursorExtension.allowed = rdpext.CursorComposition
		if err := c.sendVC(join(sourceDVCHeader(1, cursorChannel), []byte(rdpext.CursorChannelName+"\x00"))); err != nil {
			return err
		}
	}
	if c.s.cfg.OnVideoEncoding != nil {
		if c.videoExtension == nil {
			c.videoExtension = newServerExtension()
		}
		c.videoExtension.requested = true
		c.videoExtension.allowed = rdpext.VideoEncoding
		if err := c.sendVC(join(sourceDVCHeader(1, videoChannel), []byte(rdpext.VideoChannelName+"\x00"))); err != nil {
			return err
		}
	}
	if extended&hid.CapPointer != 0 {
		if c.inputExtension == nil {
			c.inputExtension = newServerExtension()
		}
		c.inputExtension.requested = true
		c.inputExtension.allowed = (extended & hid.CapPointer) << 4
		return c.sendVC(join(sourceDVCHeader(1, inputChannel), []byte(rdpei.ChannelName+"\x00")))
	}
	return nil
}
func (c *client) handleExtensionDVC(g *serverExtension, channel uint32, header byte, p []byte) error {
	g.mu.Lock()
	closed := g.closed
	g.mu.Unlock()
	if closed {
		return nil
	}
	cmd := header >> 4
	if cmd == 1 {
		if len(p) != 4 {
			return c.disableExtension(g, channel, fmt.Errorf("invalid create response"))
		}
		if int32(le.Uint32(p)) < 0 {
			g.close()
			logging.Infof("rdp: client rejected optional extension channel=%d", channel)
			return nil
		}
		g.mu.Lock()
		repeated := g.open
		g.open = true
		g.mu.Unlock()
		if repeated {
			return c.disableExtension(g, channel, fmt.Errorf("repeated create response"))
		}
		if err := c.sendVC(join(sourceDVCHeader(3, channel), rdpext.Hello(rdpext.ServerHello, g.allowed, hid.MaxGamepads))); err != nil {
			return err
		}
		c.s.wg.Add(1)
		go func() { defer c.s.wg.Done(); c.extensionLoop(g, channel) }()
		return nil
	}
	if cmd == 4 {
		g.close()
		return nil
	}
	g.mu.Lock()
	open := g.open
	g.mu.Unlock()
	if !open {
		return c.disableExtension(g, channel, fmt.Errorf("data before create response"))
	}
	p, err := extensionFragment(&g.fragments, cmd, header, p)
	if err != nil {
		return c.disableExtension(g, channel, err)
	}
	if p == nil {
		return nil
	}
	k, p, err := rdpext.Parse(p)
	if err != nil {
		return c.disableExtension(g, channel, err)
	}
	if k == rdpext.ClientHello {
		caps, slots, err := rdpext.ReadHello(p)
		if err != nil {
			return c.disableExtension(g, channel, err)
		}
		g.mu.Lock()
		invalid := g.ready || caps&^g.allowed != 0
		if !invalid {
			g.ready = true
			g.capabilities, g.slots = caps, slots
		}
		g.mu.Unlock()
		if invalid {
			return c.disableExtension(g, channel, fmt.Errorf("invalid extension negotiation"))
		}
		g.signal()
		logging.Infof("rdp: extension channel=%d negotiated capabilities=%#x slots=%d", channel, caps, slots)
		return nil
	}
	g.mu.Lock()
	ready, caps, slots := g.ready, g.capabilities, g.slots
	g.mu.Unlock()
	if !ready {
		return c.disableExtension(g, channel, fmt.Errorf("message before extension hello"))
	}
	switch k {
	case rdpext.InputEvent:
		e, err := rdpext.ReadExtended(p)
		if err != nil {
			return c.disableExtension(g, channel, err)
		}
		if e.Capability()&hid.CapControllerFeedback != 0 || caps&(e.Capability()<<4) == 0 {
			return c.disableExtension(g, channel, fmt.Errorf("unnegotiated input event"))
		}
		g.mu.Lock()
		if n := len(g.inputEvents); n > 0 && e.Replaces(g.inputEvents[n-1]) {
			g.inputEvents[n-1] = e.Clone()
			g.mu.Unlock()
			g.signal()
			return nil
		}
		if len(g.inputEvents) >= 256 {
			g.mu.Unlock()
			return c.disableExtension(g, channel, fmt.Errorf("extended input queue full"))
		}
		g.inputEvents = append(g.inputEvents, e.Clone())
		g.mu.Unlock()
		g.signal()
	case rdpext.InputReset:
		if len(p) != 0 || caps&(hid.CapExtended<<4) == 0 {
			return c.disableExtension(g, channel, fmt.Errorf("invalid input reset"))
		}
		g.mu.Lock()
		g.inputEvents = nil
		g.inputReset = true
		g.mu.Unlock()
		g.signal()
	case rdpext.Snapshot:
		if caps&rdpext.Controllers == 0 {
			return c.disableExtension(g, channel, fmt.Errorf("controller capability absent"))
		}
		states, err := rdpext.ReadStates(p, slots)
		if err != nil {
			return c.disableExtension(g, channel, err)
		}
		g.mu.Lock()
		if len(g.queue) >= 128 {
			g.mu.Unlock()
			return c.disableExtension(g, channel, fmt.Errorf("controller receive queue full"))
		}
		g.queue = append(g.queue, states)
		g.last = time.Now()
		g.mu.Unlock()
		g.signal()
	case rdpext.CursorRequest:
		if caps&rdpext.CursorComposition == 0 {
			return c.disableExtension(g, channel, fmt.Errorf("cursor capability absent"))
		}
		id, enabled, err := rdpext.ReadCursor(p)
		if err != nil || enabled > 1 {
			return c.disableExtension(g, channel, fmt.Errorf("invalid cursor request"))
		}
		g.mu.Lock()
		g.cursorID, g.cursorEnabled, g.cursorPending = id, enabled != 0, true
		g.cursorTouched = true
		g.mu.Unlock()
		g.signal()
	case rdpext.VideoRequest:
		if caps&rdpext.VideoEncoding == 0 {
			return c.disableExtension(g, channel, fmt.Errorf("video capability absent"))
		}
		id, policy, err := rdpext.ReadVideoRequest(p)
		if err != nil {
			return c.disableExtension(g, channel, err)
		}
		g.mu.Lock()
		g.videoID, g.videoPolicy, g.videoPending = id, policy, true
		g.mu.Unlock()
		g.signal()
	case rdpext.ServerHello, rdpext.Vibration, rdpext.CursorResult, rdpext.VideoResult, rdpext.InputFeedback:
		return c.disableExtension(g, channel, fmt.Errorf("invalid extension direction"))
	}
	return nil
}
func (c *client) disableExtension(g *serverExtension, channel uint32, err error) error {
	g.close()
	logging.Infof("rdp: extension channel=%d disabled: %v", channel, err)
	return c.sendVC(sourceDVCHeader(4, channel))
}
func (i *inputState) releaseGamepads() {
	if sender, ok := i.hid.(hid.GamepadSender); ok {
		for slot, connected := range i.gamepads {
			if connected {
				_ = sender.GamepadState(hid.GamepadReport{Index: uint8(slot)})
			}
		}
	}
	if i.gamepadFeedback {
		if source, ok := i.hid.(hid.GamepadFeedbackSource); ok {
			source.SetGamepadVibrationHandler(nil)
		}
	}
	i.gamepads = [hid.MaxGamepads]bool{}
	i.gamepadFeedback = false
}
func (c *client) extensionLoop(g *serverExtension, channel uint32) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-tick.C:
		case <-g.wake:
		}
		g.mu.Lock()
		closed, ready, caps, slots := g.closed, g.ready, g.capabilities, g.slots
		states, dirty, last, pending, values := g.states, len(g.queue) > 0, g.last, g.pending, g.vibration
		if dirty {
			states = g.queue[0]
		}
		cursorPending, cursorEnabled, cursorID, cursorApplied := g.cursorPending, g.cursorEnabled, g.cursorID, g.cursorTouched
		videoPending, videoID, videoPolicy := g.videoPending, g.videoID, g.videoPolicy
		events, reset := g.inputEvents, g.inputReset
		g.inputEvents = nil
		g.inputReset = false
		feedback := g.feedbackEvents
		g.feedbackEvents = nil
		g.mu.Unlock()
		if closed {
			c.releaseExtendedChannel(g, channel)
			if channel == videoChannel {
				c.releaseVideoEncoding()
			}
			if channel == gamepadChannel {
				c.input.mu.Lock()
				c.input.releaseGamepads()
				c.input.mu.Unlock()
			}
			if cursorApplied {
				c.applyExtensionCursor(false)
			}
			return
		}
		if !ready {
			continue
		}
		if caps&(hid.CapExtended<<4) != 0 {
			if !c.applyExtendedChannel(g, channel, caps>>4, events, reset) {
				g.mu.Lock()
				g.inputEvents = append(events, g.inputEvents...)
				g.inputReset = g.inputReset || reset
				g.mu.Unlock()
			}
		}
		for _, e := range feedback {
			if err := c.sendVC(join(sourceDVCHeader(3, channel), rdpext.ExtendedMessage(rdpext.InputFeedback, e))); err != nil {
				return
			}
		}
		if caps&rdpext.VideoEncoding != 0 && videoPending {
			effective, status, active := c.applyVideoEncoding(videoPolicy)
			if !active {
				continue
			}
			g.mu.Lock()
			if g.videoID == videoID {
				g.videoPending = false
			}
			g.mu.Unlock()
			if err := c.sendVC(join(sourceDVCHeader(3, channel), rdpext.VideoResultMessage(videoID, status, effective))); err != nil {
				return
			}
			logging.Infof("rdp: video encoding request=%d requested_fps=%d requested_bitrate_kbps=%d effective_fps=%d effective_bitrate_kbps=%d status=%d", videoID, videoPolicy.FPS, videoPolicy.Bitrate, effective.FPS, effective.Bitrate, status)
		}
		if caps&rdpext.Controllers != 0 {
			c.input.mu.Lock()
			if c.input.hid != nil {
				if dirty {
					if sender, ok := c.input.hid.(hid.GamepadSender); ok {
						if !c.input.gamepadFeedback {
							if feedback, ok := c.input.hid.(hid.GamepadFeedbackSource); ok {
								feedback.SetGamepadVibrationHandler(g.feedback)
							}
							c.input.gamepadFeedback = true
						}
						for index := uint16(0); index < slots; index++ {
							if err := sender.GamepadState(states[index]); err == nil {
								c.input.gamepads[index] = states[index].Connected
							}
						}
					}
					g.mu.Lock()
					g.queue = g.queue[1:]
					more := len(g.queue) > 0
					g.mu.Unlock()
					if more {
						g.signal()
					}
				} else if !last.IsZero() && time.Since(last) > 2500*time.Millisecond {
					c.input.releaseGamepads()
				}
			}
			c.input.mu.Unlock()
		}
		for index := uint16(0); index < slots; index++ {
			if pending&(1<<index) != 0 {
				v := values[index]
				if err := c.sendVC(join(sourceDVCHeader(3, channel), rdpext.VibrationMessage(v))); err != nil {
					return
				}
				g.mu.Lock()
				if g.vibration[index] == v {
					g.pending &^= 1 << index
				}
				g.mu.Unlock()
			}
		}
		if caps&rdpext.CursorComposition != 0 && cursorPending {
			status, active := c.applyExtensionCursor(cursorEnabled)
			if !active {
				continue
			}
			g.mu.Lock()
			if g.cursorID == cursorID {
				g.cursorPending = false
				g.cursorApplied = status == rdpext.Applied && cursorEnabled
			}
			g.mu.Unlock()
			if err := c.sendVC(join(sourceDVCHeader(3, channel), rdpext.CursorMessage(rdpext.CursorResult, cursorID, status))); err != nil {
				return
			}
			logging.Infof("rdp: cursor composition request=%d enabled=%t status=%d", cursorID, cursorEnabled, status)
		}
	}
}

// Caller holds lifeMu during teardown. Bridge capture is about to close, so
// reset its policy without reopening the device solely to close it again.
func (c *client) releaseExtensionCursor() {
	if c.cursorExtension == nil {
		return
	}
	g := c.cursorExtension
	g.mu.Lock()
	applied := g.cursorTouched
	g.cursorApplied = false
	g.mu.Unlock()
	if !applied {
		return
	}
	c.input.mu.Lock()
	backend := c.input.hid
	c.input.mu.Unlock()
	if reset, ok := backend.(interface{ ResetCursorComposition() }); ok {
		reset.ResetCursorComposition()
		return
	}
	if controller, ok := backend.(cursorCompositionController); ok {
		_ = controller.RequestCursorComposition(false)
	}
}

// Native capture restart must not block the protocol reader or input queue.
func (c *client) applyExtensionCursor(enabled bool) (uint32, bool) {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	select {
	case <-c.done:
		return rdpext.Unsupported, false
	default:
	}
	c.input.mu.Lock()
	backend := c.input.hid
	c.input.mu.Unlock()
	if backend == nil {
		return rdpext.Unsupported, false
	}
	controller, ok := backend.(cursorCompositionController)
	if !ok || !controller.SupportsCursorComposition() {
		return rdpext.Unsupported, true
	}
	if err := controller.RequestCursorComposition(enabled); err != nil {
		logging.Infof("rdp: cursor composition unavailable: %v", err)
		return rdpext.Failed, true
	}
	return rdpext.Applied, true
}
