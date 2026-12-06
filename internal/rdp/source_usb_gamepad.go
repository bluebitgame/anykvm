package rdp

import (
	"fmt"
	"time"

	"anykvm/internal/logging"
	"anykvm/internal/rdpext"

	"github.com/google/uuid"
)

// MS-RDPEUSB exposes one wired gamepad when the native channel is unavailable.
const (
	usbProxy             uint32 = 0x40000000
	usbStub              uint32 = 0x80000000
	usbInterfaceID       uint32 = 5
	usbNotSupported      uint32 = 0x80070032
	xbox360HardwareID           = `USB\VID_045E&PID_028E`
	xbox360FallbackDelay        = 500 * time.Millisecond
)

type sourceUSBGamepadChannel struct {
	id                          uint32
	known, open, version, ready bool
	fragments                   sourceFragments
}

type sourceUSBGamepad struct {
	control, device                      sourceUSBGamepadChannel
	native, nativeHello, deviceRequested bool
	fallbackTimer                        *time.Timer
	completion                           uint32
	completionReady                      bool
	messageSeen                          bool
	transferSeen                         bool
	busStarted                           time.Time
	input                                xbox360USBInput
}

// Retain the original device identity across upgrades.
var xbox360USBIdentity = uuid.NewSHA1(uuid.NameSpaceOID, []byte("AnyKVM RDP Xbox 360 USB probe"))

func (s *sourceSession) stopXbox360USBFallbackTimer() {
	p := &s.usbGamepad
	if p.fallbackTimer != nil {
		p.fallbackTimer.Stop()
		p.fallbackTimer = nil
	}
}

func (s *sourceSession) scheduleXbox360USBFallback() {
	p := &s.usbGamepad
	if p.native || !p.control.open || !p.control.ready || p.device.open || p.deviceRequested || p.fallbackTimer != nil {
		return
	}
	// Give a native channel time to open and send its hello before requesting
	// the USB device channel. The decision runs in order with incoming DVC PDUs.
	queue := s.graphicsQueue
	p.fallbackTimer = time.AfterFunc(xbox360FallbackDelay, func() {
		queue.push(sourceChannelPacket{received: time.Now(), usbGamepadFallback: true})
	})
}

func (s *sourceSession) requestXbox360USBDevice() error {
	p := &s.usbGamepad
	p.fallbackTimer = nil
	if p.native || !p.control.open || !p.control.ready || p.device.open || p.deviceRequested {
		return nil
	}
	if err := s.sendVC(s.dvc, join(sourceDVCHeader(3, p.control.id), usbRequest(1, usbInterfaceID, 0x100))); err != nil {
		return err
	}
	p.deviceRequested = true
	return nil
}

func (s *sourceSession) beforeNativeGamepadMessage(data []byte) error {
	p := &s.usbGamepad
	if p.nativeHello {
		return nil
	}
	kind, payload, err := rdpext.Parse(data)
	if err != nil || kind != rdpext.ServerHello {
		return nil // The extension handler validates messages and closes on errors.
	}
	caps, _, err := rdpext.ReadHello(payload)
	if err != nil {
		return nil
	}
	p.nativeHello = true
	if caps&rdpext.Controllers == 0 {
		return nil
	}
	p.native = true
	logging.Infof("rdp: source stream=%d using gamestream.gamepad for controller input", s.streamID)
	// Closing the USB device DVC removes the device from Windows. Do this
	// before acknowledging the native hello and sending its first snapshot.
	return s.closeXbox360USBDevice()
}

func (s *sourceSession) loseNativeGamepad() {
	p := &s.usbGamepad
	p.nativeHello = false
	if p.native {
		p.native = false
		s.scheduleXbox360USBFallback()
	}
}

func (s *sourceSession) closeXbox360USBDevice() error {
	p := &s.usbGamepad
	if !p.device.open {
		return nil
	}
	p.device.open = false
	s.resetXbox360USBInput()
	return s.sendVC(s.dvc, sourceDVCHeader(4, p.device.id))
}

func (p *sourceUSBGamepad) channel(id uint32) *sourceUSBGamepadChannel {
	if p.control.known && p.control.id == id {
		return &p.control
	}
	if p.device.known && p.device.id == id {
		return &p.device
	}
	return nil
}

func (s *sourceSession) openSourceUSBGamepad(id uint32, name []byte) error {
	p := &s.usbGamepad
	s.displayMu.Lock()
	display := s.displayOpen && s.displayChannelID == id
	s.displayMu.Unlock()
	if display || s.gamepadGFXKnown && s.gfxChannelID == id || s.gamepadExtension.conflicts(id) || s.cursorExtension.conflicts(id) || s.videoExtension.conflicts(id) || s.inputExtension.conflicts(id) {
		return s.replySourceDVCCreate(id, name, 0xc0000001)
	}
	channel, role := &p.control, "control"
	if p.control.open {
		if !p.control.ready || !p.deviceRequested || p.device.open {
			return s.replySourceDVCCreate(id, name, 0xc0000001)
		}
		p.deviceRequested = false
		if p.native {
			return s.replySourceDVCCreate(id, name, 0xc0000001)
		}
		channel, role = &p.device, "device"
		p.completion = 0
		p.completionReady = false
		p.messageSeen = false
		p.transferSeen = false
		p.busStarted = time.Now()
		s.resetXbox360USBInput()
	}
	*channel = sourceUSBGamepadChannel{id: id, open: true, known: true}
	logging.Infof("rdp: source stream=%d Xbox 360 USB URBDRC %s channel opened id=%d", s.streamID, role, id)
	return s.replySourceDVCCreate(id, name, 0)
}

func (s *sourceSession) handleSourceUSBGamepad(channel *sourceUSBGamepadChannel, cmd, header byte, data []byte) error {
	if !channel.open {
		return nil
	}
	if cmd == 4 {
		logging.Infof("rdp: source stream=%d Xbox 360 USB URBDRC channel closed id=%d", s.streamID, channel.id)
		return s.sourceUSBChannelClosed(channel)
	}
	packet, err := extensionFragment(&channel.fragments, cmd, header, data)
	if err == nil && packet != nil {
		err = s.sourceUSBMessage(channel, packet)
	}
	if err != nil {
		if closeErr := s.sourceUSBChannelClosed(channel); closeErr != nil {
			return closeErr
		}
		logging.Infof("rdp: source stream=%d Xbox 360 USB stopped channel=%d: %v", s.streamID, channel.id, err)
		return s.sendVC(s.dvc, sourceDVCHeader(4, channel.id))
	}
	return nil
}

func (s *sourceSession) sourceUSBChannelClosed(channel *sourceUSBGamepadChannel) error {
	channel.open = false
	if channel == &s.usbGamepad.device {
		s.resetXbox360USBInput()
		return nil
	}
	s.usbGamepad.deviceRequested = false
	return s.closeXbox360USBDevice()
}

func (s *sourceSession) sourceUSBMessage(channel *sourceUSBGamepadChannel, packet []byte) error {
	if len(packet) < 12 {
		return fmt.Errorf("short URBDRC message")
	}
	p := &s.usbGamepad
	iface, message, function := le.Uint32(packet), le.Uint32(packet[4:]), le.Uint32(packet[8:])
	body := packet[12:]
	if !channel.ready {
		logging.Debugf("rdp: source stream=%d Xbox 360 USB URBDRC negotiation channel=%d interface=%#08x message=%d function=%#06x bytes=%d",
			s.streamID, channel.id, iface, message, function, len(body))
	} else if channel == &p.device && !p.messageSeen {
		p.messageSeen = true
		logging.Infof("rdp: source stream=%d Xbox 360 USB Windows replied on device channel interface=%#08x function=%#06x",
			s.streamID, iface, function)
	}
	send := func(fields ...[]byte) error {
		return s.sendVC(s.dvc, join(append([][]byte{sourceDVCHeader(3, channel.id)}, fields...)...))
	}
	switch iface {
	case 0:
		switch function {
		case 1: // RIMCALL_RELEASE on the capability negotiator.
			return nil
		case 0x100: // RIM_EXCHANGE_CAPABILITY_REQUEST
			if len(body) < 4 {
				return fmt.Errorf("short URBDRC capability request: message=%d bytes=%d", message, len(body))
			}
			version := le.Uint32(body)
			logging.Debugf("rdp: source stream=%d Xbox 360 USB URBDRC capabilities channel=%d version=%d bytes=%d", s.streamID, channel.id, version, len(body))
			return send(u32(0), u32(message), u32(min(version, 1)), u32(0))
		}
	case usbProxy | 2:
		switch function {
		case 0x100: // CHANNEL_CREATED
			if len(body) < 12 {
				return fmt.Errorf("short URBDRC channel version: message=%d bytes=%d", message, len(body))
			}
			logging.Debugf("rdp: source stream=%d Xbox 360 USB URBDRC server version channel=%d major=%d minor=%d capabilities=%#x",
				s.streamID, channel.id, le.Uint32(body), le.Uint32(body[4:]), le.Uint32(body[8:]))
			if err := send(usbRequest(3, message, 0x100), u32(1), u32(0), u32(0)); err != nil {
				return err
			}
			channel.version = true
		case 1: // RIMCALL_RELEASE completes the Windows channel notification exchange.
			if !channel.version || channel.ready {
				return nil
			}
			channel.ready = true
			if channel == &p.control {
				s.scheduleXbox360USBFallback()
				return nil
			}
			if err := send(xbox360USBAnnouncement(xbox360USBIdentity)); err != nil {
				return err
			}
			logging.Infof("rdp: source stream=%d Xbox 360 USB fallback announced hardware_id=%s", s.streamID, xbox360HardwareID)
		}
	case usbProxy | usbInterfaceID:
		if channel != &p.device || !channel.ready {
			return fmt.Errorf("URBDRC request before device announcement")
		}
		return s.sourceUSBDeviceRequest(message, function, body)
	}
	return nil
}

func usbRequest(iface, message, function uint32) []byte {
	return join(u32(usbProxy|iface), u32(message), u32(function))
}

func usbWideField(text string) []byte {
	data := driveWide(text, true)
	return join(u32(uint32(len(data)/2)), data)
}

func xbox360USBAnnouncement(identity uuid.UUID) []byte {
	id := identity.String()
	capabilities := join(u32(28), u32(2), u32(0x600), u32(0x200), u32(0), u32(0), u32(0))
	// The redirected bus combines this instance ID with the hardware ID.
	return join(usbRequest(1, 0, 0x101), u32(1), u32(usbInterfaceID),
		usbWideField(id),
		usbWideField(xbox360HardwareID+"&REV_0114\x00"+xbox360HardwareID+"\x00"),
		usbWideField("USB\\Class_FF&SubClass_FF&Prot_FF\x00USB\\Class_FF&SubClass_FF\x00USB\\Class_FF\x00"),
		usbWideField("{"+id+"}"), capabilities)
}

func (s *sourceSession) sourceUSBDeviceRequest(message, function uint32, body []byte) error {
	p := &s.usbGamepad
	send := s.sendXbox360USBCompletion
	switch function {
	case 0x100: // CANCEL_REQUEST
		if len(body) == 4 {
			return s.cancelXbox360USBRead(le.Uint32(body))
		}
	case 0x101: // REGISTER_REQUEST_CALLBACK
		if len(body) < 4 {
			return fmt.Errorf("short URBDRC completion registration: bytes=%d", len(body))
		}
		count := le.Uint32(body)
		if count > uint32((len(body)-4)/4) {
			return fmt.Errorf("truncated URBDRC completion registration: interfaces=%d bytes=%d", count, len(body))
		}
		p.completionReady = count != 0
		if p.completionReady {
			// Windows can send a list of interfaces. The last entry is effective.
			p.completion = le.Uint32(body[4*int(count):]) & 0x3fffffff
			logging.Infof("rdp: source stream=%d Xbox 360 USB Windows registered device I/O interfaces=%d completion=%#08x",
				s.streamID, count, p.completion)
		} else {
			s.resetXbox360USBInput()
		}
	case 0x104: // QUERY_DEVICE_TEXT
		if len(body) != 8 {
			return fmt.Errorf("invalid URBDRC device text request")
		}
		name := "Xbox 360 Controller (AnyKVM)"
		if le.Uint32(body) == 1 {
			name = "AnyKVM RDP USB"
		}
		return send(join(u32(usbStub|usbInterfaceID), u32(message), usbWideField(name), u32(0)))
	case 0x102, 0x103: // IO_CONTROL, INTERNAL_IO_CONTROL
		if !p.completionReady || len(body) < 16 || le.Uint32(body[4:]) != uint32(len(body)-16) {
			return fmt.Errorf("invalid URBDRC I/O control request")
		}
		requestID := le.Uint32(body[len(body)-4:])
		maximum := le.Uint32(body[len(body)-8:])
		var output []byte
		status := usbNotSupported
		switch le.Uint32(body) {
		case 0x220007: // IOCTL_INTERNAL_USB_RESET_PORT
			status = 0
		case 0x220013: // IOCTL_INTERNAL_USB_GET_PORT_STATUS
			if maximum >= 4 {
				output, status = u32(3), 0 // USBD_PORT_ENABLED | USBD_PORT_CONNECTED
			}
		case 0x224000: // IOCTL_TSUSBGD_IOCTL_USBDI_QUERY_BUS_TIME
			if maximum >= 4 && len(body) == 16 {
				output, status = u32(uint32(time.Since(p.busStarted)/time.Millisecond)), 0
			}
		}
		size := u32(uint32(len(output)))
		logging.Debugf("rdp: source stream=%d Xbox 360 USB startup IOCTL message=%d request=%d code=%#08x status=%#08x output_bytes=%d",
			s.streamID, message, requestID, le.Uint32(body), status, len(output))
		return send(join(usbRequest(p.completion, message, 0x100), u32(requestID), u32(status), size, size, output))
	case 0x105, 0x106: // TRANSFER_IN_REQUEST, TRANSFER_OUT_REQUEST
		if !p.completionReady || len(body) < 16 {
			return fmt.Errorf("invalid URBDRC transfer request")
		}
		urbSize := le.Uint32(body)
		if urbSize < 8 || urbSize > uint32(len(body)-8) || uint32(le.Uint16(body[4:])) != urbSize {
			return fmt.Errorf("invalid URBDRC transfer header")
		}
		urbFunction := le.Uint16(body[6:])
		requestID := le.Uint32(body[8:])
		if requestID&0x80000000 != 0 {
			return fmt.Errorf("unexpected unacknowledged URBDRC transfer")
		}
		if !p.transferSeen {
			logging.Infof("rdp: source stream=%d Xbox 360 USB Windows requested URB function=%#04x", s.streamID, urbFunction)
			p.transferSeen = true
		}
		urb := body[12 : 4+urbSize]
		maximum := le.Uint32(body[4+urbSize:])
		request := xbox360USBRequest{p.completion, message, requestID}
		if function == 0x105 && len(body) == int(8+urbSize) {
			switch urbFunction {
			case 0x0000: // URB_FUNCTION_SELECT_CONFIGURATION
				if maximum != 0 {
					break
				}
				if result, ok := s.selectXbox360USBConfiguration(urb); ok {
					logging.Infof("rdp: source stream=%d Xbox 360 USB configuration selected interfaces=%d", s.streamID, le.Uint32(result[4:]))
					return send(request.noData(0, 0, result, 0))
				}
			case 0x0008: // URB_FUNCTION_CONTROL_TRANSFER
				if report := xbox360USBCapabilities(urb, maximum); report != nil {
					logging.Debugf("rdp: source stream=%d Xbox 360 USB capabilities value=%#04x bytes=%d", s.streamID, le.Uint16(urb[10:]), len(report))
					return send(request.data(report))
				}
			case 0x0013: // URB_FUNCTION_GET_STATUS_FROM_DEVICE
				if len(urb) == 4 && maximum >= 2 {
					return send(request.data([]byte{0, 0})) // Bus powered, remote wakeup disabled.
				}
			case 0x0009: // URB_FUNCTION_BULK_OR_INTERRUPT_TRANSFER
				if p.input.configured && len(urb) == 8 && le.Uint32(urb) == xbox360InputPipe && le.Uint32(urb[4:])&1 != 0 && maximum >= xbox360ReportSize {
					return s.queueXbox360USBRead(request)
				}
			}
		}
		if function == 0x106 && urbFunction == 0x0009 && p.input.configured && len(urb) == 8 &&
			le.Uint32(urb) == xbox360OutputPipe && le.Uint32(urb[4:])&1 == 0 && maximum == uint32(len(body))-8-urbSize && maximum <= xbox360PacketSize {
			s.handleXbox360USBOutput(body[8+urbSize:])
			return send(request.noData(0, 0, nil, maximum))
		}
		if function == 0x105 && urbFunction == 0x000b && urbSize == 12 && len(body) == 20 {
			descriptor := xbox360USBDescriptor(body[13], body[12])
			if len(descriptor) != 0 {
				descriptor = descriptor[:min(uint32(len(descriptor)), le.Uint32(body[16:]))]
				result := join(u16(8), u16(0), u32(0))
				logging.Debugf("rdp: source stream=%d Xbox 360 USB startup URB message=%d request=%d function=%#04x descriptor=%d index=%d status=0 output_bytes=%d",
					s.streamID, message, requestID, urbFunction, body[13], body[12], len(descriptor))
				return send(join(usbRequest(p.completion, message, 0x101), u32(requestID), u32(8), result, u32(0), u32(uint32(len(descriptor))), descriptor))
			}
		}
		result := join(u16(8), u16(0), u32(0x80000200)) // USBD_STATUS_INVALID_URB_FUNCTION
		logging.Debugf("rdp: source stream=%d Xbox 360 USB startup URB message=%d request=%d function=%#04x status=%#08x output_bytes=0",
			s.streamID, message, requestID, urbFunction, usbNotSupported)
		return send(join(usbRequest(p.completion, message, 0x102), u32(requestID), u32(uint32(len(result))), result, u32(usbNotSupported), u32(0)))
	case 0x107: // RETRACT_DEVICE
		if len(body) != 4 {
			return fmt.Errorf("invalid URBDRC device retraction")
		}
		return fmt.Errorf("Windows retracted the USB device (reason=%d)", le.Uint32(body))
	}
	return nil
}

func xbox360USBDescriptor(kind, index byte) []byte {
	switch {
	case kind == 1 && index == 0:
		return []byte{18, 1, 0x00, 0x02, 0xff, 0xff, 0xff, 64, 0x5e, 0x04, 0x8e, 0x02, 0x14, 0x01, 1, 2, 0, 1}
	case kind == 2 && index == 0:
		return []byte{
			9, 2, 49, 0, 1, 1, 0, 0x80, 50, // Configuration
			9, 4, 0, 0, 2, 0xff, 0x5d, 1, 0, // Wired controller interface
			17, 0x21, 0, 1, 1, 0x25, 0x81, xbox360ReportSize, 0, 0, 0, 0, 0x13, 0x02, 8, 0, 0, // XInput gamepad descriptor
			7, 5, 0x81, 3, xbox360PacketSize, 0, 4, // Interrupt IN
			7, 5, 0x02, 3, xbox360PacketSize, 0, 8, // Interrupt OUT
		}
	case kind == 3 && index == 0:
		return []byte{4, 3, 0x09, 0x04} // English (United States)
	case kind == 3 && index <= 2:
		name := "AnyKVM"
		if index == 2 {
			name = "Xbox 360 Controller"
		}
		text := driveWide(name, false)
		return append([]byte{byte(len(text) + 2), 3}, text...)
	default:
		return nil
	}
}
