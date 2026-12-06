package gamestream

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"anykvm/internal/capture"
)

func hevcNALs(types ...byte) []byte {
	var data []byte
	for _, n := range types {
		data = append(data, 0, 0, 0, 1, n<<1, 1, 0xab)
	}
	return data
}
func TestHEVCRecoveryFrames(t *testing.T) {
	for _, kind := range []byte{16, 17, 18, 19, 20, 21} {
		if !isRecoveryFrame(hevcNALs(32, 33, 34, kind), capture.FormatHEVC) {
			t.Fatalf("rejected IRAP %d", kind)
		}
	}
	for _, data := range [][]byte{hevcNALs(19), hevcNALs(32, 33, 19), hevcNALs(32, 33, 34, 1), {0, 0, 1, 0x65, 1}} {
		if isRecoveryFrame(data, capture.FormatHEVC) {
			t.Fatalf("accepted incomplete recovery %x", data)
		}
	}
}
func TestHEVCNegotiation(t *testing.T) {
	base := "a=x-nv-video[0].clientViewportWd:1280\na=x-nv-video[0].clientViewportHt:720\na=x-nv-video[0].maxFPS:60\n"
	for _, tc := range []struct {
		name                string
		enabled, support    bool
		format, hdr, chroma int
		ok                  bool
	}{
		{"h264", true, false, 0, 0, 0, true}, {"hevc", true, true, 1, 0, 0, true},
		{"unsupported source", true, false, 1, 0, 0, false}, {"hdr", true, true, 1, 1, 0, false},
		{"444", true, true, 1, 0, 1, false}, {"av1", true, true, 2, 0, 0, false},
		{"disabled HEVC", false, true, 1, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{cfg: Config{
				EnableHEVC: tc.enabled, Machines: []string{"First", "Second", "Test"},
				SupportsHEVC: func(index int) bool {
					if !tc.enabled {
						t.Fatal("disabled codec probed hardware")
					}
					return tc.support && index == 2
				},
			}}
			s.state.ID = "test"
			w := httptest.NewRecorder()
			s.serverInfo(w, httptest.NewRequest("GET", "http://localhost/serverinfo", nil), false)
			mask := 1
			if tc.enabled && tc.support {
				mask = 257
			}
			if !strings.Contains(w.Body.String(), fmt.Sprintf("<ServerCodecModeSupport>%d</ServerCodecModeSupport>", mask)) {
				t.Fatalf("incorrect host capability: %s", w.Body.String())
			}
			if !tc.enabled && !strings.Contains(w.Body.String(), "<MaxLumaPixelsHEVC>0</MaxLumaPixelsHEVC>") {
				t.Fatal("disabled HEVC advertised luma pixels")
			}
			x := &streamSession{server: s, machine: 2, ctx: context.Background()}
			describe := string(x.handleRTSP(rtspRequest{method: "DESCRIBE", headers: make(textproto.MIMEHeader)}))
			if strings.Contains(describe, "sprop-parameter-sets=AAAAAU") != (tc.enabled && tc.support) {
				t.Fatal("incorrect SDP capability")
			}
			err := x.announce([]byte(base + fmt.Sprintf("a=x-nv-vqos[0].bitStreamFormat:%d\na=x-nv-video[0].dynamicRangeMode:%d\na=x-ss-video[0].chromaSamplingType:%d\n", tc.format, tc.hdr, tc.chroma)))
			if (err == nil) != tc.ok {
				t.Fatalf("announce: %v", err)
			}
			if tc.ok && (x.options.Codec == "hevc") != (tc.format == 1) {
				t.Fatal("codec not stored")
			}
			if !tc.enabled && x.announce([]byte("a=x-nv-vqos[0].bitStreamFormat:1\n")) == nil {
				t.Fatal("disabled HEVC negotiation accepted")
			}
		})
	}
}
