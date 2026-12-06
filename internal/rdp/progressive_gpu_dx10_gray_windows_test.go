//go:build windows && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"
	"bytes"
	"image"
	"os"
	"testing"
)

func TestNativeDX10GrayscaleMatchesCPUReference(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on hardware FL10_1")
	}
	for _, size := range [][2]int{{128, 128}, {130, 131}} {
		for _, quality := range []int{25, 50, 100} {
			cpu := streamTestBackend(t).(*nativeCPUStream)
			reference := streamTestBackend(t)
			gpu, err := newNativeGPUStream(6, true, cpu)
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			w, h := size[0], size[1]
			pixels := make([]byte, w*h*4)
			for i := 0; i < w*h; i++ {
				v := byte(i*17 + (i/w)*37)
				pixels[i*4], pixels[i*4+1], pixels[i*4+2], pixels[i*4+3] = v, v, v, byte(i)
			}
			context := [2]bool{}
			for step := 0; step < 4; step++ {
				input := pixels
				if step > 0 {
					input = nil
				}
				actual, err := gpu.submit(nil, input, nil, progressiveBGRA, w, h, quality, 16, false, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer actual.Release()
				var owner *framebuf.Buffer
				if input != nil {
					owner = framebuf.New(input, nil)
				}
				want, err := reference.Submit(input, owner, w, h, quality, 16, progressiveBGRA, false)
				if owner != nil {
					owner.Release()
				}
				if err != nil {
					t.Fatal(err)
				}
				defer want.Release()
				var packets [2][][]byte
				for i, f := range []progressiveCPUStreamFrame{actual, want} {
					if _, err := f.Plan(); err != nil {
						t.Fatal(err)
					}
					context[i], err = f.Stream(uint32(step+1), context[i], func(data []byte, kind int, _ bool) error {
						if kind == 0 && len(data) > 0 {
							packets[i] = append(packets[i], bytes.Clone(data))
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
					f.Release()
				}
				a, b := streamTestTiles(t, packets[0]), streamTestTiles(t, packets[1])
				if len(a) != len(b) {
					t.Fatalf("quality=%d step=%d tile count %d/%d", quality, step, len(a), len(b))
				}
				for id, data := range a {
					if !bytes.Equal(data, b[id]) {
						t.Fatalf("gray GPU fast path differs from CPU reference quality=%d step=%d tile=%x", quality, step, id)
					}
				}
			}
			gpu.Close()
		}
	}
}

func TestNativeDX10GrayscaleAudit(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on hardware FL10_1")
	}
	cpu := streamTestBackend(t).(*nativeCPUStream)
	gpu, err := newNativeGPUStream(6, true, cpu)
	if err != nil {
		t.Fatal(err)
	}
	defer gpu.Close()
	const w, h = 128, 64
	context := false
	for id, name := range []string{"gray", "red-last-pixel", "blue-last-pixel", "gray-again-alpha"} {
		pixels := make([]byte, w*h*4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := (y*w + x) * 4
				v := byte(x + 3*y + id*7)
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = v, v, v, byte(x+y)
			}
		}
		want := uint32(2)
		if id == 1 {
			pixels[len(pixels)-2]++
			want = 1
		}
		if id == 2 {
			pixels[len(pixels)-4]++
			want = 1
		}
		f, err := gpu.submit(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, nil, copyDamage(w, h, uint64(id), uint64(id+1)))
		if err != nil {
			t.Fatal(err)
		}
		plan, err := f.Plan()
		if err != nil {
			f.Release()
			t.Fatal(err)
		}
		if plan.first != 2 || plan.grayFirst != want {
			f.Release()
			t.Fatalf("%s: first=%d gray=%d want=%d", name, plan.first, plan.grayFirst, want)
		}
		context, err = f.Stream(uint32(id+1), context, func([]byte, int, bool) error { return nil })
		f.(*nativeGPUFrame).completePlan(&plan)
		if plan.grayEncoded != want {
			t.Fatalf("%s: native gray encodes=%d want=%d", name, plan.grayEncoded, want)
		}
		f.Release()
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativeDX10GrayscaleRefinementAndCopy(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on hardware FL10_1")
	}
	for _, scenario := range []string{"refinement-color-transition", "copy-source-overwrite", "unaligned-source"} {
		t.Run(scenario, func(t *testing.T) {
			cpu := streamTestBackend(t).(*nativeCPUStream)
			gpu, err := newNativeGPUStream(6, true, cpu)
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			const w, h = 256, 128
			context := false
			frame := uint32(0)
			submit := func(pixels []byte, damage *jpegcodec.DesktopDamage, budget int) progressivePlannedFrame {
				f, err := gpu.submit(nil, pixels, nil, progressiveBGRA, w, h, 50, budget, false, nil, damage)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Release()
				p, err := f.Plan()
				if err != nil {
					t.Fatal(err)
				}
				frame++
				context, err = f.Stream(frame, context, func([]byte, int, bool) error { return nil })
				if err != nil {
					t.Fatal(err)
				}
				f.(*nativeGPUFrame).completePlan(&p)
				return p
			}
			old := make([]byte, w*h*4)
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					i := (y*w + x) * 4
					v := byte(x*17 + y*23 + (x/64)*31 + (y/64)*13)
					old[i], old[i+1], old[i+2], old[i+3] = v, v, v, 255
				}
			}
			initial := copyDamage(w, h, 0, 1)
			if scenario == "unaligned-source" {
				initial.Window.Bounds = image.Rect(3, 4, 67, 68)
			}
			p := submit(old, initial, 0)
			if p.grayEncoded != 8 || p.first != 8 {
				t.Fatalf("initial gray FIRST: %+v", p)
			}
			if scenario == "refinement-color-transition" {
				for i := 0; i < 2; i++ {
					p = submit(nil, nil, 8)
					if p.upgrades != 8 || p.grayEncoded != 0 {
						t.Fatalf("ordinary gray upgrade: %+v", p)
					}
				}
				old[0] ^= 1
				p = submit(old, copyDamage(w, h, 1, 2), 0)
				if p.first != 1 || p.grayEncoded != 0 {
					t.Fatalf("colored FIRST kept stale grayscale state: %+v", p)
				}
				p = submit(nil, nil, 8)
				if p.upgrades != 1 || p.grayEncoded != 0 {
					t.Fatalf("ordinary colored refinement failed: %+v", p)
				}
				old[0] ^= 1
				p = submit(old, copyDamage(w, h, 2, 3), 0)
				if p.grayEncoded != 1 {
					t.Fatalf("return to gray FIRST: %+v", p)
				}
				p = submit(nil, nil, 8)
				if p.upgrades != 1 || p.grayEncoded != 0 {
					t.Fatalf("return to ordinary gray upgrade: %+v", p)
				}
				return
			}
			actual := cpuCopyMove(0, 0, 128, 0, 64, 64)
			sequence := uint64(1)
			wantSource := 1
			if scenario == "unaligned-source" {
				actual = cpuCopyMove(3, 4, 128, 0, 64, 64)
				wantSource = 4
			}
			next := moveCPUPixels(old, w, h, progressiveBGRA, actual)
			if scenario == "copy-source-overwrite" {
				next[0] ^= 1
			}
			p = submit(next, copyDamage(w, h, sequence, sequence+1, actual.Destination), 0)
			if p.copies != 1 || p.copySourceRefinements != wantSource {
				t.Fatalf("gray Copy source completion: %+v", p)
			}
			if scenario == "copy-source-overwrite" && (p.first != 1 || p.grayEncoded != 0) {
				t.Fatalf("source completion used new colored state: %+v", p)
			}
		})
	}
}
