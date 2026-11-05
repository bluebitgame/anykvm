package rdp

import (
	"fmt"
	"slices"

	"anykvm/internal/capture"
)

func (c *SourceClient) SetRDPDesktop(request capture.RDPDesktopRequest) error {
	if !validSourceSize(request.Size.Width, request.Size.Height) {
		return fmt.Errorf("invalid upstream RDP desktop request")
	}
	if _, err := sourceDisplayLayout(request); err != nil {
		return err
	}
	request.CoreDisplay = slices.Clone(request.CoreDisplay)
	request.MonitorAttributes = slices.Clone(request.MonitorAttributes)
	request.Layout = slices.Clone(request.Layout)
	c.life.Lock()
	defer c.life.Unlock()
	c.desktop = request
	if s := c.current(); s != nil {
		s.displayMu.Lock()
		defer s.displayMu.Unlock()
		s.displayRequest = request
		if s.displayReady {
			return s.sendSourceDisplayLocked()
		}
	}
	return nil
}

func sourceDisplayLayout(request capture.RDPDesktopRequest) ([]byte, error) {
	if len(request.Layout) != 0 {
		size, err := parseDisplayLayout(request.Layout)
		if err != nil || size.Width != request.Size.Width || size.Height != request.Size.Height {
			return nil, fmt.Errorf("invalid original RDP Display Control layout")
		}
		return request.Layout, nil
	}
	p := join(u32(2), u32(56), u32(40), u32(1), u32(1), u32(0), u32(0),
		u32(uint32(request.Size.Width)), u32(uint32(request.Size.Height)), make([]byte, 20))
	if len(request.MonitorAttributes) == 32 {
		copy(p[36:], request.MonitorAttributes[12:])
	} else if len(request.CoreDisplay) == 18 {
		copy(p[36:44], request.CoreDisplay[:8])
		le.PutUint32(p[44:], uint32(le.Uint16(request.CoreDisplay[8:])))
		copy(p[48:56], request.CoreDisplay[10:18])
	} else {
		scale := request.Size.ScalePercent
		if scale == 0 {
			scale = 100
		}
		le.PutUint32(p[48:], uint32(scale))
		le.PutUint32(p[52:], 100)
	}
	return p, nil
}

// Caller holds displayMu. The original client layout is forwarded byte for
// byte, including physical dimensions, orientation and both scale fields.
func (s *sourceSession) sendSourceDisplayLocked() error {
	p, err := sourceDisplayLayout(s.displayRequest)
	if err != nil {
		return err
	}
	return s.sendVC(s.dvc, join(sourceDVCHeader(3, s.displayChannelID), p))
}

func (s *sourceSession) handleSourceDisplay(cmd, header byte, p []byte) error {
	s.displayMu.Lock()
	defer s.displayMu.Unlock()
	if cmd == 4 {
		s.displayReady, s.displayOpen = false, false
		return nil
	}
	if cmd == 2 {
		total, rest, err := dvcInteger(p, (header>>2)&3)
		if err != nil || total != 20 {
			return errProtocol
		}
		p, err = s.displayFragments.append(int(total), true, len(rest) == int(total), rest)
		if err != nil || p == nil {
			return err
		}
	} else if cmd == 3 && s.displayFragments.total != 0 {
		var err error
		p, err = s.displayFragments.append(s.displayFragments.total, false, len(s.displayFragments.data)+len(p) == s.displayFragments.total, p)
		if err != nil || p == nil {
			return err
		}
	} else if cmd != 3 {
		return errProtocol
	}
	if len(p) != 20 || le.Uint32(p) != 5 || le.Uint32(p[4:]) != 20 || le.Uint32(p[8:]) < 1 {
		return fmt.Errorf("invalid upstream RDP Display Control capabilities")
	}
	area := uint64(s.displayRequest.Size.Width) * uint64(s.displayRequest.Size.Height)
	if area > uint64(le.Uint32(p[12:]))*uint64(le.Uint32(p[16:])) {
		return fmt.Errorf("client desktop exceeds upstream RDP Display Control capabilities")
	}
	s.displayReady = true
	return s.sendSourceDisplayLocked()
}
