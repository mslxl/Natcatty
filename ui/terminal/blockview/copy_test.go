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

// Copy takes the source between a native text node's endpoints, as Tern does:
// the markers a Markdown view paints no glyphs for travel with the text. Each
// case drags over the real rendered block and reads the transcript's copy.
func TestNativeSelectionCopiesSourceText(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
		drag   func(t *testing.T, tester *ui.Tester, sel *transcript.Selection, b model.Block)
	}{
		{
			name:   "emphasis and inline code keep their markers",
			source: "A **bold** word and `code`",
			want:   "A **bold** word and `code`",
			drag: func(t *testing.T, tester *ui.Tester, _ *transcript.Selection, _ model.Block) {
				p := paragraphOf(t, tester, "A bold word and code")
				p.drag(0, len([]rune(p.text))-1)
			},
		},
		{
			name:   "list items keep their markers",
			source: "- alpha bullet\n- beta bullet",
			want:   "- alpha bullet\n- beta bullet",
			drag: func(t *testing.T, tester *ui.Tester, _ *transcript.Selection, _ model.Block) {
				first := paragraphOf(t, tester, "alpha bullet")
				last := paragraphOf(t, tester, "beta bullet")
				x0, y0 := first.at(0)
				x1, y1 := last.at(len([]rune(last.text)) - 1)
				tester.Press(x0, y0)
				tester.Move(x1, y1)
				tester.Release(x1, y1)
			},
		},
		{
			name:   "a fenced code block keeps its fences",
			source: "```go\nfunc main() {}\n```",
			want:   "```go\nfunc main() {}\n```",
			drag: func(t *testing.T, tester *ui.Tester, sel *transcript.Selection, b model.Block) {
				first, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 0})
				if !ok {
					t.Fatal("the opening fence is not a row of the view")
				}
				last, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 2})
				if !ok {
					t.Fatal("the closing fence is not a row of the view")
				}
				x0, y0 := first.X+first.W/2, first.Y+first.H/2
				x1, y1 := last.X+last.W/2, last.Y+last.H/2
				tester.Press(x0, y0)
				tester.Move(x1, y1)
				tester.Release(x1, y1)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tester, sel, blocks := nativeMarkdownBlocks(t, nil, tc.source)
			if len(blocks) != 1 {
				t.Fatalf("the fixture drew %d blocks, want one", len(blocks))
			}
			tc.drag(t, tester, sel, blocks[0])
			if got := sel.Text(); got != tc.want {
				t.Fatalf("selection copied %q, want the source slice %q", got, tc.want)
			}
		})
	}
}

// A native view's selection copies the source text of the node it draws, not
// the block's canonical raw lines. The drag is that of
// TestSelectionTakesNativeBlockRawOutput; the projected Markdown paragraph
// "2 lines folded" now replaces keep1/keep2 in the clipboard. A plain text
// node (TestSelectionTakesNativeBlockRawOutput) still copies the raw output,
// which is its source.
func TestSelectionTakesNativeViewTextAfterTicket04(t *testing.T) {
	store := model.NewStore(nil)
	for _, out := range []string{"\nalpha1\n", "\nkeep1\nkeep2\n", "\nbeta1\n"} {
		store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
	}
	blocks := store.Snapshot()
	blocks[1].LensID = "test"
	blocks[1].Native = lens.Markdown{Text: "2 lines folded"}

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
