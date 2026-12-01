package cursoranim

import (
	"math"
	"math/rand/v2"
	"time"
)

// processSeed is drawn once per process when Options.Seed is zero.
var processSeed = rand.Uint64()

// particle is one live trail particle. life is the remaining lifetime in
// seconds; pos is in DIP and speed in DIP/s.
type particle struct {
	pos      Point
	speed    Point
	rotSpeed float32
	life     float32
}

// vfxMode is one enabled mode's independent state: its own random stream,
// particle table, spawn remainder and point-highlight clock.
type vfxMode struct {
	mode Mode
	rng  *rand.Rand

	particles []particle
	remainder float32

	prevCenter    Point
	hasPrevCenter bool

	highlightT float32
}

func newVfxMode(mode Mode, base uint64, index int) *vfxMode {
	return &vfxMode{mode: mode, rng: newRand(base, index)}
}

// newRand derives a mode's random stream from the base seed and its position in
// Options.VfxModes.
func newRand(base uint64, index int) *rand.Rand {
	n := uint64(index)
	return rand.New(rand.NewPCG(base+n, base+n+0x9E3779B97F4A7C15))
}

func (s *State) baseSeed() uint64 {
	if s.opts.Seed != 0 {
		return s.opts.Seed
	}
	return processSeed
}

// resetVfx clears every mode's transient state after a snap. The previous
// centre is reset to the current one so the next frame does not spawn a burst of
// particles for the distance from an unset origin.
func (s *State) resetVfx(center Point) {
	for _, m := range s.modes {
		m.particles = m.particles[:0]
		m.remainder = 0
		m.prevCenter = center
		m.hasPrevCenter = true
		m.highlightT = 1
	}
}

// restartHighlights restarts each point highlight at the new target.
func (s *State) restartHighlights() {
	for _, m := range s.modes {
		if m.mode.isHighlight() {
			m.highlightT = 0
		}
	}
}

// clearTrailReminders zeroes each trail's pending spawn fraction. Existing
// particles keep living.
func (s *State) clearTrailReminders() {
	for _, m := range s.modes {
		if m.mode.isTrail() {
			m.remainder = 0
		}
	}
}

func (s *State) vfxActive() bool {
	for _, m := range s.modes {
		if len(m.particles) > 0 {
			return true
		}
		if m.mode.isHighlight() && m.highlightT < 1 {
			return true
		}
	}
	return false
}

// updateVfx advances every mode by one substep. center is the target centre; the
// particles trail the cursor's destination, not its spring position, matching
// Neovide.
func (s *State) updateVfx(center Point, in Input, dt float32) {
	for _, m := range s.modes {
		if m.mode.isTrail() {
			s.updateTrail(m, center, in, dt)
			continue
		}
		m.highlightT = advanceHighlight(m.highlightT, s.opts.Vfx.HighlightLifetime, dt)
	}
}

func advanceHighlight(t float32, lifetime time.Duration, dt float32) float32 {
	if lifetime <= 0 {
		return 1
	}
	t += dt / float32(lifetime.Seconds())
	if t > 1 {
		return 1
	}
	return t
}

func (s *State) updateTrail(m *vfxMode, center Point, in Input, dt float32) {
	lifetime := float32(s.opts.Vfx.ParticleLifetime.Seconds())
	if lifetime <= 0 {
		m.particles = m.particles[:0]
		m.prevCenter = center
		m.hasPrevCenter = true
		return
	}

	// Lifetime decay and integration, with Neovide's swap-remove on death.
	for i := 0; i < len(m.particles); {
		p := &m.particles[i]
		p.life -= dt
		if p.life <= 0 {
			last := len(m.particles) - 1
			m.particles[i] = m.particles[last]
			m.particles[last] = particle{}
			m.particles = m.particles[:last]
			continue
		}
		p.pos.X += p.speed.X * dt
		p.pos.Y += p.speed.Y * dt
		p.speed = rotate(p.speed, p.rotSpeed*dt)
		i++
	}

	// Spawn along the segment the centre travelled since the previous frame.
	if !m.hasPrevCenter {
		m.prevCenter = center
		m.hasPrevCenter = true
	} else if center != m.prevCenter {
		travel := Point{center.X - m.prevCenter.X, center.Y - m.prevCenter.Y}
		travelled := distance(m.prevCenter, center)
		cells := float32(0)
		if in.CellHeight > 0 {
			cells = travelled / in.CellHeight
		}
		f := cells*s.opts.Vfx.Density + m.remainder
		if !isFinite32(f) {
			f = 0
		}
		count := int(math.Floor(float64(f)))
		if count < 0 {
			count = 0
		}
		m.remainder = f - float32(count)
		previous := m.prevCenter
		// Spawn only the newest particles when a jump exceeds the limit, so the
		// allocation stays bounded and the oldest particles are the ones dropped.
		first := 0
		if limit := s.opts.ParticleLimit; limit > 0 && count > limit {
			first = count - limit
		}
		for i := first; i < count; i++ {
			t := float32(i+1) / float32(count)
			pos, speed, rotSpeed := spawnParticle(m.mode, t, previous, travel, cells, in.CellHeight, s.opts.Vfx, m.rng)
			m.particles = append(m.particles, particle{
				pos:      pos,
				speed:    speed,
				rotSpeed: rotSpeed,
				life:     t * lifetime,
			})
		}
		m.prevCenter = center
	}

	if limit := s.opts.ParticleLimit; limit > 0 && len(m.particles) > limit {
		copy(m.particles, m.particles[len(m.particles)-limit:])
		m.particles = m.particles[:limit]
	}
}

// spawnParticle implements the three Neovide trail spawn formulas. t is the
// particle's fraction along the travelled segment in (0, 1].
func spawnParticle(
	mode Mode,
	t float32,
	previous, travel Point,
	cells, cellHeight float32,
	params VfxParams,
	rng *rand.Rand,
) (Point, Point, float32) {
	switch mode {
	case ModeRailgun:
		phase := t / float32(math.Pi) * params.Phase * cells
		speed := Point{
			X: float32(math.Sin(float64(phase))) * 2 * params.Speed,
			Y: float32(math.Cos(float64(phase))) * 2 * params.Speed,
		}
		pos := Point{
			X: previous.X + travel.X*t,
			Y: previous.Y + travel.Y*t,
		}
		return pos, speed, float32(math.Pi) * params.Curl

	case ModeTorpedo:
		unit := randUnit(rng)
		travelUnit := normalize(travel)
		dir := normalize(Point{
			X: unit.X - travelUnit.X*1.5,
			Y: unit.Y - travelUnit.Y*1.5,
		})
		r := rng.Float32()
		pos := Point{
			X: previous.X + travel.X*r,
			Y: previous.Y + travel.Y*r + cellHeight*0.5,
		}
		rotSpeed := (rng.Float32() - 0.5) * (float32(math.Pi) / 2) * params.Curl
		return pos, Point{X: dir.X * params.Speed, Y: dir.Y * params.Speed}, rotSpeed

	case ModePixiedust:
		b := randUnit(rng)
		dir := Point{X: b.X * 0.5, Y: 0.4 + abs32(b.Y)}
		r := rng.Float32()
		pos := Point{
			X: previous.X + travel.X*r,
			Y: previous.Y + travel.Y*r + cellHeight*0.5,
		}
		rotSpeed := (rng.Float32() - 0.5) * (float32(math.Pi) / 2) * params.Curl
		return pos, Point{X: dir.X * 3 * params.Speed, Y: dir.Y * 3 * params.Speed}, rotSpeed
	}
	return previous, Point{}, 0
}

// collectEffects builds the ordered VFX draw list. Effects from earlier modes
// come first, so drawing in order puts later modes on top.
func (s *State) collectEffects(in Input) []Effect {
	effects := s.effects[:0]
	center := rectCenter(in.Target)
	cursorColor := in.CursorColor
	cursorColor.A = 1
	lifetime := float32(s.opts.Vfx.ParticleLifetime.Seconds())

	for _, m := range s.modes {
		switch {
		case m.mode.isTrail():
			if lifetime <= 0 {
				continue
			}
			for _, p := range m.particles {
				fraction := clamp01(p.life / lifetime)
				alpha := clamp01(fraction * s.opts.Vfx.Opacity)
				switch m.mode {
				case ModeRailgun, ModeTorpedo:
					effects = append(effects, Effect{
						Kind:      EffectStrokeCircle,
						Center:    p.pos,
						Size:      in.CellWidth * 0.5 * fraction,
						Thickness: in.CellHeight * 0.2,
						Color:     cursorColor,
						Alpha:     alpha,
					})
				case ModePixiedust:
					effects = append(effects, Effect{
						Kind:   EffectFillSquare,
						Center: p.pos,
						Size:   in.CellWidth * 0.2,
						Color:  cursorColor,
						Alpha:  alpha,
					})
				}
			}

		case m.mode.isHighlight():
			t := m.highlightT
			if t >= 1 {
				continue
			}
			effect := Effect{
				Kind:   EffectFillCircle,
				Center: center,
				Size:   3 * in.CellHeight * t,
				Color:  cursorColor,
				Alpha:  clamp01(s.opts.Vfx.Opacity * (1 - t*t)),
			}
			switch m.mode {
			case ModeSonicboom:
				effect.Kind = EffectFillCircle
			case ModeRipple:
				effect.Kind = EffectStrokeCircle
				effect.Thickness = in.CellHeight * 0.2
			case ModeWireframe:
				effect.Kind = EffectStrokeSquare
				effect.Thickness = in.CellHeight * 0.2
			}
			effects = append(effects, effect)
		}
	}

	s.effects = effects
	return effects
}

// randUnit returns a random direction the way Neovide's rand_dir does: a vector
// with each component in [-1, 1) normalised to unit length.
func randUnit(r *rand.Rand) Point {
	for {
		x := r.Float32()*2 - 1
		y := r.Float32()*2 - 1
		length := hypot32(x, y)
		if length > 0 {
			return Point{X: x / length, Y: y / length}
		}
	}
}

func rotate(p Point, angle float32) Point {
	cosine := float32(math.Cos(float64(angle)))
	sine := float32(math.Sin(float64(angle)))
	return Point{
		X: p.X*cosine - p.Y*sine,
		Y: p.X*sine + p.Y*cosine,
	}
}
