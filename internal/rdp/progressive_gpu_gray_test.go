//go:build (darwin || windows || linux) && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"bytes"
	"image"
	"os"
	"reflect"
	"testing"
)

func TestNativeGPUGrayscaleClassification(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for compute grayscale classification")
	}
	cpu := streamTestBackend(t).(*nativeCPUStream)
	reference := streamTestBackend(t)
	gpu, err := newNativeGPUStreamExport(6, true, cpu, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gpu.Close()
	const w, h = 130, 131
	context := false
	referenceContext := false
	for frame := 0; frame < 4; frame++ {
		pixels := make([]byte, w*h*4)
		for i := 0; i < w*h; i++ {
			v := byte(i*17 + i/w*37 + frame)
			pixels[i*4], pixels[i*4+1], pixels[i*4+2], pixels[i*4+3] = v, v, v, byte(i+frame)
		}
		want := uint32(9)
		if frame == 1 || frame == 2 {
			pixels[len(pixels)-4+frame-1] ^= 1
			want--
		}
		f, err := gpu.Submit(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := f.Plan()
		if err != nil {
			f.Release()
			t.Fatal(err)
		}
		if plan.grayFirst != want {
			f.Release()
			t.Fatalf("frame %d: gray FIRST=%d, want %d", frame, plan.grayFirst, want)
		}
		var packets [][]byte
		context, err = f.Stream(uint32(frame+1), context, func(data []byte, kind int, _ bool) error {
			if kind == 0 && len(data) != 0 {
				packets = append(packets, bytes.Clone(data))
			}
			return nil
		})
		if err != nil {
			f.Release()
			t.Fatal(err)
		}
		f.(*nativeGPUFrame).completePlan(&plan)
		f.Release()
		if plan.grayEncoded != want {
			t.Fatalf("frame %d: gray CPU encodes=%d, want %d", frame, plan.grayEncoded, want)
		}
		owner := framebuf.New(pixels, nil)
		ref, err := reference.Submit(pixels, owner, w, h, 100, 0, progressiveBGRA, false)
		owner.Release()
		if err != nil {
			t.Fatal(err)
		}
		_, expected, nextContext := nativeGPUFramePackets(t, ref, uint32(frame+1), referenceContext)
		referenceContext = nextContext
		if !reflect.DeepEqual(streamTestTiles(t, packets), streamTestTiles(t, expected)) {
			t.Fatalf("frame %d: audited grayscale changed CPU tile bytes", frame)
		}
	}
}

func TestNativeGPUICT8GrayscaleRefinement(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for ICT8 preprocessing")
	}
	for _, quality := range []int{50, 100} {
		cpu := streamTestBackend(t).(*nativeCPUStream)
		reference := streamTestBackend(t)
		gpu, err := newNativeGPUStreamExport(6, true, cpu, 3)
		if err != nil {
			t.Fatal(err)
		}
		const w, h = 130, 131
		pixels := make([]byte, w*h*4)
		for i := 0; i < w*h; i++ {
			v := byte(i*17 + i/w*37)
			pixels[i*4], pixels[i*4+1], pixels[i*4+2], pixels[i*4+3] = v, v, v, 255
		}
		actualContext, referenceContext := false, false
		for step := 0; step < 4; step++ {
			var input []byte
			if step == 0 {
				input = pixels
			}
			actual, err := gpu.Submit(nil, input, nil, progressiveBGRA, w, h, quality, 16, false, nil)
			if err != nil {
				gpu.Close()
				t.Fatal(err)
			}
			var owner *framebuf.Buffer
			if input != nil {
				owner = framebuf.New(input, nil)
			}
			want, err := reference.Submit(input, owner, w, h, quality, 16, progressiveBGRA, false)
			if owner != nil {
				owner.Release()
			}
			if err != nil {
				actual.Release()
				gpu.Close()
				t.Fatal(err)
			}
			pa, a, ca := nativeGPUFramePackets(t, actual, uint32(step+1), actualContext)
			pb, b, cb := nativeGPUFramePackets(t, want, uint32(step+1), referenceContext)
			actualContext, referenceContext = ca, cb
			if pa.first != pb.first || pa.upgrades != pb.upgrades || pa.pending != pb.pending || !reflect.DeepEqual(streamTestTiles(t, a), streamTestTiles(t, b)) {
				gpu.Close()
				t.Fatalf("quality %d step %d: ICT8 changed exact gray coefficients or refinement", quality, step)
			}
		}
		gpu.Close()
	}
}

func TestNativeGPUPreprocessingCopySnapshot(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for retained copy comparison")
	}
	gpu, err := newNativeGPUStream(6, true, streamTestBackend(t).(*nativeCPUStream))
	if err != nil {
		t.Fatal(err)
	}
	defer gpu.Close()
	const w, h = 256, 128
	pixels := progressivePixels(w, h, "noise")
	initial := copyDamage(w, h, 0, 1)
	initial.Window.Bounds = image.Rect(3, 4, 67, 68)
	f, err := gpu.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, initial)
	if err != nil {
		t.Fatal(err)
	}
	_, _, context := nativeGPUFramePackets(t, f, 1, false)
	move := cpuCopyMove(3, 4, 128, 0, 64, 64)
	next := moveCPUPixels(pixels, w, h, progressiveBGRA, move)
	damage := copyDamage(w, h, 1, 2, move.Destination)
	damage.Window.Bounds = move.Destination
	f, err = gpu.SubmitDamage(nil, next, nil, progressiveBGRA, w, h, 100, 0, false, damage)
	if err != nil {
		t.Fatal(err)
	}
	plan, _, _ := nativeGPUFramePackets(t, f, 2, context)
	if plan.copies != 1 || plan.first != 0 {
		t.Fatalf("unaligned retained source: copies=%d first=%d", plan.copies, plan.first)
	}
}
