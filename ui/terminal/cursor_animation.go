package terminal

import (
	"slices"

	"github.com/mslxl/natcatty/ui/terminal/cursoranim"
)

// CursorAnimationOptions turns a terminal's configured cursor animation into
// the shared core's options. A disabled animation is a zero length, which the
// core snaps every frame; a zero length in an enabled setting means the default
// 150 ms, a zero particle limit the desktop budget of 64, and unknown VFX names
// are dropped. Both the native view and the Lens/appview renderers use it, so
// the setting means the same thing on every shell.
func CursorAnimationOptions(a CursorAnimation) cursoranim.Options {
	o := cursoranim.DefaultOptions()
	if a.Length > 0 {
		o.AnimationLength = a.Length
	}
	if !a.Enabled {
		o.AnimationLength = 0
	}
	o.TrailSize = a.TrailSize
	if a.ParticleLimit > 0 {
		o.ParticleLimit = a.ParticleLimit
	}
	for _, name := range a.VfxModes {
		if mode, ok := cursoranim.ParseMode(name); ok {
			o.VfxModes = append(o.VfxModes, mode)
		}
	}
	return o
}

// SameCursorAnimationOptions reports whether two option sets draw the same, so
// a renderer only reconfigures the core when the setting actually changed.
func SameCursorAnimationOptions(a, b cursoranim.Options) bool {
	return a.AnimationLength == b.AnimationLength &&
		a.ShortAnimationLength == b.ShortAnimationLength &&
		a.TrailSize == b.TrailSize &&
		slices.Equal(a.VfxModes, b.VfxModes) &&
		a.Vfx == b.Vfx &&
		a.Seed == b.Seed &&
		a.ParticleLimit == b.ParticleLimit
}
