package gamestream

import (
	"anykvm/internal/logging"
	"fmt"
	"math"
)

type pointerGeometry struct {
	w, h, ow, oh int
	native       bool
}

// Accessed under inputState.mu. Normalized shadow coordinates retain fractional
// pixels when relative input must be delivered through an absolute-only path.
type pointerState struct {
	target           any
	mode             string
	targetMode       string
	geometry         pointerGeometry
	canvasW, canvasH int
	x, y             float64
	anchor           bool
	seen             uint8
	inAbs, inRel     uint64
	outAbs, outRel   uint64
}

func (i *inputState) pointerContext() (string, pointerGeometry) {
	provider := i.pointerPolicy
	if provider == nil {
		provider = i.hid
	}
	var target any
	mode := "auto"
	if policy, ok := provider.(interface{ PointerInputPolicy() (any, string) }); ok {
		target, mode = policy.PointerInputPolicy()
	}
	targetMode := mode
	if mode != "absolute" {
		if peer, ok := provider.(interface{ RDPRelativeMouseAvailable() bool }); ok && !peer.RDPRelativeMouseAvailable() {
			mode = "absolute"
		}
	}
	i.geometryMu.Lock()
	g := pointerGeometry{i.sourceW, i.sourceH, i.outputW, i.outputH, i.nativeEncoded}
	i.geometryMu.Unlock()
	if g.w <= 0 || g.h <= 0 {
		g.w, g.h = g.ow, g.oh
	}
	if g.w <= 0 || g.h <= 0 {
		g.w, g.h = i.pointer.canvasW, i.pointer.canvasH
	}
	p := &i.pointer
	if target != p.target || g != p.geometry || mode != p.mode || targetMode != p.targetMode {
		if target != p.target || g != p.geometry {
			p.x, p.y = .5, .5
		}
		p.target, p.mode, p.geometry, p.anchor, p.seen = target, mode, g, false, 0
		p.targetMode = targetMode
	}
	return mode, g
}

func (i *inputState) recordPointer(relative, outputRelative bool) {
	p := &i.pointer
	index := uint8(0)
	input, output := "absolute", "absolute"
	if relative {
		p.inRel++
		index |= 1
		input = "relative"
	} else {
		p.inAbs++
	}
	if outputRelative {
		p.outRel++
		index |= 2
		output = "relative"
	} else {
		p.outAbs++
	}
	if p.seen&(1<<index) == 0 {
		p.seen |= 1 << index
		logging.Infof("gamestream: pointer input=%s target_mode=%s effective_mode=%s output=%s source=%dx%d canvas=%dx%d", input, p.targetMode, p.mode, output, p.geometry.w, p.geometry.h, p.canvasW, p.canvasH)
	}
}

func (i *inputState) pointerSummary() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	p := &i.pointer
	result := fmt.Sprintf(" pointer_input_absolute=%d pointer_input_relative=%d pointer_output_absolute=%d pointer_output_relative=%d pointer_effective_mode=%s", p.inAbs, p.inRel, p.outAbs, p.outRel, p.mode)
	p.inAbs, p.inRel, p.outAbs, p.outRel = 0, 0, 0, 0
	return result
}

func (i *inputState) relativePointer(dx, dy int) error {
	mode, g := i.pointerContext()
	p := &i.pointer
	p.anchor = false
	if g.w > 1 && g.h > 1 {
		p.x = max(0, min(1, p.x+float64(dx)/float64(g.w-1)))
		p.y = max(0, min(1, p.y+float64(dy)/float64(g.h-1)))
	}
	if mode == "absolute" {
		if g.w <= 1 || g.h <= 1 {
			return nil // Wait for stream geometry rather than inventing a scale.
		}
		if err := i.hid.MouseMove(int(p.x*32767), int(p.y*32767)); err != nil {
			return err
		}
		i.recordPointer(true, false)
		return nil
	}
	if err := i.hid.MouseMoveRel(dx, dy); err != nil {
		return err
	}
	i.recordPointer(true, true)
	return nil
}

func (i *inputState) absolutePointer(px, py, w, h int) error {
	// Moonlight's wire dimensions already equal reference size minus one.
	i.pointer.canvasW, i.pointer.canvasH = w+1, h+1
	mode, g := i.pointerContext()
	x, y := float64(px)/float64(w), float64(py)/float64(h)
	if g.native && g.ow > 0 && g.oh > 0 {
		x, y = removePointerPadding(x, y, float64(g.ow)/float64(g.oh), float64(w+1)/float64(h+1))
	}
	if g.w > 0 && g.h > 0 && g.ow > 0 && g.oh > 0 {
		x, y = removePointerPadding(x, y, float64(g.w)/float64(g.h), float64(g.ow)/float64(g.oh))
	}
	x, y = max(0, min(1, x)), max(0, min(1, y))
	p := &i.pointer
	oldX, oldY, anchor := p.x, p.y, p.anchor
	p.x, p.y, p.anchor = x, y, true
	if mode == "relative" {
		if !anchor {
			p.inAbs++
			return nil // The first absolute sample establishes a position, not a jump.
		}
		dx := int(math.Round(x*float64(g.w-1))) - int(math.Round(oldX*float64(g.w-1)))
		dy := int(math.Round(y*float64(g.h-1))) - int(math.Round(oldY*float64(g.h-1)))
		if err := i.hid.MouseMoveRel(dx, dy); err != nil {
			return err
		}
		i.recordPointer(false, true)
		return nil
	}
	if err := i.hid.MouseMove(int(x*32767), int(y*32767)); err != nil {
		return err
	}
	i.recordPointer(false, false)
	return nil
}
