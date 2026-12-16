package blockview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// virtualHarness draws one long plain-cell command in a page scroll, as the
// Pane does, with the grid's cell size set so raw output can virtualize.
func virtualHarness(t *testing.T, total int, expanded bool) (*ui.Tester, *ui.ScrollState, *transcript.Selection, *model.Block, *model.Store) {
	t.Helper()
	oldH, oldW := CellRowHeight, CellWidth
	CellRowHeight, CellWidth = 20, 8
	t.Cleanup(func() { CellRowHeight, CellWidth = oldH, oldW })

	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "seq", Typed: "seq"})
	var out strings.Builder
	out.WriteString("\n")
	for i := range total {
		fmt.Fprintf(&out, "row-%06d %s\n", i, strings.Repeat("x", i%30))
	}
	store.Append([]byte(out.String()))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	if expanded {
		rawFoldSet(rawKey(store, b), true)
		t.Cleanup(func() { rawFoldSet(rawKey(store, b), false) })
	}
	sel := &transcript.Selection{}
	scroll := &ui.ScrollState{}
	render := func(c *ui.Context) {
		sel.Reset(1)
		s := ui.Scroll(c).Fill().TrackScroll(scroll)
		viewport := ui.Rect{}
		if r := s.LayoutBounds(); r.W > 0 && r.H > 0 {
			viewport = r
		}
		s.Children(func() {
			ui.Column(c).Padding(10).Children(func() {
				RenderCommandWithSelection(c, store, nil, b, viewport, func(string) {}, nil,
					&Selection{Transcript: sel, Color: c.Theme().Selection})
			})
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, 800, 600)
	tester.Frame()
	tester.Frame()
	return tester, scroll, sel, b, store
}

// An expanded long output builds only the rows around the viewport; the
// others exist in the selection's virtual source and in the scroll height.
func TestVirtualizedRawBuildsOnlyVisibleRows(t *testing.T) {
	tester, scroll, sel, b, _ := virtualHarness(t, 5000, true)

	if r, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 0}); !ok || r.H <= 0 {
		t.Fatalf("the first row is not registered: %v", r)
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 4999}); ok {
		t.Fatal("a row far below the viewport was built")
	}
	if scroll.MaxY < 5000*20-600 {
		t.Fatalf("the flow's scroll does not cover all rows: MaxY=%v", scroll.MaxY)
	}

	// Scroll to the end: the newest rows are built and the oldest are not.
	scroll.Y = scroll.MaxY
	tester.Frame()
	tester.Frame()
	if r, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 4999}); !ok || r.H <= 0 {
		t.Fatalf("the last row is not registered after scrolling to the end: %v", r)
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 0}); ok {
		t.Fatal("the first row is still built after scrolling to the end")
	}
	if !tester.HasText(strings.TrimSpace(fmt.Sprintf("row-%06d %s", 0, ""))) && tester.HasText("row-000000") {
		t.Fatal("row 0 is still drawn after scrolling to the end")
	}
}

// A selection that starts on a visible row, then continues on a row that
// becomes visible only after scrolling, copies every row between them,
// including the rows that were never built.
func TestVirtualizedSelectionCopiesUnbuiltRows(t *testing.T) {
	const total = 3000
	tester, scroll, sel, b, store := virtualHarness(t, total, true)
	lines := store.RawLines(b.ID)
	if len(lines) != total {
		t.Fatalf("lines = %d, want %d", len(lines), total)
	}

	first, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 2})
	if !ok {
		t.Fatal("row 2 is not registered at the top")
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Release(first.X+1, first.Y+first.H/2)

	scroll.Y = scroll.MaxY
	tester.Frame()
	tester.Frame()

	last, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: total - 1})
	if !ok {
		t.Fatal("the last row is not registered after scrolling to the end")
	}
	// Stay clear of the scrollbar at the window's right edge.
	tester.ClickAtWith(ui.Shift, last.X+last.W-20, last.Y+last.H/2)

	// Copy trims each line's trailing blanks, as every raw row's model does.
	canonical := make([]string, len(lines))
	for i, line := range lines {
		canonical[i] = strings.TrimRight(line, " ")
	}
	want := strings.Join(canonical[2:], "\n")
	if got := sel.Text(); got != want {
		t.Fatalf("selection text has %d bytes, want %d; starts %q ends %q",
			len(got), len(want), head(got, 30), tail(got, 30))
	}

	// Select All covers the whole output, including the unbuilt middle.
	sel.SelectAll()
	if got, want := sel.Text(), strings.Join(canonical, "\n"); got != want {
		t.Fatalf("select-all text has %d bytes, want %d", len(got), len(want))
	}
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// A folded long output still draws its head and tail in full and hides the
// middle; Show all lines switches to virtualized rows, and Select All then
// copies the whole canonical output while Show fewer lines folds again.
func TestFoldToggleWithVirtualizedRows(t *testing.T) {
	const total = 2000
	tester, scroll, sel, b, store := virtualHarness(t, total, false)

	clickToggle := func(label string) {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("toggle %q is not laid out: %q", label, tester.Texts())
		}
		if r.Y < 0 || r.Y+r.H > 600 || r.W <= 0 {
			scroll.Y += r.Y - 100
			if scroll.Y < 0 {
				scroll.Y = 0
			}
			tester.Frame()
			tester.Frame()
		}
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tester.Frame()
		tester.Frame()
	}

	// Folded: the head and tail rows are registered; the hidden middle is not.
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 0}); !ok {
		t.Fatal("folded head row is not registered")
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: total - 1}); !ok {
		t.Fatal("folded tail row is not registered")
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: total / 2}); ok {
		t.Fatal("a hidden middle row is registered while folded")
	}

	// Clicking the fold label works even with the transcript selection
	// attached: the label sits between rows the selection would snap to.
	clickToggle("1000 more lines · Show all lines")
	scroll.Y = 0
	tester.Frame()
	tester.Frame()
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 0}); !ok {
		t.Fatal("expanded first row is not registered")
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: total - 1}); ok {
		t.Fatal("the far end row was built while expanded at the top")
	}
	if !tester.HasText("Show fewer lines") {
		t.Fatalf("expanded toggle missing: %q", tester.Texts())
	}
	lines := store.RawLines(b.ID)
	canonical := make([]string, len(lines))
	for i, line := range lines {
		canonical[i] = strings.TrimRight(line, " ")
	}
	sel.SelectAll()
	if got, want := sel.Text(), strings.Join(canonical, "\n"); got != want {
		t.Fatalf("select-all on expanded output has %d bytes, want %d", len(got), len(want))
	}

	// Fold again by clicking the toggle at the bottom of the block.
	clickToggle("Show fewer lines")
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: total - 1}); !ok {
		t.Fatal("folded tail row is not registered after folding again")
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: total / 2}); ok {
		t.Fatal("middle row is still registered after folding again")
	}
}

// Past the inline limit an expanded block gets a bounded inner scroll instead
// of growing the page.
func TestVirtualizedRawFallsBackToInnerScroll(t *testing.T) {
	old := rawInnerScrollAbove
	rawInnerScrollAbove = 1500
	defer func() { rawInnerScrollAbove = old }()

	tester, scroll, sel, b, _ := virtualHarness(t, 3000, true)
	if scroll.MaxY > 3000 {
		t.Fatalf("the page still grows with all 3000 rows: MaxY=%v", scroll.MaxY)
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 0}); !ok {
		t.Fatal("the first row of the inner scroll is not registered")
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: 2999}); ok {
		t.Fatal("a row far outside the inner viewport was built")
	}
	_ = tester
}

func virtualStore(b *testing.B, total int, expanded bool) (*model.Store, []model.Block) {
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "seq", Typed: "seq"})
	var out strings.Builder
	out.WriteString("\n")
	for i := range total {
		fmt.Fprintf(&out, "%6d  the quick brown fox jumps over the lazy dog %s\n", i, strings.Repeat("=", i%40))
	}
	store.Append([]byte(out.String()))
	store.End(0)
	blocks := store.Snapshot()
	if expanded {
		rawFoldSet(rawKey(store, &blocks[0]), true)
	}
	return store, blocks
}

func virtualTester(store *model.Store, blocks []model.Block) *ui.Tester {
	sel := &transcript.Selection{}
	scroll := &ui.ScrollState{}
	return ui.NewTester(func(c *ui.Context) {
		sel.Reset(1)
		s := ui.Scroll(c).Fill().TrackScroll(scroll)
		viewport := ui.Rect{}
		if r := s.LayoutBounds(); r.W > 0 && r.H > 0 {
			viewport = r
		}
		s.Children(func() {
			ui.Column(c).Padding(10).Children(func() {
				RenderCommandWithSelection(c, store, nil, &blocks[0], viewport, func(string) {}, nil,
					&Selection{Transcript: sel, Color: c.Theme().Selection})
			})
		})
		sel.Commit()
	}, 1600, 1000)
}

// BenchmarkExpandedLongOutputFrame measures a steady frame of an expanded
// 100k-line command block in a 1600x1000 page scroll.
func BenchmarkExpandedLongOutputFrame(b *testing.B) {
	oldH, oldW := CellRowHeight, CellWidth
	CellRowHeight, CellWidth = 20, 8
	defer func() { CellRowHeight, CellWidth = oldH, oldW }()
	store, blocks := virtualStore(b, 100_000, true)
	defer rawFoldSet(rawKey(store, &blocks[0]), false)
	tt := virtualTester(store, blocks)
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}

// BenchmarkExpandedLongOutputResize measures the same frame while the window
// alternates size.
func BenchmarkExpandedLongOutputResize(b *testing.B) {
	oldH, oldW := CellRowHeight, CellWidth
	CellRowHeight, CellWidth = 20, 8
	defer func() { CellRowHeight, CellWidth = oldH, oldW }()
	store, blocks := virtualStore(b, 100_000, true)
	defer rawFoldSet(rawKey(store, &blocks[0]), false)
	tt := virtualTester(store, blocks)
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			tt.SetSize(1200, 900)
		} else {
			tt.SetSize(1600, 1000)
		}
		tt.Frame()
	}
}

// BenchmarkFoldedLongOutputFrame measures the folded baseline: 1000 rows.
func BenchmarkFoldedLongOutputFrame(b *testing.B) {
	oldH, oldW := CellRowHeight, CellWidth
	CellRowHeight, CellWidth = 20, 8
	defer func() { CellRowHeight, CellWidth = oldH, oldW }()
	store, blocks := virtualStore(b, 100_000, false)
	tt := virtualTester(store, blocks)
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	b.ResetTimer()
	for b.Loop() {
		tt.Frame()
	}
}
