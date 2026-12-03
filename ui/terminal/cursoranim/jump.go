package cursoranim

import (
	"math"
	"time"
)

// cornerRel is each corner's direction from the cursor centre, in the same
// TL, TR, BR, BL order as Output.Quad.
var cornerRel = [4]Point{
	{-1, -1},
	{1, -1},
	{1, 1},
	{-1, 1},
}

// cornerShortJumpX and cornerShortJumpY bound Neovide's short typing jump: up to
// 2.001 cells horizontally and essentially zero vertically.
const (
	cornerShortJumpX = 2.001
	cornerShortJumpY = 0.001
)

// jump assigns the four corners' animation lengths for the move from their
// previous destinations to dest. It must run before the corners are retargeted,
// because the travel direction is measured from the previous destination.
func (s *State) jump(dest [4]Point, in Input) {
	jumpWidth := in.CellWidth
	if jumpWidth <= 0 {
		jumpWidth = 1
	}
	jumpHeight := in.CellHeight
	if jumpHeight <= 0 {
		jumpHeight = 1
	}

	alignment := alignmentFor(dest, s.corners)
	trailing := float64(s.opts.AnimationLength)
	leading := trailing * float64(clamp01(1-s.opts.TrailSize))
	shortLength := s.opts.AnimationLength
	if s.opts.ShortAnimationLength < shortLength {
		shortLength = s.opts.ShortAnimationLength
	}

	for i := range s.corners {
		jumpX := (dest[i].X - s.corners[i].prevDest.X) / jumpWidth
		jumpY := (dest[i].Y - s.corners[i].prevDest.Y) / jumpHeight
		if abs32(jumpX) <= cornerShortJumpX && abs32(jumpY) <= cornerShortJumpY {
			s.corners[i].duration = shortLength
			continue
		}
		length := trailing + (leading-trailing)*float64(alignment[i])
		s.corners[i].duration = time.Duration(length)
	}
}

// alignmentFor normalises how each corner faces the movement: 1 means leading
// (shortest duration), 0 means trailing (full duration).
func alignmentFor(dest [4]Point, corners [4]corner) [4]float32 {
	var raw [4]float32
	for i := range dest {
		travel := Point{
			dest[i].X - corners[i].prevDest.X,
			dest[i].Y - corners[i].prevDest.Y,
		}
		dir := normalize(travel)
		raw[i] = cornerRel[i].X*dir.X + cornerRel[i].Y*dir.Y
	}
	return normalizeAlignment(raw)
}

// normalizeAlignment scales four raw dot products to [0, 1]. When they are all
// equal (a zero or degenerate range, or non-finite values) every corner is
// leading, matching Neovide.
func normalizeAlignment(raw [4]float32) [4]float32 {
	minimum, maximum := raw[0], raw[0]
	degenerate := !isFinite32(minimum)
	for _, v := range raw[1:] {
		if !isFinite32(v) {
			degenerate = true
		}
		if v < minimum {
			minimum = v
		}
		if v > maximum {
			maximum = v
		}
	}
	rng := maximum - minimum
	var out [4]float32
	if degenerate || rng == 0 || !isFinite32(rng) {
		for i := range out {
			out[i] = 1
		}
		return out
	}
	for i, v := range raw {
		out[i] = clamp01((v - minimum) / rng)
	}
	return out
}

// retarget moves each spring's residual to the new corner destination while
// keeping its velocity, so a retarget mid-flight continues smoothly.
func (s *State) retarget(dest [4]Point) {
	for i := range s.corners {
		c := &s.corners[i]
		if c.prevDest == dest[i] {
			continue
		}
		currentX := c.prevDest.X - c.x.position
		currentY := c.prevDest.Y - c.y.position
		c.x.position = dest[i].X - currentX
		c.y.position = dest[i].Y - currentY
		c.prevDest = dest[i]
	}
}

func normalize(p Point) Point {
	length := hypot32(p.X, p.Y)
	if length == 0 || !isFinite32(length) {
		return Point{}
	}
	return Point{p.X / length, p.Y / length}
}

func abs32(v float32) float32 {
	return float32(math.Abs(float64(v)))
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}
