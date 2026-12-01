// Package cursoranim is the terminal cursor animation core shared by the native
// terminal view and the Lens/appview renderer.
//
// It is a leaf package: it depends only on the standard library (time, math and
// math/rand/v2) so both renderers can own a State without pulling in MyGo. A
// renderer computes the cursor's destination rectangle in DIP (cell alignment,
// wide-character block width, bar/underline thickness and so on) and feeds it to
// Update; Update advances the four corner springs, the particle trails and the
// point highlights, and returns the four corner positions plus the ordered VFX
// draw list.
//
// The maths follows Neovide's cursor renderer (ee4fbb2c): four corners, each
// with an x/y critically damped spring, per-corner animation lengths derived
// from the movement direction and trail size, and the six cursor VFX modes.
// See docs/research/neovide-cursor-animation.md and
// docs/research/neovide-cursor-vfx.md.
package cursoranim

import "time"

// Point is a position in DIP.
type Point struct{ X, Y float32 }

// Rect is a rectangle in DIP. X/Y is the top-left corner.
type Rect struct{ X, Y, W, H float32 }

// RGBA is a colour with components in 0..1.
type RGBA struct{ R, G, B, A float32 }

// Mode names one cursor VFX mode.
type Mode string

const (
	ModeRailgun   Mode = "railgun"
	ModeTorpedo   Mode = "torpedo"
	ModePixiedust Mode = "pixiedust"
	ModeSonicboom Mode = "sonicboom"
	ModeRipple    Mode = "ripple"
	ModeWireframe Mode = "wireframe"
)

// ParseMode maps a configuration string to a Mode. Unknown values report false
// and are meant to be ignored by the caller.
func ParseMode(s string) (Mode, bool) {
	m := Mode(s)
	if m.valid() {
		return m, true
	}
	return "", false
}

func (m Mode) valid() bool {
	switch m {
	case ModeRailgun, ModeTorpedo, ModePixiedust, ModeSonicboom, ModeRipple, ModeWireframe:
		return true
	}
	return false
}

// isTrail reports whether m is one of the particle trail modes.
func (m Mode) isTrail() bool {
	switch m {
	case ModeRailgun, ModeTorpedo, ModePixiedust:
		return true
	}
	return false
}

// isHighlight reports whether m is one of the point highlight modes.
func (m Mode) isHighlight() bool {
	switch m {
	case ModeSonicboom, ModeRipple, ModeWireframe:
		return true
	}
	return false
}

// Input is one frame's worth of renderer-supplied state.
type Input struct {
	// Now is the renderer's current time (p.Now()/c.Now()). Never the wall clock
	// directly, so headless tests can drive a deterministic clock.
	Now time.Time
	// Target is the cursor's final rectangle in DIP after cell alignment, shape
	// and wide-character handling.
	Target Rect
	// CellWidth and CellHeight are the grid cell metrics in DIP.
	CellWidth  float32
	CellHeight float32
	// ViewportHeight enables the "teleport" snap when the target centre jumps by
	// more than half the viewport. Zero disables the check.
	ViewportHeight float32
	// CursorColor is the cursor background colour; VFX particles and highlights
	// take their RGB from it.
	CursorColor RGBA
	// Visible and Focused make the cursor eligible for animation. Either being
	// false snaps the cursor to its target every frame.
	Visible bool
	Focused bool
	// ReduceMotion snaps every frame.
	ReduceMotion bool
	// Snap forces a snap this frame (resize, font/DPI, alt-screen, tab/pane or
	// focus switches, animation turned on).
	Snap bool
	// ShapeChanged is the renderer's explicit shape-change override: restart
	// highlights and clear the particle remainder without snapping.
	ShapeChanged bool
}

// EffectKind identifies how the renderer should draw an Effect.
type EffectKind int

const (
	// EffectStrokeCircle is a stroked circle: railgun/torpedo particles and the
	// ripple highlight.
	EffectStrokeCircle EffectKind = iota
	// EffectFillCircle is a filled circle: the sonicboom highlight.
	EffectFillCircle
	// EffectFillSquare is a filled square: pixiedust particles.
	EffectFillSquare
	// EffectStrokeSquare is a stroked square: the wireframe highlight.
	EffectStrokeSquare
)

// Effect is one VFX primitive in DIP. It unifies particles and point highlights;
// renderers draw Effects in order.
type Effect struct {
	Kind      EffectKind
	Center    Point
	Size      float32 // diameter or side length, DIP
	Thickness float32 // stroke width for stroked kinds; zero for fills
	Rotation  float32 // radians
	Color     RGBA    // RGB from the cursor background colour; A is always 1
	Alpha     float32 // 0..1, multiplied by Color
}

// Output is the result of one Update. Effects is only valid until the next
// Update.
type Output struct {
	// Quad is the four animated corners in TL, TR, BR, BL order.
	Quad [4]Point
	// Effects is ordered by Options.VfxModes; drawing them in slice order gives
	// Neovide's layering (later modes on top).
	Effects []Effect
	// Active reports that a spring, particle or highlight still needs another
	// frame.
	Active bool
	// Moving reports that at least one corner spring has not converged yet.
	Moving bool
	// Moved reports that the target rectangle changed relative to the previous
	// frame. Renderers reset the blink timer on it.
	Moved bool
	// Snapped reports that this frame snapped: corners are already at the target
	// and all VFX state was cleared.
	Snapped bool
	// ShapeChanged reports that the cursor shape changed: same target X/Y with a
	// different W/H, or an explicit Input.ShapeChanged. Renderers reset the blink
	// timer on it too.
	ShapeChanged bool
}
