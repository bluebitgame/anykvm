package rdp

import (
	"bytes"
	"os"
	"slices"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func TestHEVCNegotiation(t *testing.T) {
	for _, version := range []uint32{0xb0101, 0xb0200, 0xb0300, 0xb0400, 0xb0500, 0xc0000} {
		for _, size := range []int{4, 8} {
			for _, flags := range []uint32{0, 0x1a2, 0x400, 0x420, 0x2d83} {
				for _, enabled := range []bool{false, true} {
					policy := DefaultCodecOptions()
					policy.HEVC = enabled
					data := make([]byte, size)
					le.PutUint32(data, flags)
					cap := join(u16(1), u32(version), u32(uint32(size)), data)
					v, f, c, err := graphicsCapabilityWithReport(cap, "auto", nil, &policy)
					want := enabled && size == 4 && (version == 0xb0200 || version == 0xb0300) && flags&0x400 != 0
					if (err == nil && c == codecHEVC420) != want {
						t.Fatalf("version=%x size=%d flags=%x enabled=%v: codec=%s err=%v", version, size, flags, enabled, c, err)
					}
					if !want {
						continue
					}
					if v != version || f != flags&(3|gfxCapsScaledMapDisable|0x20)|0x400 {
						t.Fatalf("unsafe confirm: %x %x", v, f)
					}
					fallback := graphicsCodecFallbacks(cap, v, c, "auto", policy)
					for _, next := range fallback {
						if next == codecAVC420 && flags&0x20 != 0 {
							t.Fatal("AVC_DISABLED bypassed")
						}
						if next == codecProgressive && flags&1 != 0 {
							t.Fatal("THINCLIENT bypassed")
						}
					}
					only := CodecOptions{HEVC: true}
					_, f, c, err = graphicsCapabilityWithReport(cap, "auto", nil, &only)
					if err != nil || c != codecHEVC420 || f&0x20 == 0 {
						t.Fatal("HEVC-only must disable AVC")
					}
					if got := graphicsCodecFallbacks(cap, v, c, "auto", only); len(got) != 1 {
						t.Fatalf("HEVC-only fallback=%v", got)
					}
				}
			}
		}
	}
	policy := CodecOptions{HEVC: true}
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if DefaultCodecOptions().HEVC {
		t.Fatal("HEVC must remain opt-in")
	}
	cap := join(u16(1), u32(0xb0300), u32(4), u32(0x400))
	if _, _, _, err := graphicsCapabilityWithReport(cap, "hevc", nil); err == nil {
		t.Fatal("HEVC selected without opt-in")
	}
}

func TestHEVCWireFixture(t *testing.T) {
	fixture, err := os.ReadFile("../testdata/passthrough.hevc")
	if err != nil {
		t.Fatal(err)
	}
	// The elementary-stream fixture contains several pictures. Frame only its
	// parameter sets and IDR, matching a capture access unit.
	var au []byte
	for nal := range annexNALs(fixture) {
		kind := nal[0] >> 1 & 63
		if kind >= 32 || kind == 19 || kind == 20 {
			au = join(au, []byte{0, 0, 1}, nal)
		}
	}
	fixture = au
	for _, attributes := range []bool{false, true} {
		packet, err := graphicsHEVCFrame(fixture, 64, 48, 17, time.Unix(123, 0), attributes)
		if err != nil {
			t.Fatal(err)
		}
		if le.Uint16(packet) != 0xb || le.Uint32(packet[4:]) != 16 || le.Uint32(packet[12:]) != 17 {
			t.Fatal("invalid START_FRAME")
		}
		wire := packet[16:]
		n := int(le.Uint32(wire[4:]))
		end := wire[n:]
		wire = wire[:n]
		if le.Uint16(wire) != 1 || le.Uint16(wire[10:]) != 0x10 || wire[12] != 0x20 || int(le.Uint32(wire[21:])) != len(wire)-25 {
			t.Fatal("invalid WIRE_TO_SURFACE_1")
		}
		if le.Uint16(end) != 0xc || len(end) != 12 || le.Uint32(end[8:]) != 17 {
			t.Fatal("invalid END_FRAME")
		}
		payload := wire[25:]
		if le.Uint32(payload) != 1 || le.Uint16(payload[8:]) != 64 || le.Uint16(payload[10:]) != 48 || !bytes.Equal(payload[12:14], []byte{22, 100}) {
			t.Fatal("invalid rect/quant arrays")
		}
		tableSize := int(le.Uint32(payload[14:]))
		if tableSize == 0 || tableSize > 2048 || tableSize%4 != 0 {
			t.Fatal("invalid NAL table")
		}
		off := 18 + tableSize
		if attributes {
			if payload[off] != 1 {
				t.Fatal("missing IDR attribute")
			}
			off++
		}
		stream := payload[off:]
		total := 0
		for i := 0; i < tableSize; i += 4 {
			n := int(le.Uint32(payload[18+i:]))
			if n < 6 || total+n > len(stream) || !bytes.Equal(stream[total:total+4], []byte{0, 0, 0, 1}) {
				t.Fatal("incorrect NAL boundary")
			}
			total += n
		}
		if total != len(stream) {
			t.Fatal("NAL lengths do not cover stream")
		}
		if !bytes.Equal(bytes.Join(slices.Collect(annexNALs(stream)), nil), bytes.Join(slices.Collect(annexNALs(fixture)), nil)) {
			t.Fatal("NAL payload changed")
		}
	}
}

func TestHEVCAnnexBValidation(t *testing.T) {
	for _, p := range [][]byte{nil, {0, 0, 1}, {0, 0, 1, 0x26}, {0, 0, 1, 0x26, 0}, {0, 0, 1, 0xa6, 1}, {0, 0, 1, 0x26, 9}, {9, 0, 0, 1, 0x26, 1}, {0, 0, 1, 0, 0, 1, 0x26, 1}, bytes.Repeat([]byte{0, 0, 1, 0x26, 1}, 513)} {
		if _, _, err := normalizeHEVC(p, nil); err == nil {
			t.Fatalf("invalid access unit accepted: %x", p[:min(len(p), 20)])
		}
	}
	p := []byte{0, 0, 1, 0x26, 1, 0, 0, 0, 1, 0x02, 1}
	out, info, err := normalizeHEVC(p, nil)
	if err != nil || !info.IDR() || len(out) != 12 || info.Count() != 2 || info.Size(0) != 6 || info.Size(1) != 6 {
		t.Fatalf("mixed start codes: %x %v %v", out, info, err)
	}
	if _, _, err := normalizeHEVC(bytes.Repeat([]byte{0, 0, 1, 0x02, 1}, 512), nil); err != nil {
		t.Fatal(err)
	}
	packet, err := graphicsHEVCFrame([]byte{0, 0, 1, 2, 1}, 64, 48, 1, time.Time{}, true)
	if err != nil || packet[16+25+18+4] != 0 {
		t.Fatal("prediction frame flagged as IDR")
	}
}

func TestHEVCPassthroughRecovery(t *testing.T) {
	data, err := os.ReadFile("../testdata/passthrough.hevc")
	if err != nil {
		t.Fatal(err)
	}
	var params, idr, pred []byte
	var info hevcSPSInfo
	for nal := range annexNALs(data) {
		kind := nal[0] >> 1 & 63
		if kind == 33 {
			info, err = parseHEVCSPS(nal)
			if err != nil {
				t.Fatal(err)
			}
		}
		switch {
		case kind >= 32 && kind <= 34:
			params = join(params, []byte{0, 0, 0, 1}, nal)
		case kind == 19 || kind == 20:
			idr = join(idr, []byte{0, 0, 1}, nal)
		case kind <= 9:
			pred = join(pred, []byte{0, 0, 1}, nal)
		}
	}
	if len(idr) == 0 || len(pred) == 0 || info.Profile != 1 {
		t.Fatal("fixture lacks Main IDR and prediction")
	}
	v := videoPipeline{codec: "hevc", waiting: true}
	defer v.close()
	f := bridge.Frame{Format: capture.FormatHEVC, Width: info.Width, Height: info.Height, Data: join(params, pred)}
	out, _, _, err := v.frame(f, 1000, 30)
	if err != nil || len(out) != 0 {
		t.Fatal("prediction escaped before IDR", err)
	}
	f.Data = idr
	out, w, h, err := v.frame(f, 1000, 30)
	if err != nil || len(out) == 0 || w != info.Width || h != info.Height || v.encoder != nil {
		t.Fatal("HEVC IDR did not bypass", err)
	}
	for _, kind := range []byte{32, 33, 34} {
		found := false
		for nal := range annexNALs(out) {
			found = found || nal[0]>>1&63 == kind
		}
		if !found {
			t.Fatal("missing cached parameter set", kind)
		}
	}
	v.waiting = true
	f.Data = pred
	out, _, _, err = v.frame(f, 1000, 30)
	if err != nil || len(out) != 0 {
		t.Fatal("prediction escaped refresh")
	}
	// CRA cannot recover, even though it is an intra-coded picture.
	f.Data = []byte{0, 0, 1, 21 << 1, 1, 0x80}
	out, _, _, err = v.frame(f, 1000, 30)
	if err != nil || len(out) != 0 {
		t.Fatal("CRA treated as IDR")
	}
	f.Data = idr
	f.Width += 2
	if _, _, _, err = v.frame(f, 1000, 30); err == nil {
		t.Fatal("SPS geometry ignored")
	}
}

func TestHEVCFallbackUsesConfirmedDuplicateVersion(t *testing.T) {
	policy := DefaultCodecOptions()
	policy.HEVC = true
	// The first set offers AVC but no HEVC; the selected second set forbids AVC.
	cap := join(u16(2), u32(0xb0300), u32(4), u32(0), u32(0xb0300), u32(4), u32(0x420))
	version, flags, codec, err := graphicsCapabilityWithReport(cap, "auto", nil, &policy)
	if err != nil || codec != codecHEVC420 {
		t.Fatal(codec, err)
	}
	for _, fallback := range graphicsCodecFallbacks(cap, version, codec, "auto", policy, flags) {
		if fallback == codecAVC420 {
			t.Fatal("duplicate version bypassed confirmed AVC_DISABLED")
		}
	}
}
