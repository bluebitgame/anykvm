package rdp

import (
	"bytes"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func TestTransparentGraphicsCapabilitiesAndCommands(t *testing.T) {
	for _, parts := range []bool{false, true} {
		t.Run(map[bool]string{false: "flat", true: "command-parts"}[parts], func(t *testing.T) {
			testTransparentGraphicsCapabilitiesAndCommands(t, parts)
		})
	}
}

func testTransparentGraphicsCapabilitiesAndCommands(t *testing.T, commandParts bool) {
	// Preserve unknown versions, nonstandard lengths and extension bytes too.
	caps := join(u16(3), u32(0x80105), u32(4), u32(2),
		u32(0xa0100), u32(16), make([]byte, 16),
		u32(0xb0900), u32(7), []byte{0xfe, 0xdc, 0xba, 0x98, 3, 2, 1})
	if err := validateGraphicsCapabilities(caps); err != nil {
		t.Fatal(err)
	}
	options := capture.RDPGFXOptions{Capabilities: caps, CommandParts: commandParts}
	s := relayTestSource(relayTestOptions(codecPlanar))
	s.graphicsOptions = &options
	conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
	s.conn, s.dvc, s.gfxChannelID = conn, 1004, gfxChannel
	if err := s.advertiseSourceGraphics(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(conn.data.Bytes(), gfxPDU(0x12, caps)) {
		t.Fatal("viewer capabilities were filtered or rewritten")
	}
	confirm := gfxPDU(0x13, join(u32(0xb0900), u32(7), []byte{0xfe, 0xdc, 0xba, 0x98, 3, 2, 1}))
	if err := s.handleSourceGFX(confirm); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	if !bytes.Equal(join(append([][]byte{f.Data}, f.RDPGFXParts...)...), confirm) {
		t.Fatal("upstream confirmation changed")
	}
	viewer := channelTestClient()
	output := &dvcRecordingConn{}
	viewer.conn, viewer.relayOptions, viewer.sent, viewer.suspendAck = output, options, 0, true
	var relay graphicsRelay
	if err := relay.send(viewer, bridge.Frame{Format: f.Format, RDPStreamID: f.RDPStreamID, Width: f.Width, Height: f.Height, Data: f.Data, RDPGFXParts: f.RDPGFXParts}); err != nil {
		t.Fatal(err)
	}
	f.Release()
	if !bytes.Contains(output.data.Bytes(), confirm) {
		t.Fatal("listener synthesized a local confirmation")
	}
	output.data.Reset()
	// AVC444 and a future command pass without a local decoder or codec list.
	wire := relayTestWire(displayCodec(0xf), []byte{1, 2, 3})
	store := gfxPDU(6, join(u16(1), make([]byte, 8), u16(7), u16(0), u16(0), u16(8), u16(8)))
	load := gfxPDU(7, join(u16(7), u16(1), u16(1), u16(4), u16(4)))
	future := gfxPDU(0x4321, []byte{9, 8, 7})
	packet := join(graphicsStartFrame(901, time.Now()), wire, store, load, future, gfxPDU(0xc, u32(901)))
	if err := s.handleSourceGFX(packet); err != nil {
		t.Fatal(err)
	}
	f = <-s.frames
	defer f.Release()
	if !bytes.Equal(packet, join(append([][]byte{f.Data}, f.RDPGFXParts...)...)) || s.decoder != nil {
		t.Fatal("source interfered with encoded graphics")
	}
	if commandParts && (len(f.Data) != 0 || len(f.RDPGFXParts) != 6 || &f.RDPGFXParts[1][0] != &packet[16]) {
		t.Fatal("transparent frame copied its command payload")
	}
	if err := relay.send(viewer, bridge.Frame{Format: f.Format, RDPStreamID: f.RDPStreamID, Width: f.Width, Height: f.Height, Data: f.Data, RDPGFXParts: f.RDPGFXParts}); err != nil {
		t.Fatal(err)
	}
	var graphics []byte
	for _, p := range recordedDVC(t, output) {
		if len(p) < 2 {
			t.Fatal("missing DVC payload")
		}
		data, err := (&zgfxDecoder{}).decode(p[2:])
		if err != nil {
			t.Fatal(err)
		}
		graphics = append(graphics, data...)
	}
	for _, unchanged := range [][]byte{wire, store, load, future, gfxPDU(0xc, u32(1))} {
		if !bytes.Contains(graphics, unchanged) {
			t.Fatalf("command changed or frame ID was not mapped: %x", unchanged)
		}
	}
	output.data.Reset()
	if err := relay.clear(viewer); err != nil || !bytes.Contains(output.data.Bytes(), gfxPDU(8, u16(7))) {
		t.Fatal("upstream switch retained a cache entry", err)
	}
}

func TestSourceGraphicsCacheRelayValidation(t *testing.T) {
	store := gfxPDU(6, join(u16(1), make([]byte, 8), u16(7), u16(0), u16(0), u16(8), u16(8)))
	load := gfxPDU(7, join(u16(7), u16(1), u16(1), u16(4), u16(4)))
	for _, tc := range []struct {
		name     string
		commands []byte
		valid    bool
	}{
		{"store-load-evict", join(store, load, gfxPDU(8, u16(7))), true},
		{"missing-entry", load, false},
		{"evicted-entry", join(store, gfxPDU(8, u16(7)), load), false},
		{"outside-surface", join(store, gfxPDU(7, join(u16(7), u16(1), u16(1), u16(63), u16(4)))), false},
		{"truncated-store", gfxPDU(6, []byte{0, 1}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := relayTestSource(relayTestOptions(codecPlanar))
			err := s.handleSourceGFX(join(graphicsReset(64, 48), graphicsStartFrame(1, time.Now()), tc.commands, gfxPDU(0xc, u32(1))))
			if (err == nil) != tc.valid {
				t.Fatal(err)
			}
		})
	}
}
