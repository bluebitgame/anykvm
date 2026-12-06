package rdp

import (
	"bytes"
	"context"
	"testing"
	"time"

	"anykvm/internal/hid"
	"anykvm/internal/rdpext"
)

func waitXbox360Fallback(t *testing.T, s *sourceSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	packet, ok := s.graphicsQueue.take(ctx.Done())
	if !ok || !packet.usbGamepadFallback {
		t.Fatal("missing USB fallback event")
	}
	if err := s.requestXbox360USBDevice(); err != nil {
		t.Fatal(err)
	}
}

func TestXbox360USBEnumeration(t *testing.T) {
	conn := &dvcRecordingConn{}
	s := &sourceSession{conn: conn, dvc: 1004, user: 1002, dvcVersion: 2, graphicsQueue: newSourcePacketQueue()}
	defer s.stopXbox360USBFallbackTimer()
	input := func(cmd byte, id uint32, data []byte) {
		t.Helper()
		if err := s.handleSourceDVC(join(sourceDVCHeader(cmd, id), data)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(cmd byte, id uint32) []byte {
		t.Helper()
		packet, fast, err := readPacket(&conn.data)
		if err != nil || fast || len(packet) < 10 {
			t.Fatalf("invalid RDP packet: %v", err)
		}
		_, payload, err := takePer(packet[9:])
		header := sourceDVCHeader(cmd, id)
		if err != nil || len(payload) < 8 || !bytes.HasPrefix(payload[8:], header) {
			t.Fatalf("wrong DVC packet: %x, error=%v", payload, err)
		}
		return payload[8+len(header):]
	}
	want := func(cmd byte, id uint32, expected []byte) {
		t.Helper()
		if got := read(cmd, id); !bytes.Equal(got, expected) {
			t.Fatalf("DVC %d: got %x, want %x", id, got, expected)
		}
	}
	input(1, 20, []byte("URBDRC\x00"))
	want(1, 20, u32(0xc0000001))
	s.gameStreamInput = true
	input(1, 20, []byte("URBDRC\x00"))
	want(1, 20, u32(0))
	input(3, 20, join(u32(0), u32(91), u32(0x100), u32(2), u32(0)))
	want(3, 20, join(u32(0), u32(91), u32(1), u32(0)))
	input(3, 20, join(u32(0), u32(92), u32(1)))
	version := join(u32(1), u32(0), u32(0))
	input(3, 20, join(u32(0x40000002), u32(92), u32(0x100), version))
	want(3, 20, join(u32(0x40000003), u32(92), u32(0x100), version))
	if conn.data.Len() != 0 {
		t.Fatal("device channel requested before Windows finished negotiation")
	}
	input(3, 20, join(u32(0x40000002), u32(93), u32(1)))
	if conn.data.Len() != 0 {
		t.Fatal("USB fallback did not allow time for the native gamepad hello")
	}
	waitXbox360Fallback(t, s)
	want(3, 20, join(u32(0x40000001), u32(5), u32(0x100)))
	input(1, 21, []byte("URBDRC\x00"))
	want(1, 21, u32(0))
	input(3, 21, join(u32(0x40000002), u32(93), u32(0x100), version))
	want(3, 21, join(u32(0x40000003), u32(93), u32(0x100), version))
	input(3, 21, join(u32(0x40000002), u32(94), u32(1)))
	announcement := read(3, 21)
	instanceID := driveWide(xbox360USBIdentity.String(), true)
	if !bytes.HasPrefix(announcement, join(u32(0x40000001), u32(0), u32(0x101), u32(1), u32(5), u32(37), instanceID)) ||
		!bytes.Contains(announcement, driveWide("USB\\VID_045E&PID_028E&REV_0114\x00USB\\VID_045E&PID_028E\x00", true)) {
		t.Fatalf("invalid USB instance or hardware ID in announcement: %x", announcement)
	}

	input(3, 21, join(u32(0x40000005), u32(94), u32(0x101), u32(2), u32(28), u32(29)))
	request := join(u32(12), u16(12), u16(0x0b), u32(301), []byte{0, 1, 0, 0}, u32(12))
	input(3, 21, join(u32(0x40000005), u32(95), u32(0x105), request))
	descriptor := []byte{18, 1, 0, 2, 0xff, 0xff, 0xff, 64, 0x5e, 0x04, 0x8e, 0x02}
	want(3, 21, join(u32(0x4000001d), u32(95), u32(0x101), u32(301), u32(8), u16(8), u16(0), u32(0), u32(0), u32(12), descriptor))

	input(3, 21, join(u32(0x40000005), u32(96), u32(0x103), u32(0x224000), u32(0), u32(4), u32(302)))
	busTime := read(3, 21)
	if len(busTime) != 32 || !bytes.Equal(busTime[:28], join(u32(0x4000001d), u32(96), u32(0x100), u32(302), u32(0), u32(4), u32(4))) {
		t.Fatalf("invalid bus time completion: %x", busTime)
	}
	transfer := func(message, id uint32, function uint16, data []byte, maximum uint32) {
		size := 8 + len(data)
		input(3, 21, join(u32(0x40000005), u32(message), u32(0x105), u32(uint32(size)), u16(size), u16(int(function)), u32(id), data, u32(maximum)))
	}
	transfer(97, 303, 0x0013, u32(0), 2)
	want(3, 21, join(u32(0x4000001d), u32(97), u32(0x101), u32(303), u32(8), u16(8), u16(0), u32(0), u32(0), u32(2), u16(0)))
	// Windows sets the four reserved bytes in the configuration and interface
	// headers arbitrarily. The two pipe structures carry the requested sizes.
	pipe := join(u32(0), u32(0xffffffff), u32(0))
	info := join(u16(36), u16(2), []byte{0, 0, 0x46, 0}, u32(2), pipe, pipe)
	transfer(98, 304, 0, join([]byte{1, 0, 0x6f, 0}, u32(1), info, xbox360USBDescriptor(2, 0)), 0)
	selected := read(3, 21)
	if len(selected) != 100 || le.Uint32(selected[8:]) != 0x102 || le.Uint32(selected[20+4:]) != 0 ||
		le.Uint32(selected[32:]) != 1 || le.Uint32(selected[60:]) != xbox360InputPipe || le.Uint32(selected[80:]) != xbox360OutputPipe {
		t.Fatalf("invalid configuration completion: %x", selected)
	}
	capabilities := func(id uint32, value, length uint16, data []byte) {
		t.Helper()
		setup := join(u32(0), u32(11), []byte{0xc1, 1}, u16(int(value)), u16(0), u16(int(length)))
		transfer(id, id, 0x0008, setup, uint32(length))
		want(3, 21, (xbox360USBRequest{29, id, id}).data(data))
	}
	capabilities(201, 0x0100, 20, []byte{0, 20, 0xff, 0xf7, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
		0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 1, 0})
	capabilities(202, 0, 8, []byte{0, 8, 0, 0xff, 0xff, 0, 0, 0})
	capabilities(203, 0, 4, []byte{0, 8, 0, 0xff})
	var feedback []hid.GamepadVibration
	s.gamepadFeedback = func(v hid.GamepadVibration) bool {
		feedback = append(feedback, v)
		return true
	}
	output := func(id uint32, report []byte) {
		t.Helper()
		urb := join(u16(16), u16(9), u32(id), u32(xbox360OutputPipe), u32(0))
		input(3, 21, join(u32(0x40000005), u32(id), u32(0x106), u32(16), urb, u32(uint32(len(report))), report))
		want(3, 21, (xbox360USBRequest{29, id, id}).noData(0, 0, nil, uint32(len(report))))
	}
	output(204, []byte{1, 3, 2}) // LED command
	output(205, []byte{0, 8, 0, 0x80, 0xff, 0, 0, 0})
	output(206, []byte{0, 8, 0, 0, 0, 0, 0, 0})
	output(207, []byte{0, 8, 0, 0, 1, 0, 0, 0})
	if len(feedback) != 3 || feedback[0] != (hid.GamepadVibration{Left: 0x8080, Right: 0xffff}) ||
		feedback[1] != (hid.GamepadVibration{}) || feedback[2] != (hid.GamepadVibration{Right: 0x0101}) {
		t.Fatalf("invalid controller feedback: %+v", feedback)
	}
	interrupt := join(u32(xbox360InputPipe), u32(3))
	transfer(99, 305, 0x0009, interrupt, 32)
	neutral := [xbox360ReportSize]byte{0, xbox360ReportSize}
	want(3, 21, (xbox360USBRequest{29, 99, 305}).data(neutral[:]))
	transfer(100, 306, 0x0009, interrupt, 32)
	if conn.data.Len() != 0 {
		t.Fatal("idle interrupt IN was completed before controller input")
	}
	if err := s.updateXbox360USBInput(hid.GamepadReport{Connected: true, Buttons: 0x1000, LX: -5}); err != nil {
		t.Fatal(err)
	}
	pressed := [xbox360ReportSize]byte{0, xbox360ReportSize, 0, 0x10, 0, 0, 0xfb, 0xff}
	want(3, 21, (xbox360USBRequest{29, 100, 306}).data(pressed[:]))
	transfer(101, 307, 0x0009, interrupt, 32)
	input(3, 21, join(u32(0x40000005), u32(102), u32(0x100), u32(307)))
	want(3, 21, (xbox360USBRequest{29, 101, 307}).noData(0xc0010000, 0, nil, 0))
	transfer(103, 308, 0x0009, interrupt, 32)
	if err := s.updateXbox360USBInput(hid.GamepadReport{}); err != nil {
		t.Fatal(err)
	}
	want(3, 21, (xbox360USBRequest{29, 103, 308}).data(neutral[:]))

	input(3, 21, join(u32(0x40000005), u32(96), u32(0x107), u32(1)))
	want(4, 21, nil)
	if len(feedback) != 4 || feedback[3] != (hid.GamepadVibration{}) {
		t.Fatalf("device retraction did not stop rumble: %+v", feedback)
	}
	if !s.usbGamepad.control.open || s.usbGamepad.device.open || conn.data.Len() != 0 {
		t.Fatal("device retraction affected the control channel")
	}
}

type usbGamepadRecordingConn struct {
	sourceDiscardConn
	writes chan []byte
}

func (c usbGamepadRecordingConn) Write(p []byte) (int, error) {
	c.writes <- bytes.Clone(p)
	return len(p), nil
}

func TestGameStreamGamepadPrefersNative(t *testing.T) {
	for _, test := range []struct {
		name                  string
		deviceOpen, supported bool
	}{
		{"native arrives during startup", false, true},
		{"native arrives after USB enumeration", true, true},
		{"native channel has no controller capability", false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := usbGamepadRecordingConn{writes: make(chan []byte, 16)}
			s := &sourceSession{conn: conn, dvc: 1004, user: 1002, dvcVersion: 2, gameStreamInput: true, done: make(chan struct{}), graphicsQueue: newSourcePacketQueue()}
			defer close(s.done)
			defer s.stopXbox360USBFallbackTimer()
			s.usbGamepad.control = sourceUSBGamepadChannel{id: 20, open: true, known: true, ready: true}
			if test.deviceOpen {
				s.usbGamepad.device = sourceUSBGamepadChannel{id: 21, open: true, known: true, ready: true}
				s.usbGamepad.input.configured = true
			}
			s.scheduleXbox360USBFallback()

			input := func(command byte, payload []byte) {
				t.Helper()
				if err := s.handleSourceDVC(join(sourceDVCHeader(command, 22), payload)); err != nil {
					t.Fatal(err)
				}
			}
			want := func(command byte, id uint32, payload []byte) {
				t.Helper()
				select {
				case wire := <-conn.writes:
					packet, fast, err := readPacket(bytes.NewReader(wire))
					expected := join(sourceDVCHeader(command, id), payload)
					if err != nil || fast || !bytes.HasSuffix(packet, expected) {
						t.Fatalf("invalid DVC packet %x, want suffix %x, error=%v", packet, expected, err)
					}
				case <-time.After(time.Second):
					t.Fatal("missing DVC write")
				}
			}
			input(1, []byte(rdpext.GamepadChannelName+"\x00"))
			want(1, 22, u32(0))
			caps, slots := uint32(0), uint16(0)
			if test.supported {
				caps, slots = rdpext.Controllers, 1
			}
			input(3, rdpext.Hello(rdpext.ServerHello, caps, slots))
			if test.deviceOpen {
				want(4, 21, nil)
			}
			want(3, 22, rdpext.Hello(rdpext.ClientHello, caps, slots))
			if s.usbGamepad.device.open || s.usbGamepad.native != test.supported {
				t.Fatal("wrong controller transport selected")
			}
			if test.supported {
				if !test.deviceOpen {
					waitXbox360Fallback(t, s)
				}
				if s.usbGamepad.deviceRequested {
					t.Fatal("USB requested while native controllers were available")
				}
				input(4, nil)
			}
			waitXbox360Fallback(t, s)
			if !s.usbGamepad.deviceRequested {
				t.Fatal("USB not requested after native controllers became unavailable")
			}
		})
	}
}
