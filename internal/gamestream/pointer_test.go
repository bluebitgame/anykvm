//go:build cgo

package gamestream

import (
	"anykvm/internal/bridge"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
)

type pointerTestHID struct {
	testHID
	target    *int
	mode      string
	available bool
}

func (h *pointerTestHID) PointerInputPolicy() (any, string) { return h.target, h.mode }
func (h *pointerTestHID) RDPRelativeMouseAvailable() bool   { return h.available }

func absolutePointerPacket(x, y, w, h int) []byte {
	p := make([]byte, 18)
	binary.BigEndian.PutUint32(p, 14)
	binary.LittleEndian.PutUint32(p[4:], 5)
	for offset, value := range map[int]int{8: x, 10: y, 14: w - 1, 16: h - 1} {
		binary.BigEndian.PutUint16(p[offset:], uint16(value))
	}
	return p
}

func TestPointerTargetPolicy(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		available bool
		want      []string
	}{
		{"absolute", true, []string{"abs:8191,24575", "abs:11468,18021", "abs:14745,19660"}},
		{"auto", true, []string{"abs:8191,24575", "rel:10,-20", "abs:14745,19660"}},
		{"relative", true, []string{"rel:10,-20"}},
		{"relative", false, []string{"abs:8191,24575", "abs:11468,18021", "abs:14745,19660"}},
		{"auto", false, []string{"abs:8191,24575", "abs:11468,18021", "abs:14745,19660"}},
	} {
		t.Run(tc.mode+"/"+map[bool]string{true: "native", false: "fallback"}[tc.available], func(t *testing.T) {
			h := &pointerTestHID{target: new(int), mode: tc.mode, available: tc.available}
			i := inputState{hid: h, active: true, sourceW: 101, sourceH: 101, outputW: 101, outputH: 101}
			for _, p := range [][]byte{absolutePointerPacket(25, 75, 101, 101), relativePacket(10, -20), absolutePointerPacket(45, 60, 101, 101)} {
				if err := i.handle(p); err != nil {
					t.Fatal(err)
				}
			}
			if !reflect.DeepEqual(h.events, tc.want) {
				t.Fatalf("events=%v want=%v", h.events, tc.want)
			}
		})
	}
}

func TestPointerLocalBridgeTargetPriority(t *testing.T) {
	for _, mode := range []string{"", "absolute", "auto"} {
		t.Run(mode, func(t *testing.T) {
			h := &testHID{}
			b := bridge.NewBridge([]*bridge.MachineSession{{HID: h, MouseMode: mode}}, "", 30, 0, 0)
			i := inputState{hid: b, pointerPolicy: b, active: true, sourceW: 101, sourceH: 101, outputW: 101, outputH: 101}
			for _, p := range [][]byte{absolutePointerPacket(25, 75, 101, 101), relativePacket(10, -20)} {
				if err := i.handle(p); err != nil {
					t.Fatal(err)
				}
			}
			want := []string{"abs:8191,24575", "abs:11468,18021"}
			if mode == "auto" {
				want[1] = "rel:10,-20"
			}
			if !reflect.DeepEqual(h.events, want) {
				t.Fatalf("Target=%q events=%v want=%v", mode, h.events, want)
			}
		})
	}
}

func TestPointerTouchscreenAndRelativeAnchors(t *testing.T) {
	h := &pointerTestHID{target: new(int), mode: "auto", available: true}
	i := inputState{hid: h, active: true, sourceW: 1001, sourceH: 501, outputW: 1001, outputH: 501}
	send := func(p []byte) {
		t.Helper()
		if err := i.handle(p); err != nil {
			t.Fatal(err)
		}
	}
	send(absolutePointerPacket(250, 100, 1001, 501))
	send(absolutePointerPacket(750, 400, 1001, 501))
	if !reflect.DeepEqual(h.events, []string{"abs:8191,6553", "abs:24575,26213"}) {
		t.Fatal(h.events)
	}
	h.mode = "relative"
	send(absolutePointerPacket(250, 100, 1001, 501)) // mode change resets anchor
	send(absolutePointerPacket(260, 80, 1001, 501))
	if got := h.events[len(h.events)-1]; got != "rel:10,-20" {
		t.Fatal(got)
	}
	count := len(h.events)
	h.target = new(int)
	send(absolutePointerPacket(900, 450, 1001, 501))
	if len(h.events) != count {
		t.Fatal("Target reused a stale anchor", h.events)
	}
	i.sourceW = 2001
	send(absolutePointerPacket(300, 100, 1001, 501))
	if len(h.events) != count {
		t.Fatal("geometry change reused a stale anchor", h.events)
	}
	send(absolutePointerPacket(310, 100, 1001, 501))
	if got := h.events[len(h.events)-1]; got != "rel:20,0" {
		t.Fatal(got)
	}
	send(relativePacket(-32768, 32767))
	if got := h.events[len(h.events)-1]; got != "rel:-32768,32767" {
		t.Fatal("native deltas clipped", got)
	}
}

func TestPointerAbsoluteShadowAndWrapperPolicy(t *testing.T) {
	policy := &pointerTestHID{target: new(int), mode: "absolute", available: true}
	wrapped := &testHID{}
	i := inputState{hid: wrapped, pointerPolicy: policy, active: true, sourceW: 100001, sourceH: 100001, outputW: 100001, outputH: 100001}
	for n := 0; n < 100; n++ {
		if err := i.handle(relativePacket(1, -1)); err != nil {
			t.Fatal(err)
		}
	}
	if got := wrapped.events[len(wrapped.events)-1]; got != "abs:16416,16350" {
		t.Fatal("fractional motion lost", got)
	}
	if len(policy.events) != 0 {
		t.Fatal("bypassed wrapped HID")
	}
	summary := i.pointerSummary()
	if !strings.Contains(summary, "pointer_input_relative=100 pointer_output_absolute=100 pointer_output_relative=0") {
		t.Fatal(summary)
	}
	i.sourceW, i.sourceH = 101, 101
	for _, p := range [][]byte{absolutePointerPacket(25, 75, 101, 101), relativePacket(-32768, 32767)} {
		if err := i.handle(p); err != nil {
			t.Fatal(err)
		}
	}
	if got := wrapped.events[len(wrapped.events)-1]; got != "abs:0,32767" {
		t.Fatal("fallback bounds wrong", got)
	}
	i.release()
	if i.pointer.anchor || i.pointer.target != nil || i.pointer.seen != 0 {
		t.Fatal("release retained pointer state")
	}
}

func TestPointerTouchscreenWireEdges(t *testing.T) {
	h := &pointerTestHID{target: new(int), mode: "absolute", available: true}
	i := inputState{hid: h, active: true, sourceW: 1440, sourceH: 900, outputW: 1440, outputH: 900, nativeEncoded: true}
	for _, p := range [][]byte{absolutePointerPacket(0, 0, 1440, 900), absolutePointerPacket(1439, 899, 1440, 900)} {
		if err := i.handle(p); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(h.events, []string{"abs:0,0", "abs:32767,32767"}) {
		t.Fatal("touchscreen wire dimensions introduced padding", h.events)
	}
}
