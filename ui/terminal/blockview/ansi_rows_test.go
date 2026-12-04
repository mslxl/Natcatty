package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// An ANSI view draws each screen row as its own element, inside a box with
// its own padding. The block registers the box each row really drew in, not an
// equal slice of the view's height, so the transcript's band for a line is the
// drawn row, and a drag over it selects the canonical line the view projected.
func TestNativeANSIRowsUseTheRowsOwnBoxes(t *testing.T) {
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "tool", Typed: "tool"})
	// The store keeps the block's canonical text ANSI-stripped: the rows read
	// "red" and "plain" even though the program wrote colour.
	store.Append([]byte("\n\x1b[31mred\x1b[0m\nplain\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 2 || lines[0] != "red" || lines[1] != "plain" {
		t.Fatalf("raw lines = %q, want the stripped rows", lines)
	}
	b.LensID = "test"
	b.Native = lens.ANSI{Text: "\x1b[31mred\x1b[0m\nplain"}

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

	for i, want := range []string{"red", "plain"} {
		key := transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: i}
		got, ok := sel.RowRect(key)
		if !ok {
			t.Fatalf("ANSI row %d not registered", i)
		}
		box, ok := tester.Find(want)
		if !ok {
			t.Fatalf("the ANSI row %q is not drawn", want)
		}
		if d := got.Y - box.Y; d < -0.5 || d > 0.5 {
			t.Fatalf("row %d band top %v is not the drawn row's top %v", i, got.Y, box.Y)
		}
		if d := got.H - box.H; d < -0.5 || d > 0.5 {
			t.Fatalf("row %d band height %v is not the drawn row's height %v", i, got.H, box.H)
		}
	}

	// One drag, one transcript selection: the ANSI row has no text surface of
	// its own, and the copied text is the canonical line. The drag stays left
	// of the block's hover toolbar, which floats over the row's end.
	box, _ := tester.Find("red")
	tester.Press(box.X+2, box.Y+box.H/2)
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
	tester.Release(box.X+box.W/2, box.Y+box.H/2)
	tester.Frame()
	if got := sel.Text(); got != "red" {
		t.Fatalf("drag over the ANSI row selected %q, want %q", got, "red")
	}
}
