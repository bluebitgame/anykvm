package rdp

// Windows audio redirection also uses the RDPDR initialization sequence.
// Negotiate only the general capability and announce an empty device list.
func (s *sourceSession) handleSourceDevice(p []byte) error {
	if len(p) < 4 || le.Uint16(p) != driveCore {
		return errProtocol
	}
	kind := le.Uint16(p[2:])
	body := p[4:]
	send := func(kind int, data []byte) error { return s.sendVC(s.deviceChannel, drivePDU(kind, data)) }
	switch kind {
	case driveAnnounce:
		if len(body) != 8 || le.Uint16(body) != 1 {
			return errProtocol
		}
		s.deviceMinor = min(le.Uint16(body[2:]), uint16(12))
		if err := send(driveConfirm, join(u16(1), u16(int(s.deviceMinor)), body[4:])); err != nil {
			return err
		}
		name := driveWide("AnyKVM", true)
		return send(driveName, join(u32(1), u32(0), u32(uint32(len(name))), name))
	case driveServerCaps:
		if len(body) < 4 || s.deviceMinor == 0 {
			return errProtocol
		}
		general := join(u16(1), u16(44), u32(2), u32(0), u32(0), u16(1), u16(int(s.deviceMinor)), u32(0), u32(0), u32(0), u32(0), u32(0), u32(0))
		return send(driveClientCaps, join(u16(1), u16(0), general))
	case driveConfirm:
		if len(body) != 8 {
			return errProtocol
		}
		return send(driveDevices, u32(0))
	case driveLoggedOn:
		return send(driveDevices, u32(0))
	}
	return nil
}
