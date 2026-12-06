package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/surface"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// A lens view transforms and may reorder the output: here the list shows the
// second canonical line above the first. The rows are the view's own text
// nodes now, so a drag copies them in the order they are drawn, and the source
// ranges the lens named do not add a canonical row beside the text.
func TestNativeListRowsSelectTheirRenderedText(t *testing.T) {
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "tool", Typed: "tool"})
	store.Append([]byte("\ntwo\none\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 2 || lines[0] != "two" || lines[1] != "one" {
		t.Fatalf("raw lines = %q, want the output's order", lines)
	}
	b.LensID = "test"
	b.Native = lens.List{Items: []lens.Item{
		{Label: []lens.Span{{Text: "one"}}, Src: lens.LineSrc(1)},
		{Label: []lens.Span{{Text: "two"}}, Src: lens.LineSrc(0)},
	}}

	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		ui.Column(c).FillWidth().Children(func() {
			RenderCommandWithSelection(c, store, nil, b, ui.Rect{}, func(string) {}, nil,
				&Selection{Transcript: sel})
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	one, ok := tester.Find("one")
	if !ok {
		t.Fatal("the first list row is not drawn")
	}
	two, ok := tester.Find("two")
	if !ok {
		t.Fatal("the second list row is not drawn")
	}
	if two.Y <= one.Y {
		t.Fatalf("the view draws %q above %q, want the lens's order", "two", "one")
	}
	for i := 0; i < 2; i++ {
		if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: i}); ok {
			t.Fatalf("line %d has a canonical band beside its native text", i)
		}
	}

	// One drag over the first drawn row selects the text it draws, which is not
	// the first line of the output. The drag stays left of the block's hover
	// toolbar, which floats over the row's end. The row is clickable, so MyGo
	// gives the press to it and the Pane's own poll follows the pointer (see
	// appview); the test moves the transcript's free end the same way.
	tester.Press(one.X+2, one.Y+one.H/2)
	if !sel.Dragging() {
		t.Fatal("the press on a list row did not start a transcript selection")
	}
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, one.X+one.W-1, one.Y+one.H/2)
	tester.Release(one.X+one.W-1, one.Y+one.H/2)
	tester.Frame()
	if got := sel.Text(); got != "one" {
		t.Fatalf("drag over the first drawn row selected %q, want %q", got, "one")
	}

	// A drag from the first drawn row to the second copies both, in the view's
	// order rather than the output's.
	x0, y0 := one.X+1, one.Y+one.H/2
	x1, y1 := two.X+two.W-1, two.Y+two.H/2
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x0, y0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x1, y1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x1, y1)
	if got, want := sel.Text(), "one\ntwo"; got != want {
		t.Fatalf("a drag across the drawn rows copied %q, want %q", got, want)
	}
}

// A table view draws a header and its data rows, while the output also carries
// lines the table does not draw (a column rule, a row-count footer). Each drawn
// row names its own output line, so the bands follow the row. The cells of the
// drawn rows are native text nodes: a drag over two data rows copies the cells
// it crossed, in draw order, and never the canonical lines the view folded away.
func TestNativeTableRowsFollowTheirSourceLines(t *testing.T) {
	// The table's column budgets and its text are measured in the same face
	// only when the terminal font is reported; without one the cells of this
	// narrow fixture cut every glyph away.
	surface.SetTerminalFont("monospace", 14)
	t.Cleanup(func() { surface.SetTerminalFont("", 0) })
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "sqlite3", Typed: "sqlite3"})
	store.Append([]byte("\n one | ex\n---+---\n two | why\n three | zee\n(3 rows)\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 5 || lines[0] != " one | ex" || lines[4] != "(3 rows)" {
		t.Fatalf("raw lines = %q, want the table with its rule and footer", lines)
	}
	b.LensID = "test"
	cell := func(s string) lens.Cell { return lens.Cell{Spans: []lens.Span{{Text: s}}} }
	b.Native = lens.Table{
		Cols:    []lens.Col{{ID: "a", Head: "id"}, {ID: "b", Head: "val"}},
		Rows:    [][]lens.Cell{{cell("two"), cell("why")}, {cell("three"), cell("zee")}},
		RowSrc:  []lens.Src{lens.LineSrc(2), lens.LineSrc(3)},
		HeadSrc: lens.LineSrc(0),
	}

	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		ui.Column(c).FillWidth().Children(func() {
			RenderCommandWithSelection(c, store, nil, b, ui.Rect{}, func(string) {}, nil,
				&Selection{Transcript: sel})
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	if _, ok := tester.Find("id"); !ok {
		t.Fatal("the table head is not drawn")
	}
	two, ok := tester.Find("two")
	if !ok {
		t.Fatal("the first data row is not drawn")
	}
	zee, ok := tester.Find("zee")
	if !ok {
		t.Fatal("the second data row is not drawn")
	}
	// The header and the data rows are native text nodes, so the source ranges
	// the lens named do not add a canonical row beside them.
	for _, index := range []int{0, 2, 3} {
		if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: index}); ok {
			t.Fatalf("line %d has a canonical band beside its native text", index)
		}
	}

	tester.Press(two.X+2, two.Y+two.H/2)
	tester.Move(zee.X+zee.W-1, zee.Y+zee.H/2)
	tester.Release(zee.X+zee.W-1, zee.Y+zee.H/2)
	tester.Frame()
	if got, want := sel.Text(), "two\nwhy\nthree\nzee"; got != want {
		t.Fatalf("drag over the data rows selected %q, want %q", got, want)
	}
}
