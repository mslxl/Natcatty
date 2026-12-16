package transcript

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// newSelection builds a selection over output rows owned by block 1, without
// elements: the copy text only needs the rows' canonical text and order.
func newSelection(rows ...string) *Selection {
	s := &Selection{}
	s.Reset(10)
	for i, text := range rows {
		key := Key{Kind: Output, Owner: 1, Index: i}
		s.put(row{key: key, text: text, cells: cellWidthOf(text), textRow: true})
	}
	s.Commit()
	return s
}

func selectCells(s *Selection, anchorRow, anchorCol, caretRow, caretCol int) {
	s.anchor = Point{Key: Key{Kind: Output, Owner: 1, Index: anchorRow}, Col: anchorCol}
	s.caret = Point{Key: Key{Kind: Output, Owner: 1, Index: caretRow}, Col: caretCol}
	s.has = true
}

// Copy takes one line per selected row, keeps an inner blank line as an empty
// line, and drops the blank rows the selection ends on.
func TestSelectionTextJoinsRowsAndTrimsTrailingBlanks(t *testing.T) {
	s := newSelection("one", "", "three", "", "")
	selectCells(s, 0, 0, 4, 0)
	if got, want := s.Text(), "one\n\nthree"; got != want {
		t.Fatalf("selection text = %q, want %q", got, want)
	}
}

// A line's trailing blanks are not part of its text, as Terminal's copy omits
// cells past what the program wrote.
func TestSelectionTextTrimsLineEnds(t *testing.T) {
	s := newSelection("ab   ", "cd ")
	selectCells(s, 0, 0, 1, 2)
	if got, want := s.Text(), "ab\ncd"; got != want {
		t.Fatalf("selection text = %q, want %q", got, want)
	}
}

// A selection endpoint inside a wide rune names the rune whole, in both
// directions, and never splits it between two cells.
func TestSelectionTextKeepsWideRunesWhole(t *testing.T) {
	s := newSelection("a你b")
	selectCells(s, 0, 1, 0, 2)
	if got, want := s.Text(), "你"; got != want {
		t.Fatalf("selection text = %q, want %q", got, want)
	}
	if got := clusterStart("a你b", 2); got != 1 {
		t.Fatalf("clusterStart(2) = %d, want the wide rune's first cell 1", got)
	}
}

// A double click on blank space selects nothing, so wordAt stays at the click.
func TestWordAtStopsAtBlanks(t *testing.T) {
	if from, to := wordAt("git status", 5); from != 4 || to != 9 {
		t.Fatalf("wordAt = %d..%d, want 4..9", from, to)
	}
	if from, to := wordAt("a  b", 1); from != 1 || to != 1 {
		t.Fatalf("wordAt on a space = %d..%d, want the click 1..1", from, to)
	}
}

// A word is the maximal run of letters, digits and underscores, with every
// other rune a boundary. The values are Tern's measured selection for each
// input: punctuation splits words, an underscore joins them, and CJK text is
// one word with the Latin letters that follow it.
func TestWordAtSelectsWordRuns(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		col      int
		wantFrom int
		wantTo   int
	}{
		{"comma", "hello,world", 1, 0, 4},
		{"comma second word", "hello,world", 7, 6, 10},
		{"slash", "a/b/c", 2, 2, 2},
		{"hyphen", "foo-bar", 1, 0, 2},
		{"dot", "1.2.3", 2, 2, 2},
		{"underscore", "foo_bar", 3, 0, 6},
		{"cjk", "世界很大", 3, 0, 7},
		{"cjk with latin", "世界abc", 1, 0, 6},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			from, to := wordAt(c.text, c.col)
			if from != c.wantFrom || to != c.wantTo {
				t.Fatalf("wordAt(%q, %d) = %d..%d, want %d..%d", c.text, c.col, from, to, c.wantFrom, c.wantTo)
			}
		})
	}
}

// A virtualized owner resolves rows that are not registered in the frame,
// keeps its place among the registered rows, and copies blank rows as empty
// lines; Select All reaches its last row too.
func TestVirtualSourceResolvesUnbuiltRows(t *testing.T) {
	s := &Selection{}
	s.Reset(10)
	s.put(row{key: Key{Kind: Prompt, Owner: 1, Index: 0}, text: "$ cmd", cells: 5})
	lines := []string{"one", "", "three", "four"}
	s.AddVirtual(Output, 1, len(lines), func(i int) string { return lines[i] })
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 7}, text: "$ next", cells: 6})
	s.Commit()

	s.anchor = Point{Key: Key{Kind: Output, Owner: 1, Index: 1}}
	s.caret = Point{Key: Key{Kind: Output, Owner: 1, Index: 3}, Col: 2}
	s.has = true
	if got, want := s.Text(), "\nthree\nfou"; got != want {
		t.Fatalf("virtual selection text = %q, want %q", got, want)
	}

	s.SelectAll()
	if got, want := s.Text(), "$ cmd\none\n\nthree\nfour\n$ next"; got != want {
		t.Fatalf("select-all over a virtual owner = %q, want %q", got, want)
	}
}

// A selection whose rows are gone is dropped rather than copied from whatever
// took their place.
func TestCommitDropsASelectionWhoseRowsAreGone(t *testing.T) {
	s := newSelection("one", "two")
	selectCells(s, 0, 0, 1, 2)
	s.Reset(10)
	s.index[Key{Kind: Output, Owner: 2, Index: 0}] = 0
	s.rows = append(s.rows, row{key: Key{Kind: Output, Owner: 2, Index: 0}, text: "new", cells: 3})
	s.Commit()
	if !s.Empty() {
		t.Fatalf("selection survived its rows: %q", s.Text())
	}
}

// A row can leave the frame while its owner stays in the document (the replay
// cap drops a row being selected). The selection stays, and Copy keeps the text
// the user last saw.
func TestSelectionKeepsItsTextWhileItsOwnerOutlivesTheRows(t *testing.T) {
	s := newSelection("one", "two")
	selectCells(s, 0, 0, 1, 2)
	s.Reset(10)
	s.put(row{key: Key{Kind: Output, Owner: 1, Index: 9}, text: "later", cells: 5})
	s.Commit()
	if s.Empty() {
		t.Fatal("selection was dropped although its block still has rows")
	}
	if got, want := s.Text(), "one\ntwo"; got != want {
		t.Fatalf("selection text after its rows left = %q, want %q", got, want)
	}
}

// A selection made on the live screen follows its rows into the block that
// draws them once the command ends: the prompt and output are the same rows of
// the document, named by the block now.
func TestCarryLiveReHomesASelectionOntoTheBlock(t *testing.T) {
	s := &Selection{}
	s.Reset(10)
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 3}, text: "$ cmd", cells: 5})
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 4}, text: "one", cells: 3})
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 5}, text: "two", cells: 3})
	s.Commit()
	s.anchor = Point{Key: Key{Kind: Live, Owner: 0, Index: 4}}
	s.caret = Point{Key: Key{Kind: Live, Owner: 0, Index: 5}, Col: 2}
	s.has = true

	s.Reset(10)
	s.CarryLive(0, 3, [][]ui.Span{{{Text: "$ cmd"}}}, func() []string { return []string{"one", "two"} }, 7)
	s.put(row{key: Key{Kind: Prompt, Owner: 7, Index: 0}, text: "$ cmd", cells: 5})
	s.put(row{key: Key{Kind: Output, Owner: 7, Index: 0}, text: "one", cells: 3})
	s.put(row{key: Key{Kind: Output, Owner: 7, Index: 1}, text: "two", cells: 3})
	s.Commit()

	if want := (Key{Kind: Output, Owner: 7, Index: 0}); s.anchor.Key != want {
		t.Fatalf("anchor key = %+v, want %+v", s.anchor.Key, want)
	}
	if want := (Key{Kind: Output, Owner: 7, Index: 1}); s.caret.Key != want {
		t.Fatalf("caret key = %+v, want %+v", s.caret.Key, want)
	}
	if got, want := s.Text(), "one\ntwo"; got != want {
		t.Fatalf("carried selection text = %q, want %q", got, want)
	}
}

// A live row whose text is not the block's line (the program repainted, or the
// grid wrapped it) is not the row the block draws: the selection keeps its
// place and copies the text it had.
func TestCarryLiveLeavesARepaintedRowOnTheScreen(t *testing.T) {
	s := &Selection{}
	s.Reset(10)
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 3}, text: "$ cmd", cells: 5})
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 4}, text: "progress 10%", cells: 12})
	s.Commit()
	s.anchor = Point{Key: Key{Kind: Live, Owner: 0, Index: 4}}
	s.caret = Point{Key: Key{Kind: Live, Owner: 0, Index: 4}, Col: 11}
	s.has = true
	if got, want := s.Text(), "progress 10%"; got != want {
		t.Fatalf("live selection text = %q, want %q", got, want)
	}

	s.Reset(10)
	s.CarryLive(0, 3, [][]ui.Span{{{Text: "$ cmd"}}}, func() []string { return []string{"progress 100%"} }, 7)
	s.put(row{key: Key{Kind: Prompt, Owner: 7, Index: 0}, text: "$ cmd", cells: 5})
	s.put(row{key: Key{Kind: Output, Owner: 7, Index: 0}, text: "progress 100%", cells: 13})
	// The next prompt is live, so the screen still owns rows; the selected row
	// itself is not drawn there anymore.
	s.put(row{key: Key{Kind: Live, Owner: 0, Index: 6}, text: "$ ", cells: 2})
	s.Commit()

	if want := (Key{Kind: Live, Owner: 0, Index: 4}); s.anchor.Key != want {
		t.Fatalf("anchor key = %+v, want it left at %+v", s.anchor.Key, want)
	}
	if got, want := s.Text(), "progress 10%"; got != want {
		t.Fatalf("selection text = %q, want the text the user saw %q", got, want)
	}
}

// Select All takes every row, and Cover paints exactly the selected cells.
func TestSelectAllAndCover(t *testing.T) {
	s := newSelection("ab", "cde")
	s.SelectAll()
	if got, want := s.Text(), "ab\ncde"; got != want {
		t.Fatalf("select all text = %q, want %q", got, want)
	}
	selectCells(s, 0, 1, 1, 1)
	if from, to, ok := s.Cover(Key{Kind: Output, Owner: 1, Index: 0}); !ok || from != 1 || to != 1 {
		t.Fatalf("first row cover = %d..%d, want 1..1", from, to)
	}
	if from, to, ok := s.Cover(Key{Kind: Output, Owner: 1, Index: 1}); !ok || from != 0 || to != 1 {
		t.Fatalf("last row cover = %d..%d, want 0..1", from, to)
	}
	if _, _, ok := s.Cover(Key{Kind: Output, Owner: 2, Index: 0}); ok {
		t.Fatal("cover named an unselected row")
	}
}
