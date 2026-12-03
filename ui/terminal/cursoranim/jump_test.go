package cursoranim

import (
	"math"
	"testing"
	"time"
)

func TestShortJumpUsesShortDuration(t *testing.T) {
	s, now := primeState(t, DefaultOptions())
	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(testCellWidth/2, 0))) // half a cell right

	for i := range s.corners {
		if s.corners[i].duration != 40*time.Millisecond {
			t.Fatalf("corner %d duration = %v, want 40ms", i, s.corners[i].duration)
		}
	}
}

func TestMoveTrailSetsLeadingAndTrailingDurations(t *testing.T) {
	opts := DefaultOptions() // TrailSize 1.0
	opts.AnimationLength = 150 * time.Millisecond
	s, now := primeState(t, opts)
	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(5*testCellWidth, 0)))

	// Moving right: TR and BR lead (zero duration), TL and BL trail (full).
	want := [4]time.Duration{
		150 * time.Millisecond, // TL
		0,                      // TR
		0,                      // BR
		150 * time.Millisecond, // BL
	}
	for i := range s.corners {
		if s.corners[i].duration != want[i] {
			t.Fatalf("corner %d duration = %v, want %v", i, s.corners[i].duration, want[i])
		}
	}
}

func TestTrailSizeZeroKeepsAllCornersEqual(t *testing.T) {
	opts := DefaultOptions()
	opts.TrailSize = 0
	s, now := primeState(t, opts)
	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(5*testCellWidth, 0)))

	for i := range s.corners {
		if s.corners[i].duration != 150*time.Millisecond {
			t.Fatalf("corner %d duration = %v, want 150ms", i, s.corners[i].duration)
		}
	}
}

func TestNormalizeAlignment(t *testing.T) {
	got := normalizeAlignment([4]float32{-1, 1, 1, -1})
	want := [4]float32{0, 1, 1, 0}
	for i := range want {
		approx(t, got[i], want[i], "alignment")
	}

	// A degenerate range makes every corner leading.
	got = normalizeAlignment([4]float32{0.25, 0.25, 0.25, 0.25})
	for i := range got {
		approx(t, got[i], 1, "degenerate alignment")
	}

	// Non-finite input is also treated as a degenerate range, wherever it sits.
	nan := float32(math.NaN())
	for _, raw := range [][4]float32{
		{nan, 1, 0, -1},
		{1, nan, 0, -1},
		{1, 0, nan, -1},
	} {
		got = normalizeAlignment(raw)
		for i := range got {
			approx(t, got[i], 1, "non-finite alignment")
		}
	}
}

func TestAlignmentForZeroTravelIsLeading(t *testing.T) {
	dest := rectCorners(rectOf(10, 10))
	var corners [4]corner
	for i := range corners {
		corners[i].prevDest = dest[i]
	}
	got := alignmentFor(dest, corners)
	for i := range got {
		approx(t, got[i], 1, "zero-travel alignment")
	}
}

func TestRetargetPreservesVelocity(t *testing.T) {
	s, now := primeState(t, DefaultOptions())

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(5*testCellWidth, 0)))
	now = now.Add(10 * time.Millisecond)
	s.Update(testInput(now, rectOf(5*testCellWidth, 0)))

	before := s.corners[0].x.velocity
	if before == 0 {
		t.Fatal("expected the trailing corner to be moving")
	}

	// Retarget without advancing time so the velocity after retarget is exactly
	// the velocity before it.
	out := s.Update(testInput(now, rectOf(10*testCellWidth, 0)))
	if out.Snapped {
		t.Fatal("retarget should not snap")
	}
	if s.corners[0].x.velocity != before {
		t.Fatalf("velocity changed on retarget: %v -> %v", before, s.corners[0].x.velocity)
	}
}

func TestShapeChangeReusesLastJumpDuration(t *testing.T) {
	s, now := primeState(t, DefaultOptions())
	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(5*testCellWidth, 0)))

	var before [4]time.Duration
	for i := range s.corners {
		before[i] = s.corners[i].duration
	}

	now = now.Add(time.Millisecond)
	// Same X/Y, taller rectangle: a shape change at the same cell.
	out := s.Update(testInput(now, Rect{X: 5 * testCellWidth, Y: 0, W: testCellWidth, H: 2 * testCellHeight}))
	if !out.ShapeChanged {
		t.Fatal("expected a shape change")
	}
	for i := range s.corners {
		if s.corners[i].duration != before[i] {
			t.Fatalf("corner %d duration changed on shape morph: %v -> %v", i, before[i], s.corners[i].duration)
		}
	}
}
