package sessionui

// A press inside the flow must not scroll it: the flow follows its live tail
// through Follow and the cursor row only. A press that landed on the flow's
// padding (the strip above the first visible row) took the nearest row as a
// selection anchor, and the drag's autoscroll then ran a row a frame while the
// button was down. The flow left its end without the reader scrolling, Follow
// stopped following, and every later output row was laid out below the window.

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPressOnTheFlowEdgeKeepsTheLiveTailPinned(t *testing.T) {
	surface, transport := newScriptedSurface(t)
	tester := ui.NewTester(func(c *ui.Context) { surfaceFrame(c, surface, true) }, 900, 600)
	tester.SetLocale("en")
	for i := 0; i < 4; i++ {
		tester.Frame()
	}

	// One command streams more than a screen of output, so the flow is pinned
	// to its live tail, with its first visible row cut by the flow's padding.
	transport.emit("\x1b]133;A\x07\x1b]133;B\x07P00 ❯ ")
	pumpFrames(t, tester, "the prompt", func() bool { return tester.HasText("P00 ❯") })
	transport.emit("yes\r\n")
	transport.emit("\x1b]1337;NetcattyExec;zsh;L3RtcC93b3Jr;eWVz\x07\x1b]133;C\x07")
	for i := 0; i < 100; i++ {
		transport.emit(fmt.Sprintf("OUT %03d\r\n", i))
	}
	// The transport delivers asynchronously; wait for the last row rather
	// than a fixed number of frames, which a faster frame loop can outrun.
	pumpFrames(t, tester, "the streamed output", func() bool {
		return tester.HasText("OUT 099")
	})
	if !surface.flowFollow.Pinned() || surface.flowScroll.Y < surface.flowScroll.MaxY-0.5 {
		t.Fatalf("the flow is not pinned before the press: Y=%.1f MaxY=%.1f",
			surface.flowScroll.Y, surface.flowScroll.MaxY)
	}
	beforeY := surface.flowScroll.Y

	// Press the flow's top edge, where the first visible row is cut by the
	// padding, and hold it across frames: a click there is not a drag away
	// from the edge, so the flow must not move.
	tester.Press(20, 30)
	for i := 0; i < 8; i++ {
		tester.Frame()
	}
	tester.Release(20, 30)
	for i := 0; i < 2; i++ {
		tester.Frame()
	}
	if got := surface.flowScroll.Y; got != beforeY {
		t.Fatalf("the press scrolled the flow: Y=%.1f, want %.1f (MaxY=%.1f)",
			got, beforeY, surface.flowScroll.MaxY)
	}
	if !surface.flowFollow.Pinned() {
		t.Fatalf("the press dropped the follow: Y=%.1f MaxY=%.1f",
			surface.flowScroll.Y, surface.flowScroll.MaxY)
	}

	// The output that follows stays on screen, the newest row at the bottom.
	for i := 100; i < 130; i++ {
		transport.emit(fmt.Sprintf("AFTER %03d\r\n", i))
		last := fmt.Sprintf("AFTER %03d", i)
		pumpFrames(t, tester, last, func() bool { return tester.HasText(last) })
		rect, ok := findLabelPrefix(tester, last)
		if !ok {
			t.Fatalf("line %d is not drawn: %v", i, tester.Texts())
		}
		if rect.Y < 0 || rect.Y+rect.H > 600.5 {
			t.Fatalf("line %d is outside the window after the press: Y=%.1f bottom=%.1f (Y=%.1f MaxY=%.1f)",
				i, rect.Y, rect.Y+rect.H, surface.flowScroll.Y, surface.flowScroll.MaxY)
		}
	}
}
