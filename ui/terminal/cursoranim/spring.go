package cursoranim

import (
	"math"
	"time"
)

// CriticallyDampedSpring is one axis of Neovide's corner spring. position is the
// residual between the corner's destination and its current position, so it
// decays to zero as the corner arrives; velocity is kept across retargets.
type CriticallyDampedSpring struct {
	position float32
	velocity float32
}

func (s *CriticallyDampedSpring) reset() {
	s.position = 0
	s.velocity = 0
}

// update advances the residual by dt with the given animation length (the
// per-corner duration) and reports whether the axis is still moving.
//
// This is the analytic critically damped solution from Neovide's
// CriticallyDampedSpringAnimation: omega = 4 / length makes the target settle
// within length; a length at or below dt (or a residual already at rest) ends
// the axis; a residual below 0.01 DIP snaps it to zero.
func (s *CriticallyDampedSpring) update(dt, length time.Duration) bool {
	if length <= dt {
		s.reset()
		return false
	}
	if s.position == 0 {
		return false
	}
	omega := float32(4.0 / length.Seconds())
	dtSeconds := float32(dt.Seconds())
	a := s.position
	b := s.position*omega + s.velocity
	c := float32(math.Exp(float64(-omega * dtSeconds)))
	s.position = (a + b*dtSeconds) * c
	s.velocity = c * (-a*omega - b*dtSeconds*omega + b)
	if float32(math.Abs(float64(s.position))) < 0.01 {
		s.reset()
		return false
	}
	return true
}
