//go:build darwin && cgo

package gpuconv

import (
	"anykvm/internal/pixelconv"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func planarReferenceTile(pixels []byte, w, h, id int) []byte {
	tx, ty := id%((w+63)/64)*64, id/((w+63)/64)*64
	input, output := make([]byte, 16384), make([]byte, 6144)
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			offset := (min(h-1, ty+y)*w + min(w-1, tx+x)) * 4
			copy(input[(y*64+x)*4:][:4], pixels[offset:][:4])
		}
	}
	pixelconv.BGRAToYCoCg420(output, input, 256, 64, 64)
	return output
}

func TestMetalPlanarExportExactPlanes(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native Metal correctness")
	}
	directory := t.TempDir()
	executable := filepath.Join(directory, "planar-export")
	if out, err := exec.Command("clang", "-fblocks", "-fno-objc-arc", "-O2", "testdata/planar_export_metal.m", "-framework", "Foundation", "-framework", "Metal", "-framework", "CoreVideo", "-o", executable).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	for _, size := range [][2]int{{1, 1}, {3, 5}, {64, 64}, {65, 67}, {129, 131}} {
		w, h := size[0], size[1]
		pixels := analyzerPixels(w, h, PixelBGRA)
		// Exercise signed chroma, ignored alpha and rounding at channel limits.
		for i := 0; i < len(pixels); i += 13 {
			pixels[i] = []byte{0, 16, 128, 235, 255}[i%5]
		}
		packed := pixels
		path := filepath.Join(directory, "pixels")
		if err := os.WriteFile(path, packed, 0600); err != nil {
			t.Fatal(err)
		}
		for _, private := range []int{0, 1} {
			t.Run(fmt.Sprintf("%dx%d/private%d", w, h, private), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, executable, "shaders/progressive_surface.metal", path, fmt.Sprint(w), fmt.Sprint(h), fmt.Sprint(private))
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				got, err := cmd.Output()
				if err != nil {
					t.Fatalf("native export: %v\n%s", err, stderr.String())
				}
				n := ((w + 63) / 64) * ((h + 63) / 64)
				if len(got) != n*6144 {
					t.Fatal("incorrect compact output length")
				}
				for i := 0; i < n; i++ {
					if !bytes.Equal(got[i*6144:][:6144], planarReferenceTile(pixels, w, h, n-1-i)) {
						t.Fatalf("tile %d differs from CPU planes", n-1-i)
					}
				}
			})
		}
	}
}

func TestMetalPlanarPreprocessingGraph(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native Metal correctness")
	}
	executable := compileFramePreprocessorMetal(t)
	const w, h = 130, 70
	for _, mode := range []string{"planar", "planar-odd-copy"} {
		pixels := analyzerPixels(w, h, PixelBGRA)
		if mode == "planar-odd-copy" {
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					i := (y*w + x) * 4
					v := byte(x % 63)
					pixels[i], pixels[i+1], pixels[i+2] = v, v*3, v*7
				}
			}
		}
		for _, private := range []int{0, 1} {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			cmd := exec.CommandContext(ctx, executable, "shaders/progressive_surface.metal", "0", fmt.Sprint(private), mode)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			data, err := cmd.Output()
			cancel()
			if err != nil {
				t.Fatalf("graph: %v\n%s", err, stderr.String())
			}
			r := bytes.NewReader(data)
			read := func() uint32 {
				var v uint32
				if err := binary.Read(r, binary.LittleEndian, &v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			for frame := 0; frame < 4; frame++ {
				for stage := 0; stage < 3; stage++ {
					count := read()
					ids := make([]uint32, count)
					for i := range ids {
						ids[i] = read()
					}
					payload := make([]byte, read())
					if _, err := io.ReadFull(r, payload); err != nil {
						t.Fatal(err)
					}
					wantCount := uint32(0)
					if frame == 0 && stage == 0 {
						wantCount = 6
					}
					if count != wantCount || len(payload) != int(count)*6144 {
						t.Fatalf("frame%d stage%d: incorrect compact FIRST count", frame, stage)
					}
					for i, id := range ids {
						if !bytes.Equal(payload[i*6144:][:6144], planarReferenceTile(pixels, w, h, int(id))) {
							t.Fatal("graph payload differs from CPU planes")
						}
					}
				}
				for i := 0; i < 15; i++ {
					value := read()
					if i < 6 {
						want := uint32(0)
						if frame == 0 {
							want = uint32(TileFirst) | uint32(TileQuality100)<<8
						}
						if frame > 0 && i == 1 && mode == "planar-odd-copy" {
							want = uint32(TileCopy)
						}
						if value != want {
							t.Fatal("Planar export changed frame decisions")
						}
					}
				}
			}
			if r.Len() != 0 {
				t.Fatal("trailing graph data")
			}
		}
	}
}
