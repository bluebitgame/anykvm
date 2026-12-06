package rdp

import (
	"bytes"

	"anykvm/internal/hid"
	"anykvm/internal/logging"
)

const (
	xbox360ReportSize   = 20
	xbox360RumbleSize   = 8
	xbox360Buttons      = 0xf7ff
	xbox360PacketSize   = 32
	xbox360InputPipe    = 0xffff0081
	xbox360OutputPipe   = 0xffff0002
	xbox360PendingLimit = 32
	usbTransferCanceled = 0xc0010000
)

type xbox360USBRequest struct {
	completion, message, id uint32
}

func (r xbox360USBRequest) data(data []byte) []byte {
	return join(usbRequest(r.completion, r.message, 0x101), u32(r.id), u32(8), u16(8), u16(0), u32(0), u32(0), u32(uint32(len(data))), data)
}

func (r xbox360USBRequest) noData(usbdStatus, result uint32, fields []byte, transferred uint32) []byte {
	size := 8 + len(fields)
	return join(usbRequest(r.completion, r.message, 0x102), u32(r.id), u32(uint32(size)), u16(size), u16(0), u32(usbdStatus), fields, u32(result), u32(transferred))
}

// The source graphics worker serializes controller updates with the USB DVC.
type xbox360USBInput struct {
	configured, streaming bool
	rumbling              bool
	latest                [xbox360ReportSize]byte
	reports               [][xbox360ReportSize]byte
	requests              []xbox360USBRequest
}

func (s *sourceSession) resetXbox360USBInput() {
	p := &s.usbGamepad.input
	if p.rumbling {
		s.sendXbox360USBRumble(0, 0)
	}
	p.rumbling = false
	p.configured, p.streaming = false, false
	p.reports = p.reports[:0]
	p.requests = p.requests[:0]
}

func (s *sourceSession) selectXbox360USBConfiguration(urb []byte) ([]byte, bool) {
	p := &s.usbGamepad.input
	if len(urb) < 8 {
		return nil, false
	}
	if urb[0] == 0 && len(urb) == 8 && le.Uint32(urb[4:]) == 0 {
		s.resetXbox360USBInput()
		return make([]byte, 8), true
	}
	const interfaceRequestSize = 12 + 2*12
	if urb[0] == 0 || le.Uint32(urb[4:]) != 1 || len(urb) < 8+interfaceRequestSize {
		return nil, false
	}
	info := urb[8 : 8+interfaceRequestSize]
	if le.Uint16(info) != interfaceRequestSize || le.Uint16(info[2:]) != 2 || info[4] != 0 || info[5] != 0 || le.Uint32(info[8:]) != 2 ||
		!bytes.Equal(urb[8+interfaceRequestSize:], xbox360USBDescriptor(2, 0)) {
		return nil, false
	}
	pipe := func(endpoint, interval byte, handle uint32, requested []byte) []byte {
		return join(u16(xbox360PacketSize), []byte{endpoint, interval}, u32(3), u32(handle), requested[4:12])
	}
	interfaceResult := join(u16(16+2*20), []byte{0, 0, 0xff, 0x5d, 1, 0}, u32(1), u32(2),
		pipe(0x81, 4, xbox360InputPipe, info[12:24]), pipe(0x02, 8, xbox360OutputPipe, info[24:36]))
	s.resetXbox360USBInput()
	p.configured = true
	p.latest[1] = xbox360ReportSize
	p.reports = append(p.reports, p.latest)
	return join(u32(1), u32(1), interfaceResult), true
}

// The Windows XUSB driver queries the wired controller's input and motor
// capabilities with vendor IN requests on the gamepad interface.
func xbox360USBCapabilities(urb []byte, maximum uint32) []byte {
	if len(urb) != 16 || le.Uint32(urb) != 0 || le.Uint32(urb[4:])&1 == 0 ||
		urb[8] != 0xc1 || urb[9] != 1 || le.Uint16(urb[12:]) != 0 {
		return nil
	}
	var report []byte
	switch le.Uint16(urb[10:]) {
	case 0:
		report = []byte{0, xbox360RumbleSize, 0, 0xff, 0xff, 0, 0, 0}
	case 0x0100:
		report = join([]byte{0, xbox360ReportSize}, u16(xbox360Buttons), []byte{0xff, 0xff},
			u16(0xffff), u16(0xffff), u16(0xffff), u16(0xffff), make([]byte, 4), u16(1)) // Force feedback supported.
	default:
		return nil
	}
	return report[:min(uint32(len(report)), uint32(le.Uint16(urb[14:])), maximum)]
}

func (s *sourceSession) handleXbox360USBOutput(packet []byte) {
	if len(packet) == xbox360RumbleSize && packet[0] == 0 && packet[1] == xbox360RumbleSize {
		s.sendXbox360USBRumble(packet[3], packet[4])
	}
}

func (s *sourceSession) sendXbox360USBRumble(left, right byte) {
	v := hid.GamepadVibration{Left: uint16(left) * 257, Right: uint16(right) * 257}
	delivered := s.gamepadFeedback != nil && s.gamepadFeedback(v)
	s.usbGamepad.input.rumbling = delivered && (left != 0 || right != 0)
	logging.Debugf("rdp: source stream=%d Xbox 360 USB rumble left=%d right=%d feedback_handler=%t",
		s.streamID, v.Left, v.Right, delivered)
}

func xbox360InputReport(gamepad hid.GamepadReport) [xbox360ReportSize]byte {
	report := [xbox360ReportSize]byte{0, xbox360ReportSize}
	if gamepad.Connected {
		le.PutUint16(report[2:], uint16(gamepad.Buttons)&xbox360Buttons)
		report[4], report[5] = gamepad.LT, gamepad.RT
		le.PutUint16(report[6:], uint16(gamepad.LX))
		le.PutUint16(report[8:], uint16(gamepad.LY))
		le.PutUint16(report[10:], uint16(gamepad.RX))
		le.PutUint16(report[12:], uint16(gamepad.RY))
	}
	return report
}

func (s *sourceSession) updateXbox360USBInput(gamepad hid.GamepadReport) error {
	p := &s.usbGamepad.input
	report := xbox360InputReport(gamepad)
	if report == p.latest {
		return nil
	}
	p.latest = report
	if !p.configured {
		return nil
	}
	if len(p.reports) == xbox360PendingLimit {
		copy(p.reports, p.reports[1:])
		p.reports = p.reports[:len(p.reports)-1]
	}
	p.reports = append(p.reports, report)
	return s.completeXbox360USBRead()
}

func (s *sourceSession) queueXbox360USBRead(request xbox360USBRequest) error {
	p := &s.usbGamepad.input
	if !p.streaming {
		p.streaming = true
		logging.Infof("rdp: source stream=%d Xbox 360 USB Windows opened interrupt IN", s.streamID)
	}
	if len(p.requests) == xbox360PendingLimit {
		return s.sendXbox360USBCompletion(request.noData(usbTransferCanceled, 0, nil, 0))
	}
	p.requests = append(p.requests, request)
	return s.completeXbox360USBRead()
}

func (s *sourceSession) completeXbox360USBRead() error {
	p := &s.usbGamepad.input
	if len(p.requests) == 0 || len(p.reports) == 0 {
		return nil
	}
	request, report := p.requests[0], p.reports[0]
	p.requests, p.reports = p.requests[1:], p.reports[1:]
	return s.sendXbox360USBCompletion(request.data(report[:]))
}

func (s *sourceSession) cancelXbox360USBRead(id uint32) error {
	p := &s.usbGamepad.input
	for i, request := range p.requests {
		if request.id == id {
			copy(p.requests[i:], p.requests[i+1:])
			p.requests = p.requests[:len(p.requests)-1]
			return s.sendXbox360USBCompletion(request.noData(usbTransferCanceled, 0, nil, 0))
		}
	}
	return nil
}

func (s *sourceSession) sendXbox360USBCompletion(packet []byte) error {
	return s.sendVC(s.dvc, join(sourceDVCHeader(3, s.usbGamepad.device.id), packet))
}
