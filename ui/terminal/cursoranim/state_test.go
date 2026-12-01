package cursoranim

import (
	"testing"
	"time"
)

const (
	testCellWidth  = 10
	testCellHeight = 20
	testEpsilon    = 1e-4
)

// testInput builds a visible, focused frame.
func testInput(now time.Time, target Rect) Input {
	return Input{
		Now:            now,
		Target:         target,
		CellWidth:      testCellWidth,
		CellHeight:     testCellHeight,
		CursorColor:    RGBA{R: 1, A: 1},
		Visible:        true,
		Focused:        true,
		ViewportHeight: 0,
	}
}

// primeState creates a state, applies options, and feeds one frame so the first
// (snapping) update is out of the way. It returns the state and that frame's
// time.
func primeState(t *testing.T, opts Options) (*State, time.Time) {
	t.Helper()
	s := &State{}
	s.SetOptions(opts)
	now := time.Unix(0, 0)
	s.Update(testInput(now, Rect{W: testCellWidth, H: testCellHeight}))
	return s, now
}

func rectOf(x, y float32) Rect {
	return Rect{X: x, Y: y, W: testCellWidth, H: testCellHeight}
}

func approx(t *testing.T, got, want float32, what string) {
	t.Helper()
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	if diff > testEpsilon {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

func quadsApprox(t *testing.T, got, want [4]Point) {
	t.Helper()
	for i := range got {
		approx(t, got[i].X, want[i].X, "quad corner x")
		approx(t, got[i].Y, want[i].Y, "quad corner y")
	}
}

func TestSnapOnFirstFrame(t *testing.T) {
	s := &State{}
	s.SetOptions(DefaultOptions())
	target := rectOf(30, 40)
	out := s.Update(testInput(time.Unix(0, 0), target))
	if !out.Snapped {
		t.Fatal("first frame should snap")
	}
	if out.Moved {
		t.Fatal("first frame has no previous target")
	}
	quadsApprox(t, out.Quad, rectCorners(target))
	if out.Active || out.Moving {
		t.Fatal("snap should be at rest")
	}
}

func TestSnapTriggers(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Input)
		setup  func(*State)
	}{
		{"invisible", func(in *Input) { in.Visible = false }, nil},
		{"unfocused", func(in *Input) { in.Focused = false }, nil},
		{"reduce motion", func(in *Input) { in.ReduceMotion = true }, nil},
		{"explicit snap", func(in *Input) { in.Snap = true }, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, now := primeState(t, DefaultOptions())
			in := testInput(now.Add(time.Millisecond), rectOf(50, 0))
			tc.mutate(&in)
			out := s.Update(in)
			if !out.Snapped {
				t.Fatalf("%s should snap", tc.name)
			}
			quadsApprox(t, out.Quad, rectCorners(in.Target))
			if out.Active {
				t.Fatal("a snapped frame must not request another frame")
			}
		})
	}

	t.Run("big jump", func(t *testing.T) {
		opts := DefaultOptions()
		s, now := primeState(t, opts)
		in := testInput(now.Add(time.Millisecond), rectOf(200, 0))
		in.ViewportHeight = 100
		out := s.Update(in)
		if !out.Snapped {
			t.Fatal("a jump past half the viewport should snap")
		}
	})
}

func TestMovedMovingActiveLifecycle(t *testing.T) {
	s, now := primeState(t, DefaultOptions())

	target := rectOf(50, 0)
	now = now.Add(time.Millisecond)
	out := s.Update(testInput(now, target))
	if !out.Moved {
		t.Fatal("target change should report Moved")
	}
	if out.Snapped {
		t.Fatal("a visible focused move must not snap")
	}
	if !out.Moving || !out.Active {
		t.Fatal("the move should be animating")
	}

	// The trailing TL corner must not have reached the target yet.
	if out.Quad[0] == rectCorners(target)[0] {
		t.Fatal("trailing corner arrived immediately")
	}

	for i := 0; i < 200 && out.Moving; i++ {
		now = now.Add(16 * time.Millisecond)
		out = s.Update(testInput(now, target))
	}
	if out.Moving {
		t.Fatal("animation did not converge")
	}
	if out.Active {
		t.Fatal("converged animation should be idle")
	}
	quadsApprox(t, out.Quad, rectCorners(target))

	now = now.Add(16 * time.Millisecond)
	out = s.Update(testInput(now, target))
	if out.Moved {
		t.Fatal("an unchanged target must not report Moved")
	}
}

func TestSetOptionsRebuildsVfx(t *testing.T) {
	opts := DefaultOptions()
	opts.Seed = 7
	opts.VfxModes = []Mode{ModeRailgun}
	opts.Vfx.Density = 1
	s, now := primeState(t, opts)
	s.Update(testInput(now.Add(time.Millisecond), rectOf(50, 0)))
	if len(s.modes) != 1 || len(s.modes[0].particles) == 0 {
		t.Fatalf("expected railgun particles, got %d modes", len(s.modes))
	}

	opts.VfxModes = []Mode{ModeTorpedo}
	s.SetOptions(opts)
	if len(s.modes) != 1 || s.modes[0].mode != ModeTorpedo {
		t.Fatal("mode list change did not rebuild VFX")
	}
	if len(s.modes[0].particles) != 0 {
		t.Fatal("rebuild should drop particles")
	}
}

func TestSetOptionsLengthAndTrailApplyOnNextJump(t *testing.T) {
	opts := DefaultOptions() // TrailSize 1.0
	s, now := primeState(t, opts)

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(50, 0)))
	before := s.corners[0].duration
	if before != 150*time.Millisecond {
		t.Fatalf("trailing corner should start at 150ms, got %v", before)
	}

	opts.AnimationLength = 500 * time.Millisecond
	opts.TrailSize = 0
	s.SetOptions(opts)
	if s.corners[0].duration != before {
		t.Fatal("changing duration must not interrupt the current animation")
	}

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(100, 0)))
	for i := range s.corners {
		if s.corners[i].duration != 500*time.Millisecond {
			t.Fatalf("corner %d duration = %v, want 500ms", i, s.corners[i].duration)
		}
	}
}

func TestShapeChangedDetection(t *testing.T) {
	s, now := primeState(t, DefaultOptions())

	now = now.Add(time.Millisecond)
	s.Update(testInput(now, rectOf(50, 0)))

	// Same X/Y, different width: the core detects a shape change itself.
	now = now.Add(time.Millisecond)
	out := s.Update(testInput(now, Rect{X: 50, Y: 0, W: 20, H: testCellHeight}))
	if !out.ShapeChanged {
		t.Fatal("same-position size change should report ShapeChanged")
	}
	if !out.Moved {
		t.Fatal("a size change still changes the target rectangle")
	}

	// Explicit override with an unchanged rectangle.
	now = now.Add(time.Millisecond)
	in := testInput(now, Rect{X: 50, Y: 0, W: 20, H: testCellHeight})
	in.ShapeChanged = true
	out = s.Update(in)
	if !out.ShapeChanged {
		t.Fatal("explicit ShapeChanged should be reported")
	}
	if out.Moved {
		t.Fatal("explicit ShapeChanged with an unchanged rectangle is not Moved")
	}
}
