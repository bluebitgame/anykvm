//go:build cgo

package gamestream

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"encoding/binary"
	"math"
	"testing"
)

func extendedPacket(e hid.ExtendedInput) []byte {
	p := make([]byte, 8+len(e.Data))
	binary.BigEndian.PutUint32(p, uint32(len(p)-4))
	kind := uint32(0x55000001) + uint32(e.Kind)
	binary.LittleEndian.PutUint32(p[4:], kind)
	copy(p[8:], e.Data)
	return p
}
func TestExtendedInputUTF8AndMouseFallback(t *testing.T) {
	h := &testHID{}
	i := &inputState{active: true, hid: h}
	p := make([]byte, 28)
	p[0] = 1
	binary.LittleEndian.PutUint32(p[4:], 0xfffffffe)
	rdpei.PutFloat(p, 8, .25)
	rdpei.PutFloat(p, 12, .75)
	rdpei.PutFloat(p, 16, .5)
	if err := i.handle(extendedPacket(hid.ExtendedInput{Kind: hid.InputTouch, Data: p})); err != nil {
		t.Fatal(err)
	}
	p[0] = 7
	if err := i.handle(extendedPacket(hid.ExtendedInput{Kind: hid.InputTouch, Data: p})); err != nil {
		t.Fatal(err)
	}
	if i.buttons[1] || len(i.contacts) != 0 {
		t.Fatal("cancel-all retained mouse contact")
	}
	p[0] = 1
	binary.LittleEndian.PutUint32(p[8:], math.Float32bits(float32(math.NaN())))
	if err := i.handle(extendedPacket(hid.ExtendedInput{Kind: hid.InputTouch, Data: p})); err == nil {
		t.Fatal("non-finite touch accepted")
	}
	for _, value := range [][]byte{[]byte("中😀"), {0xff}} {
		packet := make([]byte, 8+len(value))
		binary.BigEndian.PutUint32(packet, uint32(len(packet)-4))
		binary.LittleEndian.PutUint32(packet[4:], 0x17)
		copy(packet[8:], value)
		err := i.handle(packet)
		if (err != nil) == (len(value) > 1) {
			t.Fatal("UTF-8 validation mismatch", err)
		}
	}
}
