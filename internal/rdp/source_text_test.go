package rdp

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
	"unicode/utf16"

	"anykvm/internal/hid"
)

type textWireEvent struct{ kind, flags, code uint16 }

func readTextWire(t *testing.T, conn *dvcRecordingConn) []textWireEvent {
	t.Helper()
	var events []textWireEvent
	for conn.data.Len() != 0 {
		packet, fast, err := readPacket(&conn.data)
		if err != nil || fast || len(packet) < 10 {
			t.Fatal("invalid input envelope", err)
		}
		_, p, err := takePer(packet[9:])
		if err != nil || len(p) != 34 || p[14] != 28 || le.Uint16(p[18:]) != 1 {
			t.Fatal("invalid input PDU", err)
		}
		e := p[22:]
		events = append(events, textWireEvent{le.Uint16(e[4:]), le.Uint16(e[6:]), le.Uint16(e[8:])})
	}
	return events
}

func TestRDPServerUnicodePreservesInputTypes(t *testing.T) {
	for _, path := range []string{"slow", "fast"} {
		for _, force := range []bool{false, true} {
			conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
			s := &sourceSession{conn: conn, opts: SourceOptions{}}
			client := &SourceClient{s: s}
			input := inputState{forceUnicodeScancodes: force}
			input.activate(client)
			send := func(units []uint16, release bool) error {
				if path == "fast" {
					return input.fast(fastUnicode(units, release))
				}
				return input.slow(slowUnicode(units, release))
			}
			if err := input.key(0x30, 0); err != nil {
				t.Fatal(err)
			} // Physical B.
			if err := input.key(0x30, 0x8000); err != nil {
				t.Fatal(err)
			}
			if err := send([]uint16{'A'}, false); err != nil {
				t.Fatal(err)
			}
			if err := send([]uint16{'A'}, true); err != nil {
				t.Fatal(err)
			}
			want := []textWireEvent{{4, 0, 0x30}, {4, 0x8000, 0x30}}
			if force {
				want = append(want, textWireEvent{4, 0, 0x2a}, textWireEvent{4, 0, 0x1e}, textWireEvent{4, 0x8000, 0x1e}, textWireEvent{4, 0x8000, 0x2a})
			} else {
				want = append(want, textWireEvent{5, 0, 'A'}, textWireEvent{5, 0x8000, 'A'})
			}
			if got := readTextWire(t, conn); !reflect.DeepEqual(got, want) {
				t.Fatalf("force=%t events=%v want=%v", force, got, want)
			}
			// Unmapped BMP and supplementary Unicode retain every original event in both modes.
			units := utf16.Encode([]rune("\u4e2d\uff21\uff01\uff0c\U0001f600"))
			var expected []textWireEvent
			for _, release := range []bool{false, true} {
				if err := send(units, release); err != nil {
					t.Fatal(err)
				}
				flags := uint16(0)
				if release {
					flags = 0x8000
				}
				for _, unit := range units {
					expected = append(expected, textWireEvent{5, flags, unit})
				}
			}
			if got := readTextWire(t, conn); !reflect.DeepEqual(got, expected) {
				t.Fatalf("Unicode fallback changed UTF-16 events: force=%t path=%s got=%v", force, path, got)
			}

		}
	}
}

func TestRDPServerUnicodeForcedMappingAndHeldKeys(t *testing.T) {
	conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
	s := &sourceSession{conn: conn, opts: SourceOptions{}}
	c := &SourceClient{s: s}
	input := inputState{hid: c, forceUnicodeScancodes: true}
	send := func(text string) {
		t.Helper()
		for _, r := range text {
			for _, unit := range utf16.Encode([]rune{r}) {
				if err := input.unicodeKey(unit, false); err != nil {
					t.Fatal(err)
				}
				if err := input.unicodeKey(unit, true); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	send("aA! \t")
	want := []textWireEvent{{4, 0, 0x1e}, {4, 0x8000, 0x1e}, {4, 0, 0x2a}, {4, 0, 0x1e}, {4, 0x8000, 0x1e}, {4, 0x8000, 0x2a},
		{4, 0, 0x2a}, {4, 0, 2}, {4, 0x8000, 2}, {4, 0x8000, 0x2a}, {4, 0, 0x39}, {4, 0x8000, 0x39}, {4, 0, 0x0f}, {4, 0x8000, 0x0f}}
	if got := readTextWire(t, conn); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	for _, text := range []string{"\u4e2d", "\uff21\uff01", "\u00e9", "\U0001f600"} {
		send(text)
		var want []textWireEvent
		for _, unit := range utf16.Encode([]rune(text)) {
			want = append(want, textWireEvent{5, 0, unit}, textWireEvent{5, 0x8000, unit})
		}
		if got := readTextWire(t, conn); !reflect.DeepEqual(got, want) {
			t.Fatal("unmapped Unicode was dropped or changed", got)
		}
	}
	if err := input.key(0x36, 0); err != nil {
		t.Fatal(err)
	}
	if err := input.key(0x1e, 0); err != nil {
		t.Fatal(err)
	}
	readTextWire(t, conn)
	before := input.keys
	send("a!")
	if input.keys != before || s.keys != before {
		t.Fatal("physical key/modifier state changed")
	}
	for _, event := range readTextWire(t, conn) {
		if event.kind != 4 {
			t.Fatal("forced mode sent Unicode")
		}
	}
	send("\u4e2d\uff01\U0001f600")
	if input.keys != before || s.keys != before {
		t.Fatal("Unicode fallback changed held keys/modifiers")
	}
	for _, event := range readTextWire(t, conn) {
		if event.kind != 5 {
			t.Fatal("unmapped Unicode became a physical key")
		}
	}
	for r := rune(0x20); r <= 0x7e; r++ {
		send(string(r))
		events := readTextWire(t, conn)
		if len(events) < 2 {
			t.Fatalf("ASCII U+%04X missing", r)
		}
		for _, event := range events {
			if event.kind != 4 {
				t.Fatal("ASCII mapping leaked Unicode")
			}
		}
	}
}

type failingTextConn struct {
	dvcRecordingConn
	writes int
}

func (c *failingTextConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == 2 {
		return 0, errors.New("injected text write failure")
	}
	return c.data.Write(p)
}

func TestRDPServerUnicodeRestoresTemporaryShiftOnFailure(t *testing.T) {
	conn := &failingTextConn{dvcRecordingConn: dvcRecordingConn{Conn: sourceDiscardConn{}}}
	s := &sourceSession{conn: conn, opts: SourceOptions{}}
	input := inputState{hid: &SourceClient{s: s}, forceUnicodeScancodes: true}
	if err := input.unicodeKey('A', false); err == nil {
		t.Fatal("write failure was ignored")
	}
	if s.keys[0xe1] || s.keys[0x04] || input.keys != s.keys {
		t.Fatal("temporary input state remained held")
	}
	want := []textWireEvent{{4, 0, 0x2a}, {4, 0x8000, 0x1e}, {4, 0x8000, 0x2a}}
	if got := readTextWire(t, &conn.dvcRecordingConn); !reflect.DeepEqual(got, want) {
		t.Fatal("temporary Shift was not released", got)
	}
}

func TestSourceTextNormalCommittedText(t *testing.T) {
	conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
	c := &SourceClient{s: &sourceSession{conn: conn}}
	if err := c.SendText("A中😀"); err != nil {
		t.Fatal(err)
	}
	if err := c.SendText(string([]byte{0xff})); !errors.Is(err, hid.ErrTextUnsupported) {
		t.Fatal("invalid UTF-8 accepted", err)
	}
	var got []uint16
	for _, event := range readTextWire(t, conn) {
		if event.kind != 5 {
			t.Fatal("committed Unicode became a physical key")
		}
		if event.flags == 0 {
			got = append(got, event.code)
		}
	}
	if !reflect.DeepEqual(got, utf16.Encode([]rune("A中😀"))) {
		t.Fatal(got)
	}
	// Normal raw Unicode keeps direction and value even with modifiers held.
	c.s.keys[0xe0] = true
	if err := c.SendUnicodeKey('a', true); err != nil {
		t.Fatal(err)
	}
	if got := readTextWire(t, conn); !reflect.DeepEqual(got, []textWireEvent{{5, 0x8000, 'a'}}) {
		t.Fatal(got)
	}
	if !c.s.keys[0xe0] || !bytes.Equal(conn.data.Bytes(), nil) {
		t.Fatal("physical modifier changed")
	}
}
