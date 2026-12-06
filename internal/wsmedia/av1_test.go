package wsmedia

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func TestAV1WebMessagePreservesOBUs(t *testing.T) {
	data, err := os.ReadFile("../testdata/stream.ivf")
	if err != nil {
		t.Fatal(err)
	}
	data = data[32:]
	for frame := 0; frame < 6; frame++ {
		n := int(binary.LittleEndian.Uint32(data))
		au := data[12 : 12+n]
		data = data[12+n:]
		msg, err := encodeAV1Frame(au)
		if err != nil {
			t.Fatal(err)
		}
		if msg[0] != msgAV1 || (msg[1] == 1) != (frame%3 == 0) || !bytes.Equal(msg[3+int(msg[2]):], au) {
			t.Fatal("AV1 framing corrupted")
		}
		if msg[1] == 1 && string(msg[3:3+int(msg[2])]) != "av01.0.00M.08" {
			t.Fatal("codec missing")
		}
	}
	if _, err := encodeAV1Frame([]byte{0x32, 4, 0}); err == nil {
		t.Fatal("truncated OBU accepted")
	}
}
