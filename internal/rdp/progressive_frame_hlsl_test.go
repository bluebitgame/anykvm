package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"encoding/binary"
	"reflect"
	"testing"
)

// Execute the shipped frame planner/selector and encoders together. The native
// D3D/Vulkan drivers submit this same graph, with the same snapshot ABI.
func hlslFrame(t *testing.T, c *shaderCompute, pixels []byte, w, h int, force, idle bool, first gpuconv.ProgressiveQuality, budget int, moves []gpuconv.SurfaceMove, candidates ...[]uint32) gpuconv.ProgressiveFrameOutput {
	t.Helper()
	s := &gpuconv.Surface{Width: w, Height: h, SharedTexture: 1}
	p, err := gpuconv.SurfaceMoveParameters(s, w, h, force, moves)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) > 0 {
		p[11] |= 2
		p = append(p, uint32(len(candidates[0])))
		p = append(p, candidates[0]...)
	}
	p = append(p, uint32(budget), uint32(first))
	p[2] = uint32(w * 4)
	var input []byte
	for _, v := range p {
		input = binary.LittleEndian.AppendUint32(input, v)
	}
	input = append(input, pixels...)
	m := make([]uint32, 16)
	m[0], m[1], m[2], m[3], m[4], m[14], m[15] = uint32(w), uint32(h), 6, uint32(first), uint32(budget), uint32(len(p)), 0x4652414d
	if force {
		m[5] = 1
	}
	if idle {
		m[6] = 1
	}
	data, header, err := c.Run(input, m)
	if err != nil {
		t.Fatal(err)
	}
	n := ((w + 63) / 64) * ((h + 63) / 64)
	if header[0] != uint32(n) || int(header[1]) > len(data) {
		t.Fatal("invalid frame snapshot")
	}
	snapshot := data[:header[1]]
	payload := data[header[1]:]
	word := func(i int) uint32 { return le.Uint32(snapshot[i*4:]) }
	out := gpuconv.ProgressiveFrameOutput{Decisions: make([]gpuconv.ProgressiveTileDecision, n), Colors: make([]uint32, n), Pending: word(n + 1)}
	for i := 0; i < n; i++ {
		v := word(i)
		if v>>16 != 0 {
			t.Fatalf("unfinished GPU decision %#x", v)
		}
		out.Decisions[i] = gpuconv.ProgressiveTileDecision{Action: gpuconv.ProgressiveTileAction(v & 255), Quality: gpuconv.ProgressiveQuality(v >> 8)}
		out.Colors[i] = word(n + 3 + i)
	}
	at := n*2 + 3
	for i := 0; i < 3; i++ {
		pass := &out.Passes[i]
		pass.Decision = gpuconv.ProgressiveTileDecision{Action: gpuconv.ProgressiveTileUpgrade, Quality: [3]gpuconv.ProgressiveQuality{first, 75, 100}[i]}
		if i == 0 {
			pass.Decision.Action = gpuconv.ProgressiveTileFirst
		}
		if i != 0 && (budget == 0 || first == 100) {
			continue
		}
		limit := n
		if i != 0 {
			limit = min(n, 8)
		}
		words := max(16, 8+limit)
		count := int(word(at))
		if count > limit {
			t.Fatal("invalid GPU count")
		}
		for j := 0; j < count; j++ {
			pass.Tiles = append(pass.Tiles, word(at+8+j))
		}
		slots := max(48, count*6)
		for j := 0; j < slots; j++ {
			pass.Lengths = append(pass.Lengths, word(at+words+j))
		}
		size := int(word(at + words + slots))
		if size != int(header[i+2]) || size > len(payload) {
			t.Fatal("invalid encoded size")
		}
		pass.Packed = append([]byte(nil), payload[:size]...)
		payload = payload[size:]
		at += words + 2*max(48, limit*6) + 16
	}
	if at*4 != len(snapshot) || len(payload) != 0 {
		t.Fatal("invalid final frame layout")
	}
	return out
}
func TestProgressiveHLSLFrameGraph(t *testing.T) {
	c := startShader(t, shaderExecutable(t)).(*shaderCompute)
	defer c.Close()
	const w, h = 1024, 576 // 144 upper-bound tiles, one FIRST exercises dense compaction.
	picture := progressivePixels(w, h, "solid")
	texture := progressivePixels(64, 64, "noise")
	put := func(index int, raw []byte) {
		x, y := (index%16)*64, (index/16)*64
		for row := 0; row < 64; row++ {
			copy(picture[((y+row)*w+x)*4:], raw[row*256:(row+1)*256])
		}
	}
	put(0, texture)
	check := func(o gpuconv.ProgressiveFrameOutput, index int, action gpuconv.ProgressiveTileAction, q gpuconv.ProgressiveQuality) {
		t.Helper()
		if d := o.Decisions[index]; d.Action != action || d.Quality != q {
			t.Fatalf("tile %d: got %+v want %d/%d", index, d, action, q)
		}
	}
	parity := func(o gpuconv.ProgressiveFrameOutput, phase int) {
		t.Helper()
		p := o.Passes[phase]
		if len(p.Tiles) != 1 || p.Tiles[0] != 0 {
			t.Fatalf("codec selection %+v", p.Tiles)
		}
		m := make([]uint32, 16)
		m[0], m[2], m[5] = 1, 6, 144
		if phase == 0 {
			m[3], m[4] = 0x100, 1
		} else {
			m[3], m[4] = uint32(0x100+phase), 2
		}
		raw := texture
		if phase != 0 {
			raw = make([]byte, 4)
		}
		encoded, lengths, err := c.Run(raw, m)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(encoded, p.Packed) {
			t.Fatalf("phase %d bytes differ", phase)
		}
		for i := 0; i < 6; i++ {
			if p.Lengths[i] != lengths[i] {
				t.Fatal("encoded lengths differ")
			}
		}
	}
	out := hlslFrame(t, c, picture, w, h, true, false, 50, 8, nil)
	check(out, 0, gpuconv.ProgressiveTileFirst, 50)
	if out.Pending != 1 {
		t.Fatal(out.Pending)
	}
	for i := 1; i < 144; i++ {
		check(out, i, gpuconv.ProgressiveTileSolidFill, 0)
	}
	parity(out, 0)
	baseFirst := append([]byte(nil), out.Passes[0].Packed...)
	out = hlslFrame(t, c, picture, w, h, false, false, 50, 8, nil)
	check(out, 0, gpuconv.ProgressiveTileUpgrade, 75)
	parity(out, 1)
	out = hlslFrame(t, c, picture, w, h, false, true, 50, 8, nil)
	check(out, 0, gpuconv.ProgressiveTileUpgrade, 100)
	parity(out, 2)
	out = hlslFrame(t, c, picture, w, h, false, false, 50, 8, nil)
	for i := 0; i < 144; i++ {
		check(out, i, gpuconv.ProgressiveTileNone, 0)
	}
	move := func(from, to int) gpuconv.SurfaceMove {
		return gpuconv.SurfaceMove{SourceX: from * 64, DestinationX: to * 64, Width: 64, Height: 64}
	}
	put(1, texture)
	out = hlslFrame(t, c, picture, w, h, false, false, 50, 8, []gpuconv.SurfaceMove{move(0, 1)})
	check(out, 1, gpuconv.ProgressiveTileCopy, 0)
	// Three intermediate positions are deliberately not submitted. The cumulative
	// map still addresses the last submitted image, so the GPU can validate it.
	for _, tile := range []int{2, 3, 4} {
		put(tile, texture)
	}
	out = hlslFrame(t, c, picture, w, h, false, false, 50, 8, []gpuconv.SurfaceMove{move(1, 4)})
	check(out, 4, gpuconv.ProgressiveTileCopy, 0)
	if !bytes.Equal(out.Passes[0].Packed, append(append([]byte(nil), baseFirst...), baseFirst...)) {
		t.Fatal("compacted nonzero cache indices changed FIRST bytes")
	}
	// Incomplete source tiles must be encoded, never copied from client precision.
	out = hlslFrame(t, c, picture, w, h, true, false, 50, 0, nil)
	put(5, texture)
	out = hlslFrame(t, c, picture, w, h, false, false, 50, 0, []gpuconv.SurfaceMove{move(0, 5)})
	check(out, 5, gpuconv.ProgressiveTileFirst, 50)
	if out.Colors[5] != gpuconv.ProgressiveCopySourceIncomplete {
		t.Fatal("partial source was not reported as ineligible for COPY")
	}
	check(out, 0, gpuconv.ProgressiveTileNone, 0)
	// Changed FIRST replaces pending refinement before any UPGRADE computation.
	changed := append([]byte(nil), texture...)
	changed[0] ^= 0xff
	put(0, changed)
	out = hlslFrame(t, c, picture, w, h, false, false, 50, 1, nil)
	check(out, 0, gpuconv.ProgressiveTileFirst, 50)
	for _, p := range out.Passes[1:] {
		for _, i := range p.Tiles {
			if i == 0 {
				t.Fatal("changed tile was upgraded")
			}
		}
	}
	out = hlslFrame(t, c, picture, w, h, true, false, 100, 0, nil)
	check(out, 0, gpuconv.ProgressiveTileFirst, 100)
	if out.Pending != 0 {
		t.Fatal("SIMPLE retained refinements")
	}
	out = hlslFrame(t, c, picture, w, h, false, false, 100, 0, nil)
	for i := 0; i < 144; i++ {
		check(out, i, gpuconv.ProgressiveTileNone, 0)
	}
}

// Exercise both sides of the sparse/dense mapping boundary. A noncontiguous
// selection also checks that dispatch slots remain separate from cache indices.
func TestProgressiveHLSLSparseFrameDispatch(t *testing.T) {
	c := startShader(t, shaderExecutable(t)).(*shaderCompute)
	defer c.Close()
	const w, h = 1024, 576
	texture := progressivePixels(64, 64, "noise")
	referenceMeta := make([]uint32, 16)
	referenceMeta[0], referenceMeta[2], referenceMeta[3], referenceMeta[4], referenceMeta[5] = 1, 6, 0x100, 1, 144
	want, lengths, err := c.Run(texture, referenceMeta)
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{0, 16, 127, 128, 129} {
		picture := progressivePixels(w, h, "solid")
		for i := 0; i < count; i++ {
			index := (i * 37) % 144
			x, y := index%16*64, index/16*64
			for row := 0; row < 64; row++ {
				copy(picture[((y+row)*w+x)*4:], texture[row*256:(row+1)*256])
			}
		}
		out := hlslFrame(t, c, picture, w, h, true, false, 50, 0, nil)
		p := out.Passes[0]
		if len(p.Tiles) != count || out.Pending != uint32(count) || len(out.Passes[1].Tiles)+len(out.Passes[2].Tiles) != 0 {
			t.Fatalf("count=%d: selection=%d pending=%d", count, len(p.Tiles), out.Pending)
		}
		if !bytes.Equal(p.Packed, bytes.Repeat(want, count)) {
			t.Fatalf("sparse/dense bytes differ count=%d", count)
		}
		for i := 0; i < count; i++ {
			for j := 0; j < 6; j++ {
				if p.Lengths[i*6+j] != lengths[j] {
					t.Fatalf("length differs count=%d stream=%d", count, i*6+j)
				}
			}
		}
		out = hlslFrame(t, c, picture, w, h, false, false, 50, 0, nil)
		if len(out.Passes[0].Tiles) != 0 || out.Pending != uint32(count) {
			t.Fatalf("zero-budget NONE lost pending quality count=%d", count)
		}
		for _, d := range out.Decisions {
			if d.Action != gpuconv.ProgressiveTileNone {
				t.Fatalf("zero-budget NONE contains %+v", d)
			}
		}
	}
}

func TestProgressiveHLSLDamageFrame(t *testing.T) {
	executable := shaderExecutable(t)
	a := startShader(t, executable).(*shaderCompute)
	b := startShader(t, executable).(*shaderCompute)
	defer a.Close()
	defer b.Close()
	const w, h = 193, 131
	pixels := progressivePixels(w, h, "noise")
	for step := 0; step < 5; step++ {
		if step == 1 || step == 3 {
			pixels[(70*w+70)*4] ^= 0x7f
		}
		var hinted gpuconv.ProgressiveFrameOutput
		if step == 0 || step == 4 {
			hinted = hlslFrame(t, a, pixels, w, h, false, false, 50, 8, nil)
		} else {
			var ids []uint32
			if step == 1 || step == 3 {
				ids = []uint32{5}
			}
			hinted = hlslFrame(t, a, pixels, w, h, false, false, 50, 8, nil, ids)
		}
		full := hlslFrame(t, b, pixels, w, h, false, false, 50, 8, nil)
		if !reflect.DeepEqual(hinted.Decisions, full.Decisions) || hinted.Pending != full.Pending {
			t.Fatalf("damage plan differs at step %d", step)
		}
		for phase := range hinted.Passes {
			x, y := hinted.Passes[phase], full.Passes[phase]
			if !reflect.DeepEqual(x.Tiles, y.Tiles) || !reflect.DeepEqual(x.Lengths, y.Lengths) || !bytes.Equal(x.Packed, y.Packed) {
				t.Fatalf("damage payload differs step %d phase %d", step, phase)
			}
		}
	}
}
