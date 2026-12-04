package blockview

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// A code view soft-wraps its lines, so the view's height is not split equally
// among the canonical lines: a line that takes several rows owns its own band.
// The block asks the editor for its line layout (LineBands) and registers those
// bands, so a pointer over the wrapped line names that line and not the one an
// equal division would put there.
func TestNativeCodeRowsFollowTheWidgetsWrappedLines(t *testing.T) {
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "cat", Typed: "cat"})
	long := strings.Repeat("wrap ", 120)
	store.Append([]byte("\n" + long + "\ntarget\ntail\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	lines := store.RawLines(b.ID)
	if len(lines) != 3 {
		t.Fatalf("raw lines = %d %q, want the wrapped, target and tail lines", len(lines), lines)
	}
	b.LensID = "test"
	b.Native = lens.Code{Text: strings.Join(lines, "\n"), Lang: "text"}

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

	key := func(i int) transcript.Key {
		return transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: i}
	}
	r0, ok0 := sel.RowRect(key(0))
	r1, ok1 := sel.RowRect(key(1))
	r2, ok2 := sel.RowRect(key(2))
	if !ok0 || !ok1 || !ok2 {
		t.Fatalf("native rows not registered: %v %v %v", ok0, ok1, ok2)
	}
	if r0.H <= r1.H*2 {
		t.Fatalf("wrapped line band %+v is not taller than the one-line band %+v: the view's own layout was not used", r0, r1)
	}
	if d := r1.Y - (r0.Y + r0.H); d < -0.5 || d > 0.5 {
		t.Fatalf("bands are not contiguous: line 1 starts at %v, line 0 ends at %v", r1.Y, r0.Y+r0.H)
	}
	if d := r1.H - r2.H; d < -0.5 || d > 0.5 {
		t.Fatalf("one-line bands differ: target %v, tail %v", r1.H, r2.H)
	}

	// A drag over the code view is the transcript's selection, not the
	// read-only editor's own: one gesture, one set of rows.
	tester.Press(r1.X+2, r1.Y+r1.H/2)
	tester.Move(r1.X+r1.W-2, r1.Y+r1.H/2)
	tester.Release(r1.X+r1.W-2, r1.Y+r1.H/2)
	tester.Frame()
	if got := sel.Text(); got != "target" {
		t.Fatalf("drag over the code view selected %q, want the canonical line %q", got, "target")
	}
}
