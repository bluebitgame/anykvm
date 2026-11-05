package gamestream

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"testing"
)

func TestNative444Negotiation(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, supported := range []bool{false, true} {
			s := &Server{cfg: Config{Machines: []string{"test"}, EnableH264444: enabled, EnableHEVC444: enabled,
				Supports444: func(index int, codec string) bool {
					if !enabled {
						t.Fatal("disabled 444 queried hardware")
					}
					return supported && index == 0
				},
			}}
			w := httptest.NewRecorder()
			s.serverInfo(w, httptest.NewRequest("GET", "http://localhost/serverinfo", nil), false)
			mask := 1
			if enabled && supported {
				mask |= 0xc0000
			}
			if !strings.Contains(w.Body.String(), fmt.Sprintf("<ServerCodecModeSupport>%d</ServerCodecModeSupport>", mask)) {
				t.Fatal(w.Body.String())
			}
			x := &streamSession{server: s, ctx: context.Background()}
			describe := string(x.handleRTSP(rtspRequest{method: "DESCRIBE", headers: make(textproto.MIMEHeader)}))
			if strings.Contains(describe, "sprop-parameter-sets=AAAAAU") != (enabled && supported) {
				t.Fatal("incorrect HEVC444 SDP")
			}
			for _, format := range []int{0, 1, 2} {
				for _, chroma := range []int{-1, 0, 1, 2} {
					x := &streamSession{server: s, ctx: context.Background()}
					body := fmt.Sprintf("a=x-nv-video[0].clientViewportWd:1280\na=x-nv-video[0].clientViewportHt:720\na=x-nv-video[0].maxFPS:60\na=x-nv-vqos[0].bitStreamFormat:%d\na=x-ss-video[0].chromaSamplingType:%d\n", format, chroma)
					err := x.announce([]byte(body))
					want := chroma == 0 && format == 0 || chroma == 1 && format < 2 && enabled && supported
					if (err == nil) != want {
						t.Fatalf("enabled=%v supported=%v format=%d chroma=%d: %v", enabled, supported, format, chroma, err)
					}
					if err == nil && x.options.Chroma444 != (chroma == 1) {
						t.Fatal("lost chroma selection")
					}
				}
			}
		}
	}
}

func TestGlobal444PreferenceChangesFutureNegotiation(t *testing.T) {
	enabled := false
	queries := 0
	s := &Server{cfg: Config{
		YUV444Enabled: func() bool { return enabled },
		Supports444:   func(int, string) bool { queries++; return true },
	}}
	if s.supports444(0, "h264") || queries != 0 {
		t.Fatal("disabled global preference queried 444 hardware")
	}
	enabled = true
	if !s.supports444(0, "h264") || s.supports444(0, "hevc") || s.supports444(0, "av1") {
		t.Fatal("global preference ignored codec policy")
	}
	s.cfg.EnableHEVC = true
	if !s.supports444(0, "hevc") {
		t.Fatal("HEVC444 unavailable after enabling HEVC")
	}
	enabled = false
	if s.supports444(0, "h264") || s.supports444(0, "hevc") {
		t.Fatal("global preference was cached across negotiations")
	}
}

type chromaBits []byte

func (b *chromaBits) put(v uint64, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, byte(v>>uint(i)&1))
	}
}
func (b *chromaBits) ue(v uint64) {
	v++
	n := 0
	for x := v; x > 1; x >>= 1 {
		n++
	}
	b.put(0, n)
	b.put(v, n+1)
}
func (b chromaBits) nal(header ...byte) []byte {
	out := append([]byte{0, 0, 0, 1}, header...)
	zeros := 0
	for i := 0; i < len(b); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v <<= 1
			if i+j < len(b) {
				v |= b[i+j]
			}
		}
		if zeros >= 2 && v <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, v)
		if v == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}
func chromaSPS(codec string, chroma, depth uint64) []byte {
	var b chromaBits
	if codec == "hevc" {
		b.put(1, 8)
		b.put(4, 8)
		b.put(0, 32)
		b.put(0, 48)
		b.put(120, 8)
		b.ue(0)
		b.ue(chroma)
		if chroma == 3 {
			b.put(0, 1)
		}
		b.ue(64)
		b.ue(48)
		b.put(0, 1)
		b.ue(depth - 8)
		b.ue(depth - 8)
		return b.nal(66, 1)
	}
	b.put(244, 8)
	b.put(0, 8)
	b.put(40, 8)
	b.ue(0)
	b.ue(chroma)
	if chroma == 3 {
		b.put(0, 1)
	}
	b.ue(depth - 8)
	b.ue(depth - 8)
	b.put(0, 2)
	b.ue(0)
	b.ue(0)
	b.ue(0)
	b.ue(1)
	b.put(0, 1)
	b.ue(3)
	b.ue(2)
	b.put(1, 1)
	b.put(1, 1)
	b.put(0, 1)
	return b.nal(0x67)
}
func TestNative444OutputGuard(t *testing.T) {
	for _, codec := range []string{"h264", "hevc"} {
		o := streamOptions{Codec: codec, Chroma444: true}
		var guard chromaGuard
		if err := guard.check(o, []byte{0, 0, 1, 1}); err == nil {
			t.Fatal("missing SPS accepted")
		}
		if err := guard.check(o, chromaSPS(codec, 3, 8)); err != nil {
			t.Fatal(codec, err)
		}
		if err := guard.check(o, []byte{0, 0, 1, 1}); err != nil {
			t.Fatal("subsequent picture rejected", err)
		}
		for _, data := range [][]byte{chromaSPS(codec, 1, 8), chromaSPS(codec, 3, 10), chromaSPS(codec, 3, 8)[:7]} {
			if err := guard.check(o, data); err == nil {
				t.Fatal(codec, "invalid/subsampled SPS accepted after startup")
			}
		}
		suffix := codec
		if codec == "hevc" {
			suffix = "hevc"
		}
		data, err := os.ReadFile("../testdata/passthrough." + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := guard.check(o, data); err == nil {
			t.Fatal(codec, "real 420 fixture accepted")
		}
	}
}

func TestChromaGuardRequiresAnnexB(t *testing.T) {
	for _, codec := range []string{"h264", "hevc"} {
		sps := chromaSPS(codec, 3, 8)
		var guard chromaGuard
		opts := streamOptions{Codec: codec, Chroma444: true}
		if err := guard.check(opts, sps[4:]); err == nil {
			t.Fatal("accepted SPS without start code")
		}
		if err := guard.check(opts, append([]byte{0, 0, 1}, sps...)); err != nil {
			t.Fatal("empty NAL rejected", err)
		}
	}
}
