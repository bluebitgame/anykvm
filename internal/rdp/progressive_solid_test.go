package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

type solidMergeCase struct {
	name            string
	w, h, want      int
	actions, colors []uint32
}

func solidMergeCases() []solidMergeCase {
	var cases []solidMergeCase
	makeCase := func(name string, w, h, want int, read func(int, int) (uint32, bool)) {
		cols, rows := (w+63)/64, (h+63)/64
		c := solidMergeCase{name: name, w: w, h: h, want: want, actions: make([]uint32, cols*rows), colors: make([]uint32, cols*rows)}
		for y := 0; y < rows; y++ {
			for x := 0; x < cols; x++ {
				color, active := read(x, y)
				i := y*cols + x
				c.colors[i] = color
				if active {
					c.actions[i] = 1
				} else {
					c.actions[i] = 3
				}
			}
		}
		cases = append(cases, c)
	}
	makeCase("720p", 1280, 720, 1, func(x, y int) (uint32, bool) { return 0x123456, true })
	makeCase("partial", 130, 131, 1, func(x, y int) (uint32, bool) { return 0x123456, true })
	makeCase("single", 1, 1, 1, func(x, y int) (uint32, bool) { return 0, true })
	makeCase("empty", 130, 131, 0, func(x, y int) (uint32, bool) { return 0, false })
	makeCase("horizontal", 321, 193, 4, func(x, y int) (uint32, bool) { return uint32(y), true })
	makeCase("vertical", 321, 193, 6, func(x, y int) (uint32, bool) { return uint32(x), true })
	makeCase("quadrants", 256, 256, 4, func(x, y int) (uint32, bool) { return uint32(x/2 + y/2*2), true })
	makeCase("ring", 320, 320, 4, func(x, y int) (uint32, bool) { return 0, x == 0 || y == 0 || x == 4 || y == 4 })
	makeCase("off-center", 448, 320, 1, func(x, y int) (uint32, bool) { return 0xabcdef, x >= 1 && x <= 4 && y >= 1 && y <= 3 })
	makeCase("alpha-ignored", 128, 128, 1, func(x, y int) (uint32, bool) { return uint32(x+y*2)<<24 | 0xabcdef, true })
	makeCase("holes", 193, 195, -1, func(x, y int) (uint32, bool) { return 0xffffff, (x+y)%2 == 0 })
	makeCase("max-width", 16384, 65, 1, func(x, y int) (uint32, bool) { return 0xffffff, true })
	makeCase("max-height", 65, 16384, 1, func(x, y int) (uint32, bool) { return 0xabcdef, true })
	makeCase("max-grid", 16384, 16384, 1, func(x, y int) (uint32, bool) { return 0x123456, true })
	random := rand.New(rand.NewSource(12345))
	for i := 0; i < 600; i++ {
		w, h := random.Intn(1024)+1, random.Intn(768)+1
		var palette [5]uint32
		for k := range palette {
			palette[k] = uint32(random.Intn(1 << 24))
		}
		makeCase(fmt.Sprintf("random-%d", i), w, h, -1, func(x, y int) (uint32, bool) {
			return palette[random.Intn(len(palette))] | uint32(random.Intn(256))<<24, random.Intn(4) != 0
		})
	}
	return cases
}
func solidMergeOutput(c solidMergeCase) []solidFillRect {
	return mergeSolidTiles(c.w, c.h, func(i int) (uint32, bool) { return c.colors[i], c.actions[i] == 1 })
}
func verifySolidMerge(t *testing.T, c solidMergeCase, rects []solidFillRect) {
	t.Helper()
	cols, rows := (c.w+63)/64, (c.h+63)/64
	seen := make([]bool, cols*rows)
	runs := 0
	for y := 0; y < rows; y++ {
		active := false
		var prev uint32
		for x := 0; x < cols; x++ {
			i := y*cols + x
			color := c.colors[i] | 0xff000000
			solid := c.actions[i] == 1
			if solid && (!active || prev != color) {
				runs++
			}
			prev, active = color, solid
		}
	}
	if len(rects) > runs {
		t.Fatalf("%s increased horizontal rectangle count: %d > %d", c.name, len(rects), runs)
	}
	if c.want >= 0 && len(rects) != c.want {
		t.Fatalf("%s got %d rectangles, want %d: %+v", c.name, len(rects), c.want, rects)
	}
	for _, fill := range rects {
		r := fill.rect
		if r.x < 0 || r.y < 0 || r.w < 1 || r.h < 1 || r.x+r.w > c.w || r.y+r.h > c.h || r.x%64 != 0 || r.y%64 != 0 || (r.x+r.w != c.w && (r.x+r.w)%64 != 0) || (r.y+r.h != c.h && (r.y+r.h)%64 != 0) {
			t.Fatalf("%s invalid bounds %+v", c.name, r)
		}
		for y := r.y / 64; y < (r.y+r.h+63)/64; y++ {
			for x := r.x / 64; x < (r.x+r.w+63)/64; x++ {
				i := y*cols + x
				if seen[i] || c.actions[i] != 1 || fill.color != c.colors[i]|0xff000000 {
					t.Fatalf("%s overlap, hole or color mismatch: tile=%d fill=%+v", c.name, i, fill)
				}
				seen[i] = true
			}
		}
	}
	for i, v := range seen {
		if v != (c.actions[i] == 1) {
			t.Fatalf("%s missing or extra tile %d", c.name, i)
		}
	}
	if !reflect.DeepEqual(rects, solidMergeOutput(c)) {
		t.Fatal("nondeterministic merge", c.name)
	}
}
func TestSolidQuadtreeCoverage(t *testing.T) {
	for _, c := range solidMergeCases() {
		verifySolidMerge(t, c, solidMergeOutput(c))
	}
}

func solidMergeCommands(c solidMergeCase) []byte {
	out := gpuconv.ProgressiveFrameOutput{Decisions: make([]gpuconv.ProgressiveTileDecision, len(c.actions)), Colors: c.colors}
	for i, a := range c.actions {
		if a == 1 {
			out.Decisions[i].Action = gpuconv.ProgressiveTileSolidFill
		}
	}
	// Non-fill leaves remain unchanged in the command-only reference plan.
	g := gpuProgressiveCodec{}
	plan, _, err := g.planSurfaceFrame(out, c.w, c.h, nil, false)
	if err != nil {
		panic(err)
	}
	return plan.commands
}
func TestSolidQuadtreeNativeGPUParity(t *testing.T) {
	compiler := os.Getenv("CC")
	if compiler == "" {
		var err error
		compiler, err = exec.LookPath("cc")
		if err != nil {
			t.Skip("C compiler unavailable")
		}
	}
	exe := filepath.Join(t.TempDir(), "solid-commands")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	strip := "-Wl,--gc-sections"
	if runtime.GOOS == "darwin" {
		strip = "-Wl,-dead_strip"
	}
	cmd := exec.Command(compiler, "-std=c11", "-O2", "-ffunction-sections", "-fdata-sections", "testdata/progressive_solid.c", strip, "-o", exe)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile native command fixture: %v\n%s", err, output)
	}
	cases := solidMergeCases()
	var input bytes.Buffer
	write := func(v any) {
		if err := binary.Write(&input, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	write(uint32(len(cases)))
	for _, c := range cases {
		write(uint32(c.w))
		write(uint32(c.h))
		write(uint32(len(c.actions)))
		write(c.actions)
		write(c.colors)
	}
	cmd = exec.Command(exe)
	cmd.Stdin = &input
	data, err := cmd.Output()
	if err != nil {
		t.Fatal("native command fixture", err)
	}
	output := bytes.NewReader(data)
	for _, c := range cases {
		var n uint32
		if err := binary.Read(output, binary.LittleEndian, &n); err != nil {
			t.Fatal(err)
		}
		if uint64(n) > uint64(output.Len()) {
			t.Fatal("truncated native commands")
		}
		actual := make([]byte, n)
		output.Read(actual)
		if expected := solidMergeCommands(c); !bytes.Equal(actual, expected) {
			t.Fatalf("%s native/Go commands differ:\n%x\n%x", c.name, actual, expected)
		}
	}
	if output.Len() != 0 {
		t.Fatal("extra native command bytes")
	}
}
