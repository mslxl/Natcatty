package cursoranim

import "time"

// VfxParams are the shared parameters of every VFX mode. The defaults match
// Neovide cursor settings: opacity 200/255, 500 ms particle lifetime, 200 ms
// highlight lifetime, density 0.7, speed 10 DIP/s, phase 1.5 and curl 1.0.
type VfxParams struct {
	Opacity           float32 // alpha ceiling, 0..1
	ParticleLifetime  time.Duration
	HighlightLifetime time.Duration
	Density           float32 // particles per cell-height travelled
	Speed             float32 // DIP/s
	Phase             float32 // railgun only
	Curl              float32 // railgun, torpedo and pixiedust rotation
}

// DefaultVfxParams returns Neovide's default cursor VFX parameters.
func DefaultVfxParams() VfxParams {
	return VfxParams{
		Opacity:           200.0 / 255.0,
		ParticleLifetime:  500 * time.Millisecond,
		HighlightLifetime: 200 * time.Millisecond,
		Density:           0.7,
		Speed:             10,
		Phase:             1.5,
		Curl:              1.0,
	}
}

// Options configures a State.
type Options struct {
	// AnimationLength is the full cursor move duration. Zero disables animation
	// (every frame snaps); DefaultOptions uses 150 ms.
	AnimationLength time.Duration
	// ShortAnimationLength is the duration of a one-to-two-cell horizontal typing
	// jump. DefaultOptions uses 40 ms.
	ShortAnimationLength time.Duration
	// TrailSize is 0..1: 1 stretches the rectangle the most (leading corners
	// arrive immediately), 0 keeps all corners at the full duration.
	TrailSize float32
	// VfxModes is the ordered list of enabled VFX. Empty disables VFX.
	VfxModes []Mode
	// Vfx holds the shared VFX parameters.
	Vfx VfxParams
	// Seed seeds the per-mode random streams. Zero picks a process-wide random
	// seed once.
	Seed uint64
	// ParticleLimit caps live particles per trail mode. Zero means 64; phone
	// renderers pass 24.
	ParticleLimit int
}

// DefaultOptions returns the desktop defaults: 150 ms animation, 40 ms short
// jump, maximum trail, no VFX and a 64-particle limit.
func DefaultOptions() Options {
	return Options{
		AnimationLength:      150 * time.Millisecond,
		ShortAnimationLength: 40 * time.Millisecond,
		TrailSize:            1.0,
		Vfx:                  DefaultVfxParams(),
		ParticleLimit:        64,
	}
}

// normalized clamps and defaults the parts of Options that tolerate zero values
// and drops unknown VFX modes while preserving order.
func (o Options) normalized() Options {
	if o.AnimationLength < 0 {
		o.AnimationLength = 0
	}
	if o.ShortAnimationLength <= 0 {
		o.ShortAnimationLength = 40 * time.Millisecond
	}
	o.TrailSize = clamp01(o.TrailSize)
	if o.ParticleLimit <= 0 {
		o.ParticleLimit = 64
	}
	if len(o.VfxModes) > 0 {
		modes := make([]Mode, 0, len(o.VfxModes))
		for _, m := range o.VfxModes {
			if m.valid() {
				modes = append(modes, m)
			}
		}
		if len(modes) == 0 {
			modes = nil
		}
		o.VfxModes = modes
	}
	return o
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
