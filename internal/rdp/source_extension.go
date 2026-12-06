package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/hid"
	"anykvm/internal/logging"
	"anykvm/internal/rdpext"
	"fmt"
	"sync"
	"time"
)

type sourceExtension struct {
	mu          sync.Mutex
	client      *rdpext.Client
	id          uint32
	open, known bool
	fragments   sourceFragments // Source DVC reader only.
	digitizer   sourceDigitizer // protected by mu
}

func (e *sourceExtension) close() {
	e.mu.Lock()
	e.open = false
	c := e.client
	e.mu.Unlock()
	if c != nil {
		c.Close()
	}
}
func (e *sourceExtension) matches(id uint32) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.known && e.id == id
}
func (e *sourceExtension) conflicts(id uint32) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.open && e.id == id
}
func (e *sourceExtension) reuse(id uint32) {
	e.mu.Lock()
	if !e.open && e.id == id {
		e.known = false
	}
	e.mu.Unlock()
}
func (c *SourceClient) SetGamepadVibrationHandler(handler func(hid.GamepadVibration)) {
	c.mu.Lock()
	c.gamepadFeedback = handler
	c.mu.Unlock()
}
func (c *SourceClient) GamepadState(g hid.GamepadReport) error {
	if g.Index >= hid.MaxGamepads {
		return fmt.Errorf("invalid controller index %d", g.Index)
	}
	s := c.current()
	if s == nil {
		return nil
	}
	err := s.sourceExtensionClient(&s.gamepadExtension).SetState(g)
	if s.gameStreamInput && g.Index == 0 {
		s.mu.Lock()
		queue := s.graphicsQueue
		s.mu.Unlock()
		if queue != nil {
			queue.push(sourceChannelPacket{gamepad: &g, received: time.Now()})
		}
	}
	return err
}

// SetHideCursor carries the source policy to a separate optional cursor DVC.
func (c *SourceClient) SetHideCursor(hide bool) {
	c.cursorComposition.Store(!hide)
	if s := c.current(); s != nil {
		s.sourceExtensionClient(&s.cursorExtension).SetCursor(!hide)
	}
}
func (c *SourceClient) RequestCursorComposition(enabled bool) error {
	c.cursorComposition.Store(enabled)
	s := c.current()
	if s == nil {
		return fmt.Errorf("RDP source is not open")
	}
	p := s.sourceExtensionClient(&s.cursorExtension)
	p.SetCursor(enabled)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for {
		if complete, status := p.CursorResult(); complete {
			if status == rdpext.Applied {
				return nil
			}
			return fmt.Errorf("upstream cursor composition status=%d", status)
		}
		select {
		case <-s.done:
			return fmt.Errorf("RDP source closed")
		case <-timeout.C:
			return fmt.Errorf("upstream cursor composition unavailable")
		case <-tick.C:
		}
	}
}
func (c *SourceClient) CursorCompositionApplied() bool {
	s := c.current()
	return s != nil && s.sourceExtensionClient(&s.cursorExtension).CursorApplied()
}
func (s *sourceSession) sourceExtensionClient(e *sourceExtension) *rdpext.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client == nil {
		if e == &s.gamepadExtension {
			e.client = rdpext.NewClient(s.done, rdpext.Controllers|rdpext.Rumble|((hid.CapControllerInput|hid.CapControllerFeedback)<<4), s.gamepadFeedback)
			e.client.SetExtendedFeedback(s.extendedFeedback)
		} else if e == &s.videoExtension {
			e.client = rdpext.NewClient(s.done, rdpext.VideoEncoding, nil)
			if s.videoDesired != nil {
				_ = e.client.SetVideo(*s.videoDesired)
			}
		} else {
			e.client = rdpext.NewClient(s.done, rdpext.CursorComposition, nil)
			if s.cursorDesired {
				e.client.SetCursor(true)
			}
		}
	}
	return e.client
}
func (s *sourceSession) openSourceExtension(e *sourceExtension, ch uint32, name []byte) error {
	e.mu.Lock()
	already := e.open
	e.mu.Unlock()
	s.displayMu.Lock()
	display := s.displayOpen && ch == s.displayChannelID
	s.displayMu.Unlock()
	if already || (s.gamepadGFXKnown && ch == s.gfxChannelID) || display || s.gamepadExtension.conflicts(ch) || s.cursorExtension.conflicts(ch) || s.videoExtension.conflicts(ch) || s.inputExtension.conflicts(ch) {
		return s.replySourceDVCCreate(ch, name, 0xc0000001)
	}
	e.mu.Lock()
	e.id, e.open, e.known = ch, true, true
	e.fragments = sourceFragments{}
	e.mu.Unlock()
	if err := s.replySourceDVCCreate(ch, name, 0); err != nil {
		return err
	}
	s.sourceExtensionClient(e).Open(func(p []byte) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		if !e.open || e.id != ch {
			return nil
		}
		return s.sendVC(s.dvc, join(sourceDVCHeader(3, ch), p))
	})
	logging.Infof("rdp: source stream=%d extension channel opened name=%q id=%d", s.streamID, name, ch)
	return nil
}
func (s *sourceSession) handleSourceExtension(e *sourceExtension, cmd, header byte, p []byte) error {
	e.mu.Lock()
	open, id := e.open, e.id
	e.mu.Unlock()
	if !open {
		return nil
	}
	if cmd == 4 {
		e.close()
		if e == &s.gamepadExtension {
			s.loseNativeGamepad()
		}
		return nil
	}
	data, err := extensionFragment(&e.fragments, cmd, header, p)
	if err == nil && data != nil {
		if s.gameStreamInput && e == &s.gamepadExtension {
			if err := s.beforeNativeGamepadMessage(data); err != nil {
				return err
			}
		}
		err = s.sourceExtensionClient(e).Handle(data)
	}
	if err == nil {
		if e == &s.videoExtension && data != nil {
			if complete, status, policy := s.sourceExtensionClient(e).VideoResult(); complete {
				logging.Infof("rdp: source stream=%d video encoding result status=%d effective_fps=%d effective_bitrate_kbps=%d", s.streamID, status, policy.FPS, policy.Bitrate)
			}
		}
		return nil
	}
	logging.Infof("rdp: source stream=%d extension channel=%d disabled: %v", s.streamID, id, err)
	e.close()
	if e == &s.gamepadExtension {
		s.loseNativeGamepad()
	}
	return s.sendVC(s.dvc, sourceDVCHeader(4, id))
}

// SetVideoEncodingPolicy is also available to ordinary AnyKVM RDP clients.
// Negotiation is optional and asynchronous; absent peers retain standard RDP.
func (c *SourceClient) SetVideoEncodingPolicy(policy capture.VideoEncodingPolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	c.life.Lock()
	c.videoPolicy = &policy
	s := c.current()
	c.life.Unlock()
	if s != nil {
		return s.sourceExtensionClient(&s.videoExtension).SetVideo(policy)
	}
	return nil
}
func (c *SourceClient) VideoEncodingResult() (bool, uint32, capture.VideoEncodingPolicy) {
	s := c.current()
	if s == nil {
		return false, rdpext.Unsupported, capture.VideoEncodingPolicy{}
	}
	return s.sourceExtensionClient(&s.videoExtension).VideoResult()
}

// An unsupported or pending peer controls its own source rate. A forwarding
// consumer must not mistake its own preferred bitrate for an upstream limit.
func (c *SourceClient) EncodedVideoRateUncontrolled() bool {
	s := c.current()
	if s == nil || !s.gameStreamAVC && !s.gameStreamHEVC {
		return false
	}
	complete, status, _ := s.sourceExtensionClient(&s.videoExtension).VideoResult()
	return !complete || status != rdpext.Applied
}
func extensionFragment(f *sourceFragments, cmd, header byte, p []byte) ([]byte, error) {
	if cmd == 2 {
		n, data, err := dvcInteger(p, (header>>2)&3)
		if err != nil || n < rdpext.HeaderSize || n > rdpext.MaxMessage {
			return nil, fmt.Errorf("invalid extension fragment size")
		}
		return f.append(int(n), true, len(data) == int(n), data)
	}
	if cmd != 3 {
		return nil, fmt.Errorf("invalid extension DVC command")
	}
	if f.total != 0 {
		return f.append(f.total, false, len(f.data)+len(p) == f.total, p)
	}
	if len(p) > rdpext.MaxMessage {
		return nil, fmt.Errorf("extension message too large")
	}
	return p, nil
}
