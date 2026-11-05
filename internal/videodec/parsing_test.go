package videodec

import (
	"bytes"
	"os"
	"testing"
)

func TestSplitNALsBoundaries(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want [][]byte
	}{
		{"mixed prefixes", []byte{0, 0, 0, 1, 66, 1, 0, 0, 1, 68, 1}, [][]byte{{66, 1}, {68, 1}}},
		{"adjacent prefixes", []byte{0, 0, 1, 0, 0, 0, 1, 66, 1}, [][]byte{{}, {66, 1}}},
		{"no prefix", []byte{66, 1}, nil},
		{"trailing prefix", []byte{0, 0, 1, 66, 1, 0, 0, 1}, [][]byte{{66, 1}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := SplitNALs(c.data)
			if len(got) != len(c.want) {
				t.Fatalf("got %x, want %x", got, c.want)
			}
			for i := range got {
				if !bytes.Equal(got[i], c.want[i]) {
					t.Fatalf("got %x, want %x", got, c.want)
				}
			}
		})
	}
}

func TestAnnexBNALsStopsAtFirstMatch(t *testing.T) {
	data := []byte{0, 0, 1, 0x67, 0, 0, 0, 1, 0x68}
	var count int
	AnnexBNALs(data)(func(nal []byte) bool {
		count++
		if !bytes.Equal(nal, []byte{0x67}) {
			t.Fatalf("unexpected NAL: %x", nal)
		}
		return false
	})
	if count != 1 {
		t.Fatalf("expected one NAL, got %d", count)
	}
}

func TestHEVCSPSSizePolicy(t *testing.T) {
	data, err := os.ReadFile("../testdata/passthrough.hevc")
	if err != nil {
		t.Fatal(err)
	}
	for _, nal := range SplitNALs(data) {
		if len(nal) == 0 || nal[0]>>1&63 != 33 {
			continue
		}
		info, err := ParseHEVCSPS(nal)
		if err != nil || info.Width != 64 || info.Height != 48 {
			t.Fatalf("info=%+v: %v", info, err)
		}
		called := false
		_, err = ParseHEVCSPSWithSizeCheck(nal, func(w, h int) bool { called = true; return w < 64 })
		if !called || err == nil {
			t.Fatal("caller dimension policy ignored")
		}
		for n := 0; n < 16 && n < len(nal); n++ {
			if _, err := ParseHEVCSPSWithSizeCheck(nal[:n], func(int, int) bool { return true }); err == nil {
				t.Fatalf("accepted truncated SPS at %d", n)
			}
		}
		return
	}
	t.Fatal("fixture has no SPS")
}
