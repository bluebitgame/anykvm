//go:build cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"bytes"
	"fmt"
	"testing"
)

func TestSolidQuadtreeNativeCPUPackets(t *testing.T) {
	for _, quality := range []int{50, 100} {
		for _, c := range solidMergeCases()[:7] {
			if c.name == "empty" {
				continue
			}
			t.Run(fmt.Sprintf("%s/q%d", c.name, quality), func(t *testing.T) {
				cpu := streamTestBackend(t)
				pixels := make([]byte, c.w*c.h*4)
				cols := (c.w + 63) / 64
				for y := 0; y < c.h; y++ {
					for x := 0; x < c.w; x++ {
						color := c.colors[y/64*cols+x/64]
						at := (y*c.w + x) * 4
						pixels[at], pixels[at+1], pixels[at+2], pixels[at+3] = byte(color), byte(color>>8), byte(color>>16), byte(color>>24)
					}
				}
				owner := framebuf.New(pixels, nil)
				f, err := cpu.Submit(pixels, owner, c.w, c.h, quality, 0, progressiveBGRA, true)
				owner.Release()
				if err != nil {
					t.Fatal(err)
				}
				plan, err := f.Plan()
				if err != nil {
					t.Fatal(err)
				}
				var commands []byte
				_, err = f.Stream(1, false, func(data []byte, kind int, final bool) error {
					if kind == 1 {
						commands = append(commands, data...)
					} else if len(data) != 0 {
						t.Fatal("solid frame emitted codec data")
					}
					return nil
				})
				f.Release()
				if err != nil {
					t.Fatal(err)
				}
				if plan.solid != len(c.actions) || plan.first != 0 || plan.pending != 0 {
					t.Fatalf("unexpected solid state %+v", plan)
				}
				if expected := solidMergeCommands(c); !bytes.Equal(commands, expected) {
					t.Fatalf("CPU/Go SolidFill differs:\n%x\n%x", commands, expected)
				}
			})
		}
	}
}
