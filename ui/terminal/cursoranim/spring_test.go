package cursoranim

import (
	"testing"
	"time"
)

func TestSpringConverges(t *testing.T) {
	var spring CriticallyDampedSpring
	spring.position = 100

	length := 150 * time.Millisecond
	dt := time.Second / 120
	previous := spring.position
	steps := 0
	for spring.update(dt, length) {
		if spring.position > previous {
			t.Fatalf("residual grew: %v -> %v", previous, spring.position)
		}
		previous = spring.position
		steps++
		if steps > 10000 {
			t.Fatal("spring did not converge")
		}
	}
	if spring.position != 0 || spring.velocity != 0 {
		t.Fatalf("spring did not reset: position=%v velocity=%v", spring.position, spring.velocity)
	}
}

func TestSpringSnapsBelowOneHundredthDIP(t *testing.T) {
	var spring CriticallyDampedSpring
	spring.position = 0.005
	if spring.update(time.Second/120, 150*time.Millisecond) {
		t.Fatal("a residual below 0.01 DIP should end the animation")
	}
	if spring.position != 0 || spring.velocity != 0 {
		t.Fatal("a threshold snap should reset the spring")
	}
}

func TestSpringSnapsWhenLengthAtOrBelowDelta(t *testing.T) {
	for _, length := range []time.Duration{10 * time.Millisecond, 5 * time.Millisecond} {
		var spring CriticallyDampedSpring
		spring.position = 42
		spring.velocity = 10
		if spring.update(10*time.Millisecond, length) {
			t.Fatalf("length %v <= dt should snap", length)
		}
		if spring.position != 0 || spring.velocity != 0 {
			t.Fatalf("length %v should reset the spring", length)
		}
	}
}

func TestStateSnapsAfterLongGap(t *testing.T) {
	s, now := primeState(t, DefaultOptions())
	target := rectOf(50, 0)
	out := s.Update(testInput(now.Add(2*time.Second), target))
	if !out.Snapped {
		t.Fatal("a frame gap above one second should snap")
	}
	quadsApprox(t, out.Quad, rectCorners(target))
}

func TestSnapWhenAnimationLengthZero(t *testing.T) {
	opts := DefaultOptions()
	opts.AnimationLength = 0
	s, now := primeState(t, opts)
	out := s.Update(testInput(now.Add(10*time.Millisecond), rectOf(50, 0)))
	if !out.Snapped || out.Active {
		t.Fatal("AnimationLength==0 should snap and stay idle")
	}
}

func TestSameDurationAtDifferentFrameRates(t *testing.T) {
	moveTo := rectOf(50, 0)

	a, nowA := primeState(t, DefaultOptions())
	outA := a.Update(testInput(nowA.Add(time.Second/60), moveTo))

	b, nowB := primeState(t, DefaultOptions())
	step := time.Second / 120
	outB := b.Update(testInput(nowB.Add(step), moveTo))
	outB = b.Update(testInput(nowB.Add(2*step), moveTo))

	for i := range outA.Quad {
		approx(t, outA.Quad[i].X, outB.Quad[i].X, "framerate corner x")
		approx(t, outA.Quad[i].Y, outB.Quad[i].Y, "framerate corner y")
	}
}

func TestLargeFrameClampsTo100ms(t *testing.T) {
	moveTo := rectOf(50, 0)

	a, nowA := primeState(t, DefaultOptions())
	outA := a.Update(testInput(nowA.Add(300*time.Millisecond), moveTo))

	b, nowB := primeState(t, DefaultOptions())
	outB := b.Update(testInput(nowB.Add(100*time.Millisecond), moveTo))

	for i := range outA.Quad {
		approx(t, outA.Quad[i].X, outB.Quad[i].X, "clamped corner x")
		approx(t, outA.Quad[i].Y, outB.Quad[i].Y, "clamped corner y")
	}
}
