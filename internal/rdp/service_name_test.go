package rdp

import (
	"bytes"
	"testing"
)

func TestServerNameDemandActive(t *testing.T) {
	for _, name := range []string{"", "Desk & <Lab>"} {
		packet := demandActiveNamedInput(640, 480, true, name, true)
		want := name
		if want == "" {
			want = "AnyKVM"
		}
		size := int(le.Uint16(packet[10:]))
		if string(packet[14:14+size]) != want+"\x00" {
			t.Fatal("wrong RDP source descriptor")
		}
		baseline := demandActiveInput(640, 480, true, true)
		offset := 14 + int(le.Uint16(baseline[10:]))
		if !bytes.Equal(packet[14+size:], baseline[offset:]) {
			t.Fatal("name changed RDP capabilities")
		}
	}
}
