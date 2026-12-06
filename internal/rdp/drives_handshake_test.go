package rdp

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"testing"
)

func TestDriveAndroidCapabilityCount(t *testing.T) {
	// Captured from Android Windows App: five complete sets with a count of four.
	body, err := hex.DecodeString("0400000001002c0002000000000000000000000001000c00ff3f000000000000070000000200000000000000000000000400080002000000020008000100000003000800010000000500080001000000")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		body  []byte
		valid bool
	}{
		{"android", body, true},
		{"accurate_count", join(u16(5), body[2:]), true},
		{"truncated_header", body[:len(body)-1], false},
		{"trailing_byte", join(body, []byte{0}), false},
		{"two_extra_sets", join(body, u16(6), u16(8), u32(1)), false},
		{"missing_set", join(u16(6), body[2:]), false},
		{"oversized_count", join(u16(33), body[2:]), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, _ := driveRPCTestClient()
			c.drives.devices = make(map[uint32]*redirectedDrive)
			c.drives.confirmed, c.drives.named = true, true
			c.drives.minor = 12
			t.Cleanup(func() {
				close(c.done)
				c.closeDrives()
				c.s.wg.Wait()
			})
			err := c.handleDrivePDU(drivePDU(driveClientCaps, tc.body))
			if !tc.valid {
				if !errors.Is(err, errProtocol) || c.drives.capable || c.drives.server != nil {
					t.Fatalf("malformed capabilities accepted: %v", err)
				}
				return
			}
			if err != nil || !c.drives.capable || c.drives.url == "" {
				t.Fatalf("Android capabilities did not expose storage: %v", err)
			}
			incoming := drivePDU(driveDevices, join(u32(1), u32(8), u32(42), []byte{'P', 'h', 'o', 'n', 'e', 0, 0, 0}, u32(0)))
			if err := c.handleDrivePDU(incoming); err != nil || len(c.drives.devices) != 1 {
				t.Fatalf("Android storage announcement failed: %v", err)
			}
		})
	}
}

func TestDriveChannelFailurePreservesDesktop(t *testing.T) {
	c, conn, dev := driveRPCTestClient()
	c.ready = true
	call := &driveCall{device: dev, reply: make(chan driveResult, 1)}
	c.drives.pending[1] = call
	if err := c.handleDriveChannel([]byte{1}); err != nil {
		t.Fatalf("optional channel failure terminated desktop: %v", err)
	}
	if !c.ready || !c.drives.closed {
		t.Fatal("desktop should remain ready with filesystem redirection closed")
	}
	select {
	case <-c.done:
		t.Fatal("desktop disconnected")
	default:
	}
	if result := <-call.reply; !errors.Is(result.err, net.ErrClosed) {
		t.Fatalf("pending filesystem call was not cancelled: %v", result.err)
	}
	if err := c.handleDriveChannel([]byte{1}); err != nil || len(conn.packets) != 0 {
		t.Fatal("closed filesystem channel should ignore subsequent input")
	}
}

func TestDriveLegacySharedStorage(t *testing.T) {
	p := newDrivePeerVersion(t, 3, false, nil, 2)
	status, body := p.request(t, "GET", "c/你好.txt", nil, nil)
	if status != 200 || string(body) != "hello client" {
		t.Fatalf("legacy redirected storage read: status=%d body=%q", status, body)
	}
}

func TestDriveHandshakeWithoutMappedDrives(t *testing.T) {
	for _, minor := range []int{2, 5, 10, 12} {
		for _, logged := range []bool{false, true} {
			t.Run(fmt.Sprintf("minor=%d/logged=%t", minor, logged), func(t *testing.T) {
				conn := &pointerRecordingConn{packets: make(chan []byte, 16)}
				c := &client{
					s:    &Server{cfg: Config{DriveRedirection: DriveRedirectionOptions{Permissions: 3}}},
					conn: conn, done: make(chan struct{}), data: clientData{drives: 1006}, logonSessionID: 7,
				}
				t.Cleanup(func() {
					close(c.done)
					c.closeDrives()
					c.s.wg.Wait()
				})
				expect := func(kind int) {
					t.Helper()
					select {
					case packet := <-conn.packets:
						wire, fast, err := readPacket(bytes.NewReader(packet))
						if err != nil || fast || len(wire) < 9 || be.Uint16(wire[6:]) != c.data.drives {
							t.Fatalf("invalid static-channel packet: %x (%v)", wire, err)
						}
						n, payload, err := takePer(wire[9:])
						if err != nil || n != len(payload) || len(payload) < 12 ||
							le.Uint32(payload) != uint32(len(payload)-8) || le.Uint32(payload[4:])&3 != 3 ||
							le.Uint16(payload[8:]) != driveCore || int(le.Uint16(payload[10:])) != kind {
							t.Fatalf("expected RDPDR PDU %#x, got %x (%v)", kind, payload, err)
						}
					default:
						t.Fatalf("missing RDPDR PDU %#x", kind)
					}
				}
				incoming := func(kind int, body []byte) {
					t.Helper()
					p := drivePDU(kind, body)
					if err := c.handleDriveVC(join(u32(uint32(len(p))), u32(3), p)); err != nil {
						t.Fatalf("RDPDR PDU %#x rejected: %v", kind, err)
					}
				}
				if err := c.startDrives(); err != nil {
					t.Fatal(err)
				}
				expect(driveAnnounce)
				incoming(driveConfirm, join(u16(1), u16(minor), u32(7)))
				name := driveWide("iPhone", true)
				incoming(driveName, join(u32(1), u32(0), u32(uint32(len(name))), name))
				if minor >= 5 {
					expect(driveServerCaps)
				}
				expect(driveConfirm)
				flags := uint32(3)
				if logged {
					flags |= 4
				}
				// A client can negotiate the shared RDPDR channel without a
				// drive capability or any devices selected for redirection.
				general := join(u16(1), u16(44), u32(2), make([]byte, 20), u32(flags), make([]byte, 12))
				if minor >= 5 {
					incoming(driveClientCaps, join(u16(1), u16(0), general))
					if logged {
						expect(driveLoggedOn)
					}
				}
				incoming(driveDevices, u32(0))
				if !c.drives.capable || len(c.drives.devices) != 0 || c.drives.server != nil || c.drives.url != "" {
					t.Fatal("empty device negotiation should finish without exposing WebDAV")
				}
				if len(conn.packets) != 0 {
					t.Fatal("unexpected traffic after empty device negotiation")
				}
			})
		}
	}
}
