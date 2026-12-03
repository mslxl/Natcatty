package cursoranim

import (
	"math"
	"slices"
	"time"
)

// maxSubstep caps the integration step at 1/120 s so a slow or stalled frame
// cannot make the analytic spring jump.
const maxSubstep = time.Second / 120

// maxSubsteps caps the number of integration steps per frame. Combined with the
// 100 ms dt clamp this keeps every step at or below maxSubstep.
const maxSubsteps = 12

// dtClamp caps a single frame's simulated time.
const dtClamp = 100 * time.Millisecond

// corner is one cursor corner: its x/y springs, its previous destination (the
// anchor that turns the spring residual into an absolute position) and the
// animation length fixed by the last jump.
type corner struct {
	x        CriticallyDampedSpring
	y        CriticallyDampedSpring
	prevDest Point
	duration time.Duration
}

// State advances one visible cursor's animation and VFX. It is owned by the
// renderer, called on the main thread without locking, and is not safe for
// concurrent use.
type State struct {
	opts Options

	corners     [4]corner
	prevTarget  Rect
	initialized bool
	lastNow     time.Time

	modes   []*vfxMode
	effects []Effect
}

// SetOptions applies new options.
//
// A changed VfxModes list rebuilds every VFX mode, dropping particles and
// highlights and reseeding the per-mode random streams. AnimationLength and
// TrailSize take effect on the next move without interrupting the current one.
// Seed and ParticleLimit take effect immediately.
func (s *State) SetOptions(o Options) {
	o = o.normalized()
	modesChanged := !slices.Equal(s.opts.VfxModes, o.VfxModes)
	seedChanged := s.opts.Seed != o.Seed
	s.opts = o
	if modesChanged {
		s.rebuildVfx()
	} else if seedChanged {
		s.reseedVfx()
	}
}

func (s *State) rebuildVfx() {
	base := s.baseSeed()
	modes := make([]*vfxMode, 0, len(s.opts.VfxModes))
	for i, m := range s.opts.VfxModes {
		modes = append(modes, newVfxMode(m, base, i))
	}
	s.modes = modes
}

func (s *State) reseedVfx() {
	base := s.baseSeed()
	for i, m := range s.modes {
		m.rng = newRand(base, i)
	}
}

// Update advances the animation by the time elapsed since the previous call and
// returns the four corner positions and the VFX draw list. The returned Effects
// slice is owned by the State and is only valid until the next Update.
func (s *State) Update(in Input) Output {
	firstFrame := !s.initialized
	var dt time.Duration
	if !firstFrame {
		dt = in.Now.Sub(s.lastNow)
		if dt < 0 {
			dt = 0
		}
	}
	s.lastNow = in.Now

	dest := rectCorners(in.Target)

	moved := s.initialized && in.Target != s.prevTarget
	samePosition := s.initialized &&
		in.Target.X == s.prevTarget.X &&
		in.Target.Y == s.prevTarget.Y
	shapeChanged := in.ShapeChanged ||
		(s.initialized && samePosition &&
			(in.Target.W != s.prevTarget.W || in.Target.H != s.prevTarget.H))
	positionMoved := s.initialized && !samePosition

	snap := firstFrame ||
		!in.Visible ||
		!in.Focused ||
		in.ReduceMotion ||
		s.opts.AnimationLength == 0 ||
		in.Snap ||
		dt > time.Second
	if !snap && s.initialized && in.ViewportHeight > 0 {
		if distance(rectCenter(s.prevTarget), rectCenter(in.Target)) > in.ViewportHeight/2 {
			snap = true
		}
	}

	center := rectCenter(in.Target)

	if snap {
		for i := range s.corners {
			s.corners[i].x.reset()
			s.corners[i].y.reset()
			s.corners[i].prevDest = dest[i]
		}
		s.resetVfx(center)
		s.prevTarget = in.Target
		s.initialized = true
		return Output{
			Quad:         dest,
			Effects:      s.collectEffects(in),
			Moved:        moved,
			Snapped:      true,
			ShapeChanged: shapeChanged,
		}
	}

	// jump() measures travel from the corners' previous destinations, so it must
	// run before retarget() overwrites them.
	if positionMoved {
		s.jump(dest, in)
	}
	if moved {
		s.retarget(dest)
	}
	if moved || shapeChanged {
		s.restartHighlights()
	}
	if shapeChanged {
		s.clearTrailReminders()
	}

	if dt > dtClamp {
		dt = dtClamp
	}
	if dt > 0 {
		steps := int(math.Ceil(float64(dt) / float64(maxSubstep)))
		if steps < 1 {
			steps = 1
		}
		if steps > maxSubsteps {
			steps = maxSubsteps
		}
		step := dt / time.Duration(steps)
		stepSeconds := float32(step.Seconds())
		for i := 0; i < steps; i++ {
			for c := range s.corners {
				corner := &s.corners[c]
				corner.x.update(step, corner.duration)
				corner.y.update(step, corner.duration)
			}
			s.updateVfx(center, in, stepSeconds)
		}
	}

	moving := false
	for i := range s.corners {
		if s.corners[i].x.position != 0 || s.corners[i].y.position != 0 {
			moving = true
			break
		}
	}

	var quad [4]Point
	for i := range s.corners {
		c := &s.corners[i]
		quad[i] = Point{X: c.prevDest.X - c.x.position, Y: c.prevDest.Y - c.y.position}
	}

	s.prevTarget = in.Target
	s.initialized = true

	return Output{
		Quad:         quad,
		Effects:      s.collectEffects(in),
		Active:       moving || s.vfxActive(),
		Moving:       moving,
		Moved:        moved,
		ShapeChanged: shapeChanged,
	}
}

func rectCorners(r Rect) [4]Point {
	return [4]Point{
		{X: r.X, Y: r.Y},             // TL
		{X: r.X + r.W, Y: r.Y},       // TR
		{X: r.X + r.W, Y: r.Y + r.H}, // BR
		{X: r.X, Y: r.Y + r.H},       // BL
	}
}

func rectCenter(r Rect) Point {
	return Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
}

func distance(a, b Point) float32 {
	return hypot32(a.X-b.X, a.Y-b.Y)
}

func hypot32(x, y float32) float32 {
	return float32(math.Hypot(float64(x), float64(y)))
}
