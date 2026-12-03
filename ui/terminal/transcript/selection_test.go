package transcript

import (
	"testing"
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

// A word is the run of non-blank cells around the pointer; blank space has no
// word of its own.
func TestWordAtStopsAtBlanks(t *testing.T) {
	if from, to := wordAt("git status", 5); from != 4 || to != 9 {
		t.Fatalf("wordAt = %d..%d, want 4..9", from, to)
	}
	if from, to := wordAt("a  b", 1); from != 1 || to != 1 {
		t.Fatalf("wordAt on a space = %d..%d, want the click 1..1", from, to)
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
