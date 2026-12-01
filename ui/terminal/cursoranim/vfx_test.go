package cursoranim

import (
	"testing"
	"time"
)

func TestParticleCountAndRemainder(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 3
	opts.VfxModes = []Mode{ModeRailgun}
	opts.ParticleLimit = 1000
	opts.Vfx.Density = 0.7
	s, now := primeState(t, opts)
	mode := s.modes[0]

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(0, testCellHeight)))
	if len(mode.particles) != 0 {
		t.Fatalf("0.7 particles should spawn none, got %d", len(mode.particles))
	}
	approx(t, mode.remainder, 0.7, "first remainder")

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(0, 2*testCellHeight)))
	if len(mode.particles) != 1 {
		t.Fatalf("1.4 particles should spawn one, got %d", len(mode.particles))
	}
	approx(t, mode.remainder, 0.4, "second remainder")
}

func TestParticleLimitPerMode(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 4
	opts.VfxModes = []Mode{ModeRailgun, ModeTorpedo, ModePixiedust}
	opts.ParticleLimit = 5
	opts.Vfx.Density = 2
	s, now := primeState(t, opts)

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(100*testCellWidth, 0)))

	for i, mode := range s.modes {
		if len(mode.particles) > opts.ParticleLimit {
			t.Fatalf("mode %d kept %d particles, limit %d", i, len(mode.particles), opts.ParticleLimit)
		}
	}
}

func TestParticleAlphaDecays(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 5
	opts.VfxModes = []Mode{ModePixiedust}
	opts.Vfx.Density = 1
	s, now := primeState(t, opts)

	now = now.Add(time.Millisecond)
	out := s.Update(testInput(now, rectOf(5*testCellWidth, 0)))
	if len(out.Effects) == 0 {
		t.Fatal("expected pixiedust particles")
	}
	firstAlpha := out.Effects[0].Alpha

	now = now.Add(50 * time.Millisecond)
	out = s.Update(testInput(now, rectOf(5*testCellWidth, 0)))
	if len(out.Effects) == 0 {
		t.Fatal("particles died too early")
	}
	if out.Effects[0].Alpha >= firstAlpha {
		t.Fatalf("alpha did not decay: %v -> %v", firstAlpha, out.Effects[0].Alpha)
	}

	for i := 0; i < 20 && len(out.Effects) > 0; i++ {
		now = now.Add(100 * time.Millisecond)
		out = s.Update(testInput(now, rectOf(5*testCellWidth, 0)))
	}
	if len(out.Effects) != 0 {
		t.Fatal("particles never faded out")
	}
}

func TestMultiModeRenderOrder(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 6
	opts.VfxModes = []Mode{ModeSonicboom, ModeRipple, ModeWireframe}
	s, now := primeState(t, opts)

	now = now.Add(10 * time.Millisecond)
	out := s.Update(testInput(now, rectOf(5*testCellWidth, 0)))

	want := []EffectKind{EffectFillCircle, EffectStrokeCircle, EffectStrokeSquare}
	if len(out.Effects) != len(want) {
		t.Fatalf("got %d effects, want %d", len(out.Effects), len(want))
	}
	for i, kind := range want {
		if out.Effects[i].Kind != kind {
			t.Fatalf("effect %d kind = %v, want %v", i, out.Effects[i].Kind, kind)
		}
	}
}

func TestFixedSeedIsDeterministic(t *testing.T) {
	run := func() []particle {
		opts := DefaultOptions()
		opts.Seed = 1234
		opts.VfxModes = []Mode{ModeTorpedo, ModePixiedust}
		opts.Vfx.Density = 1
		s, now := primeState(t, opts)
		for i := 0; i < 10; i++ {
			now = now.Add(16 * time.Millisecond)
			target := rectOf(float32(i%3)*testCellWidth, float32(i%2)*testCellHeight)
			s.Update(testInput(now, target))
		}
		var particles []particle
		for _, mode := range s.modes {
			particles = append(particles, mode.particles...)
		}
		return particles
	}

	a := run()
	b := run()
	if len(a) != len(b) {
		t.Fatalf("particle counts differ: %d vs %d", len(a), len(b))
	}
	if len(a) == 0 {
		t.Fatal("scenario produced no particles")
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("particle %d differs:\n%+v\n%+v", i, a[i], b[i])
		}
	}
}

func TestHighlightRestartsOnMoveAndShapeChange(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 7
	opts.VfxModes = []Mode{ModeRipple}
	s, now := primeState(t, opts)
	mode := s.modes[0]

	now = now.Add(100 * time.Millisecond)
	s.Update(testInput(now, rectOf(5*testCellWidth, 0)))
	if mode.highlightT <= 0 || mode.highlightT >= 1 {
		t.Fatalf("highlight should be mid-run, t=%v", mode.highlightT)
	}

	// A further move restarts the highlight; dt==0 leaves it at the start.
	out := s.Update(testInput(now, rectOf(6*testCellWidth, 0)))
	if out.Snapped {
		t.Fatal("did not expect a snap")
	}
	if mode.highlightT != 0 {
		t.Fatalf("move did not restart the highlight: t=%v", mode.highlightT)
	}

	now = now.Add(100 * time.Millisecond)
	s.Update(testInput(now, rectOf(6*testCellWidth, 0)))
	if mode.highlightT <= 0 {
		t.Fatal("highlight did not advance")
	}

	// Same position, different height: a shape change restarts it.
	out = s.Update(testInput(now, Rect{X: 6 * testCellWidth, Y: 0, W: testCellWidth, H: 2 * testCellHeight}))
	if !out.ShapeChanged {
		t.Fatal("expected a shape change")
	}
	if mode.highlightT != 0 {
		t.Fatalf("shape change did not restart the highlight: t=%v", mode.highlightT)
	}
}

func TestHighlightLifetimeZeroShowsNothing(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 8
	opts.VfxModes = []Mode{ModeSonicboom}
	opts.Vfx.HighlightLifetime = 0
	s, now := primeState(t, opts)

	now = now.Add(100 * time.Millisecond)
	out := s.Update(testInput(now, rectOf(5*testCellWidth, 0)))
	if len(out.Effects) != 0 {
		t.Fatalf("highlight_lifetime<=0 should show nothing, got %d effects", len(out.Effects))
	}
	if s.modes[0].highlightT != 1 {
		t.Fatalf("highlight clock = %v, want 1", s.modes[0].highlightT)
	}
	if s.vfxActive() {
		t.Fatal("a disabled highlight must not keep the VFX loop running")
	}
}
