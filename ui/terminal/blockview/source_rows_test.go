package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// A lens view transforms and may reorder the output: here the list shows the
// second canonical line above the first. The rows must follow the source lines
// the lens named, not their position in the view, so a drag over the drawn row
// selects the canonical line that row was built from.
func TestNativeListRowsFollowTheirSourceLines(t *testing.T) {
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
	for _, tc := range []struct {
		index int
		box   ui.Rect
	}{
		{1, one}, // canonical "one" is drawn first
		{0, two}, // canonical "two" is drawn second
	} {
		band, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: tc.index})
		if !ok {
			t.Fatalf("line %d not registered", tc.index)
		}
		if band.Y > tc.box.Y+0.5 || band.Y+band.H < tc.box.Y+tc.box.H-0.5 {
			t.Fatalf("line %d band %v does not cover its drawn row %v", tc.index, band, tc.box)
		}
	}

	// One drag over the first drawn row selects the line it names, not the
	// first line of the output. The drag stays left of the block's hover
	// toolbar, which floats over the row's end. The row is clickable, so MyGo
	// gives the press to it and the Pane's own poll follows the pointer (see
	// appview); the test moves the transcript's free end the same way.
	tester.Press(one.X+2, one.Y+one.H/2)
	if !sel.Dragging() {
		t.Fatal("the press on a list row did not start a transcript selection")
	}
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, one.X+one.W/2, one.Y+one.H/2)
	tester.Release(one.X+one.W/2, one.Y+one.H/2)
	tester.Frame()
	if got := sel.Text(); got != "one" {
		t.Fatalf("drag over the first drawn row selected %q, want %q", got, "one")
	}
}

// A table view draws a header and its data rows, while the output also carries
// lines the table does not draw (a column rule, a row-count footer). Each drawn
// row names its own output line, so the bands follow the row and a drag over two
// data rows selects exactly those canonical lines, footer excluded.
func TestNativeTableRowsFollowTheirSourceLines(t *testing.T) {
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "sqlite3", Typed: "sqlite3"})
	store.Append([]byte("\n a | b\n---+---\n 1 | x\n 2 | y\n(2 rows)\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 5 || lines[0] != " a | b" || lines[4] != "(2 rows)" {
		t.Fatalf("raw lines = %q, want the table with its rule and footer", lines)
	}
	b.LensID = "test"
	cell := func(s string) lens.Cell { return lens.Cell{Spans: []lens.Span{{Text: s}}} }
	b.Native = lens.Table{
		Cols:    []lens.Col{{ID: "a", Head: "a"}, {ID: "b", Head: "b"}},
		Rows:    [][]lens.Cell{{cell("1"), cell("x")}, {cell("2"), cell("y")}},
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

	head, ok := tester.Find("a")
	if !ok {
		t.Fatal("the table head is not drawn")
	}
	x, ok := tester.Find("x")
	if !ok {
		t.Fatal("the first data row is not drawn")
	}
	y, ok := tester.Find("y")
	if !ok {
		t.Fatal("the second data row is not drawn")
	}
	for _, tc := range []struct {
		index int
		box   ui.Rect
	}{
		{0, head}, // the header line
		{2, x},    // the first data row, though the view also draws a rule line
		{3, y},    // the second data row
	} {
		band, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: tc.index})
		if !ok {
			t.Fatalf("line %d not registered", tc.index)
		}
		if band.Y > tc.box.Y+0.5 || band.Y+band.H < tc.box.Y+tc.box.H-0.5 {
			t.Fatalf("line %d band %v does not cover its drawn row %v", tc.index, band, tc.box)
		}
	}

	tester.Press(x.X+2, x.Y+x.H/2)
	tester.Move(y.X+y.W/2, y.Y+y.H/2)
	tester.Release(y.X+y.W/2, y.Y+y.H/2)
	tester.Frame()
	if got, want := sel.Text(), " 1 | x\n 2 | y"; got != want {
		t.Fatalf("drag over the data rows selected %q, want %q", got, want)
	}
}
