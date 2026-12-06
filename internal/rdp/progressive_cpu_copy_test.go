//go:build cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"
	"bytes"
	"fmt"
	"image"
	"testing"
)

type cpuCopyFixture struct {
	t             *testing.T
	stream        *nativeCPUStream
	w, h, quality int
	context       bool
	sequence      uint64
}

func newCPUCopyFixture(t *testing.T, w, h, quality int) *cpuCopyFixture {
	return &cpuCopyFixture{t: t, stream: streamTestBackend(t).(*nativeCPUStream), w: w, h: h, quality: quality}
}
func (f *cpuCopyFixture) submit(pixels []byte, format progressivePixelFormat, damage *jpegcodec.DesktopDamage, budget int, force bool) (progressivePlannedFrame, [][]byte, [][]byte) {
	f.t.Helper()
	var owner *framebuf.Buffer
	if pixels != nil {
		owner = framebuf.New(pixels, nil)
	}
	r, e := f.stream.SubmitDamage(pixels, owner, f.w, f.h, f.quality, budget, format, force, damage)
	owner.Release()
	if e != nil {
		f.t.Fatal(e)
	}
	defer r.Release()
	plan, e := r.Plan()
	if e != nil {
		f.t.Fatal(e)
	}
	var controls, packets [][]byte
	seenPixels := false
	f.sequence++
	f.context, e = r.Stream(uint32(f.sequence), f.context, func(data []byte, kind int, _ bool) error {
		if len(data) == 0 {
			return nil
		}
		if kind == 1 {
			if seenPixels {
				f.t.Fatal("control after encoded pixels")
			}
			controls = append(controls, bytes.Clone(data))
		} else {
			seenPixels = true
			packets = append(packets, bytes.Clone(data))
		}
		return nil
	})
	if e != nil {
		f.t.Fatal(e)
	}
	return plan, controls, packets
}
func copyDamage(w, h int, previous, sequence uint64, windowBounds ...image.Rectangle) *jpegcodec.DesktopDamage {
	if len(windowBounds) > 1 {
		panic("copyDamage accepts one foreground window rectangle")
	}
	bounds := image.Rect(0, 0, 64, 64)
	if len(windowBounds) == 1 {
		bounds = windowBounds[0]
	}
	var window *jpegcodec.DesktopWindow
	if sequence == 1 || len(windowBounds) == 1 {
		window = &jpegcodec.DesktopWindow{ID: 1, Bounds: bounds}
	}
	return &jpegcodec.DesktopDamage{Window: window, Stream: 71, Previous: previous, Sequence: sequence, SourceWidth: w, SourceHeight: h, Valid: true, Rects: []image.Rectangle{image.Rect(0, 0, w, h)}}
}

type cpuCopyRectangle struct{ Source, Destination image.Rectangle }

func cpuCopyMove(sx, sy, dx, dy, w, h int) cpuCopyRectangle {
	return cpuCopyRectangle{Source: image.Rect(sx, sy, sx+w, sy+h), Destination: image.Rect(dx, dy, dx+w, dy+h)}
}
func moveCPUPixels(old []byte, w, h int, format progressivePixelFormat, move cpuCopyRectangle) []byte {
	next := bytes.Clone(old)
	if format == progressiveBGRA {
		for y := 0; y < move.Source.Dy(); y++ {
			copy(next[((move.Destination.Min.Y+y)*w+move.Destination.Min.X)*4:][:move.Source.Dx()*4], old[((move.Source.Min.Y+y)*w+move.Source.Min.X)*4:][:move.Source.Dx()*4])
		}
		return next
	}
	for y := 0; y < move.Source.Dy(); y++ {
		copy(next[(move.Destination.Min.Y+y)*w+move.Destination.Min.X:][:move.Source.Dx()], old[(move.Source.Min.Y+y)*w+move.Source.Min.X:][:move.Source.Dx()])
	}
	stride := (w + 1) / 2 * 2
	for y := 0; y < move.Source.Dy()/2; y++ {
		copy(next[w*h+(move.Destination.Min.Y/2+y)*stride+move.Destination.Min.X:][:move.Source.Dx()], old[w*h+(move.Source.Min.Y/2+y)*stride+move.Source.Min.X:][:move.Source.Dx()])
	}
	return next
}

// Interpret Copy controls independently of the encoder's packet construction.
func applyCPUCopyControls(t *testing.T, old []byte, w, h int, packets [][]byte) []byte {
	t.Helper()
	surfaces := map[uint16][]byte{1: bytes.Clone(old)}
	for _, packet := range packets {
		for len(packet) > 0 {
			if len(packet) < 8 {
				t.Fatal("short GFX header")
			}
			n := int(le.Uint32(packet[4:]))
			if n < 8 || n > len(packet) {
				t.Fatal("bad GFX length")
			}
			p := packet[:n]
			packet = packet[n:]
			switch le.Uint16(p) {
			case 9:
				if n != 15 || int(le.Uint16(p[10:])) != w || int(le.Uint16(p[12:])) != h {
					t.Fatal("bad snapshot surface")
				}
				surfaces[le.Uint16(p[8:])] = make([]byte, w*h*4)
			case 5:
				if n != 26 || le.Uint16(p[20:]) != 1 {
					t.Fatal("bad Copy")
				}
				src, dst := surfaces[le.Uint16(p[8:])], surfaces[le.Uint16(p[10:])]
				sx, sy, ex, ey, dx, dy := int(le.Uint16(p[12:])), int(le.Uint16(p[14:])), int(le.Uint16(p[16:])), int(le.Uint16(p[18:])), int(le.Uint16(p[22:])), int(le.Uint16(p[24:]))
				cw, ch := ex-sx, ey-sy
				if len(src) != w*h*4 || len(dst) != w*h*4 || cw <= 0 || ch <= 0 || ex > w || ey > h || dx+cw > w || dy+ch > h {
					t.Fatal("invalid Copy bounds")
				}
				src = bytes.Clone(src) // Overlapping rows read the pre-Copy surface.
				for y := 0; y < ch; y++ {
					copy(dst[((dy+y)*w+dx)*4:][:cw*4], src[((sy+y)*w+sx)*4:][:cw*4])
				}
			case 10:
				if n != 10 {
					t.Fatal("bad surface deletion")
				}
				delete(surfaces, le.Uint16(p[8:]))
			default:
				t.Fatalf("unexpected control %d", le.Uint16(p))
			}
		}
	}
	if len(surfaces) != 1 {
		t.Fatal("snapshot surface leaked")
	}
	return surfaces[1]
}

func TestCPUStreamCopySnapshot(t *testing.T) {
	for _, move := range []cpuCopyRectangle{
		cpuCopyMove(0, 0, 64, 0, 128, 64), // Overlapping scroll and horizontal merging.

		cpuCopyMove(2, 2, 64, 64, 64, 64), // Unaligned source spanning four tiles.
	} {
		t.Run(fmt.Sprint(move), func(t *testing.T) {
			const w, h = 192, 128
			f := newCPUCopyFixture(t, w, h, 100)
			old := progressivePixels(w, h, "noise")
			base := copyDamage(w, h, 0, 1)
			base.Window.Bounds = move.Source
			f.submit(old, progressiveBGRA, base, 0, false)
			next := moveCPUPixels(old, w, h, progressiveBGRA, move)
			plan, controls, packets := f.submit(next, progressiveBGRA, copyDamage(w, h, 1, 2, move.Destination), 0, false)
			count := move.Source.Dx() / 64 * (move.Source.Dy() / 64)
			if plan.copies != count || plan.first != 0 || len(packets) != 0 {
				t.Fatalf("copy plan %+v packets=%d", plan, len(packets))
			}
			if got := applyCPUCopyControls(t, old, w, h, controls); !bytes.Equal(got, next) {
				t.Fatal("copy result differs")
			}
			plan, controls, packets = f.submit(bytes.Clone(next), progressiveBGRA, copyDamage(w, h, 2, 3), 0, false)
			if plan.copies+plan.first+plan.upgrades != 0 || len(controls)+len(packets) != 0 {
				t.Fatalf("baseline not committed: %+v", plan)
			}
		})
	}
}

func TestCPUStreamWindowCopyAndFallback(t *testing.T) {
	for _, mode := range []string{"rect", "invalid-dirty", "previous-gap", "wrong-stream", "coalesced", "bad-pixels", "bad-window", "force", "partial-edge", "partial-source", "scaled", "fractional-scale"} {
		t.Run(mode, func(t *testing.T) {
			w, h := 192, 128
			if mode == "partial-edge" {
				w = 130
			}
			quality := 100
			if mode == "partial-source" {
				quality = 50
			}
			f := newCPUCopyFixture(t, w, h, quality)
			old := progressivePixels(w, h, "noise")
			base := copyDamage(w, h, 0, 1)
			if mode == "scaled" {
				base.Window.Bounds = image.Rect(0, 0, 32, 32)
				base.SourceWidth = w / 2
				base.SourceHeight = h / 2
			}
			if mode == "fractional-scale" {
				base.SourceWidth = w + 1
			}
			f.submit(old, progressiveBGRA, base, 0, false)
			m := cpuCopyMove(0, 0, 64, 0, 64, 64)
			want := 1
			if mode == "partial-edge" {
				m = cpuCopyMove(0, 0, 128, 0, 2, 64)
				want = 0
			}
			next := moveCPUPixels(old, w, h, progressiveBGRA, m)
			damage := copyDamage(w, h, 1, 2, m.Destination)
			force := false
			switch mode {
			case "invalid-dirty":
				damage.Valid = false
			case "previous-gap":
				damage.Previous = 99
			case "wrong-stream":
				damage.Stream++
				want = 0
			case "bad-window":
				damage.Window.ID = 99
				want = 0
			case "coalesced":
				damage.Coalesced = true
			case "bad-pixels":
				next[(m.Destination.Min.Y*w+m.Destination.Min.X)*4] ^= 127
				want = 0
			case "force":
				force = true
				want = 0
			case "partial-source":
				want = 0
			case "scaled":
				damage = copyDamage(w/2, h/2, 1, 2, image.Rect(32, 0, 64, 32))
			case "fractional-scale":
				damage = copyDamage(w+1, h, 1, 2, m.Destination)
				want = 0
			}
			plan, controls, packets := f.submit(next, progressiveBGRA, damage, 0, force)
			if plan.copies != want {
				t.Fatalf("%s plan=%+v want %d copies", mode, plan, want)
			}
			if want > 0 {
				if !bytes.Equal(applyCPUCopyControls(t, old, w, h, controls), next) {
					t.Fatal("window Copy result mismatch")
				}
			} else if plan.first == 0 || len(packets) == 0 {
				t.Fatalf("missing encoded fallback %+v", plan)
			}
		})
	}
}

func TestCPUStreamCopyNV12(t *testing.T) {
	for _, sx := range []int{0, 2, 1} {
		t.Run(fmt.Sprint(sx), func(t *testing.T) {
			const w, h = 192, 128
			f := newCPUCopyFixture(t, w, h, 100)
			old := progressiveNV12Pixels(w, h, "noise")
			base := copyDamage(w, h, 0, 1)
			base.Window.Bounds = image.Rect(sx, 0, sx+64, 64)
			f.submit(old, progressiveNV12, base, 0, false)
			m := cpuCopyMove(sx, 0, 64, 64, 64, 64)
			next := moveCPUPixels(old, w, h, progressiveNV12, m)
			plan, _, packets := f.submit(next, progressiveNV12, copyDamage(w, h, 1, 2, m.Destination), 0, false)
			if sx%2 == 0 {
				if plan.copies != 1 || plan.first != 0 || len(packets) != 0 {
					t.Fatalf("NV12 copy %+v", plan)
				}
			} else if plan.copies != 0 || plan.first == 0 {
				t.Fatalf("odd chroma alignment must encode %+v", plan)
			}
		})
	}
}

func TestCPUStreamCopyRefinementState(t *testing.T) {
	const w, h = 192, 64
	f := newCPUCopyFixture(t, w, h, 50)
	old := progressivePixels(w, h, "noise")
	f.submit(old, progressiveBGRA, copyDamage(w, h, 0, 1), 0, false)
	f.submit(nil, progressiveBGRA, nil, 3, false)
	f.submit(nil, progressiveBGRA, nil, 3, false)
	m := cpuCopyMove(0, 0, 64, 0, 64, 64)
	next := moveCPUPixels(old, w, h, progressiveBGRA, m)
	plan, controls, packets := f.submit(next, progressiveBGRA, copyDamage(w, h, 1, 2, m.Destination), 3, false)
	if plan.copies != 1 || plan.pending != 0 || len(packets) != 0 {
		t.Fatalf("complete source copy %+v", plan)
	}
	if !bytes.Equal(applyCPUCopyControls(t, old, w, h, controls), next) {
		t.Fatal("refined Copy mismatch")
	}
	plan, _, _ = f.submit(nil, progressiveBGRA, nil, 3, false)
	if plan.upgrades != 0 || plan.pending != 0 {
		t.Fatalf("copied destination refined stale coefficients %+v", plan)
	}
	changed := bytes.Clone(next)
	changed[64*4] ^= 127
	plan, _, _ = f.submit(changed, progressiveBGRA, copyDamage(w, h, 2, 3), 0, false)
	if plan.first != 1 || plan.pending != 1 {
		t.Fatalf("changed copy target must start FIRST %+v", plan)
	}
	plan, _, packets = f.submit(nil, progressiveBGRA, nil, 3, false)
	if plan.upgrades != 1 || len(packets) == 0 {
		t.Fatalf("new coefficients not refined %+v", plan)
	}
}
