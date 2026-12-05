package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// A drag over a block's output copies the canonical raw lines, not the drawn
// rows: a blank line is drawn as one space so the flow keeps its height, and
// the prompt's own leading break is not output.
func TestBlockSelectionCopiesCanonicalRawLines(t *testing.T) {
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "printf", Typed: "printf"})
	store.Append([]byte("\nline1\r\n\r\nline3\r\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]

	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		ui.Column(c).FillWidth().Children(func() {
			RenderCommandWithSelection(c, store, nil, b, ui.Rect{}, func(string) {}, nil,
				&Selection{Transcript: sel})
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 300)
	tester.Frame()
	tester.Frame()

	first, ok := tester.Find("line1")
	if !ok {
		t.Fatalf("first output row not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("line3")
	if !ok {
		t.Fatalf("last output row not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)

	const want = "line1\n\nline3"
	if got := sel.Text(); got != want {
		t.Fatalf("selection text = %q, want %q", got, want)
	}
}

// One selection takes output from two commands: the rows are the Pane's
// transcript, not a container per command, so the drag passes from the first
// command's block into the second's.
func TestSelectionCrossesCommands(t *testing.T) {
	store := model.NewStore(nil)
	for _, out := range []string{"\nalpha1\nalpha2\n", "\nbeta1\n"} {
		store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
	}
	blocks := store.Snapshot()

	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for i := range blocks {
				RenderCommandWithSelection(c, store, nil, &blocks[i], ui.Rect{}, func(string) {}, nil,
					&Selection{Transcript: sel})
			}
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()

	first, ok := tester.Find("alpha1")
	if !ok {
		t.Fatalf("first command's row not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta1")
	if !ok {
		t.Fatalf("second command's row not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)

	const want = "alpha1\nalpha2\nbeta1"
	if got := sel.Text(); got != want {
		t.Fatalf("cross-command selection = %q, want %q", got, want)
	}
}

// A native view is a projection: the selection takes the block's canonical raw
// output, not the shorter text the lens drew, so a drag that spans the block
// loses no output.
func TestSelectionTakesNativeBlockRawOutput(t *testing.T) {
	store := model.NewStore(nil)
	for _, out := range []string{"\nalpha1\n", "\nkeep1\nkeep2\n", "\nbeta1\n"} {
		store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
	}
	blocks := store.Snapshot()
	blocks[1].LensID = "test"
	blocks[1].Native = lens.T("2 lines folded")

	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for i := range blocks {
				RenderCommandWithSelection(c, store, nil, &blocks[i], ui.Rect{}, func(string) {}, nil,
					&Selection{Transcript: sel})
			}
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()

	if _, ok := tester.Find("2 lines folded"); !ok {
		t.Fatalf("the native view is not drawn: %q", tester.Texts())
	}
	first, ok := tester.Find("alpha1")
	if !ok {
		t.Fatalf("first command's row not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta1")
	if !ok {
		t.Fatalf("last command's row not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)

	const want = "alpha1\nkeep1\nkeep2\nbeta1"
	if got := sel.Text(); got != want {
		t.Fatalf("selection through a native block = %q, want %q", got, want)
	}
}

// FLIPPED BY TICKET 04
// A native view's selection will copy the text the view draws (its source
// text) instead of the block's canonical raw lines. The drag and fixture are
// those of TestSelectionTakesNativeBlockRawOutput; after the flip the projected
// "2 lines folded" replaces keep1/keep2 in the clipboard. Skipped until ticket
// 04 lands so the suite has no failing test meanwhile.
func TestSelectionTakesNativeViewTextAfterTicket04(t *testing.T) {
	t.Skip("FLIPPED BY TICKET 04: native rows still copy the block's canonical raw lines")
	store := model.NewStore(nil)
	for _, out := range []string{"\nalpha1\n", "\nkeep1\nkeep2\n", "\nbeta1\n"} {
		store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
	}
	blocks := store.Snapshot()
	blocks[1].LensID = "test"
	blocks[1].Native = lens.T("2 lines folded")

	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			for i := range blocks {
				RenderCommandWithSelection(c, store, nil, &blocks[i], ui.Rect{}, func(string) {}, nil,
					&Selection{Transcript: sel})
			}
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()

	if _, ok := tester.Find("2 lines folded"); !ok {
		t.Fatalf("the native view is not drawn: %q", tester.Texts())
	}
	first, ok := tester.Find("alpha1")
	if !ok {
		t.Fatalf("first command's row not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta1")
	if !ok {
		t.Fatalf("last command's row not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)

	const wantAfterFlip = "alpha1\n2 lines folded\nbeta1"
	if got := sel.Text(); got != wantAfterFlip {
		t.Fatalf("selection through a native block after the flip = %q, want %q", got, wantAfterFlip)
	}
}
