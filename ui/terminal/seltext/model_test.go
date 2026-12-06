package seltext

import (
	"testing"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// modelOf returns the model of block i of src.
func modelOf(t *testing.T, src string, i int) *Model {
	t.Helper()
	m := FromMarkdown(parser.Parse(src), i)
	if m == nil {
		t.Fatalf("FromMarkdown(%q, %d) returned no model", src, i)
	}
	return m
}

// TestPlainCodeMapsRunesToItsOwnSource checks the model a code block gets:
// the text is its source, so a selection over it copies the code itself and
// every rune maps to its own byte.
func TestPlainCodeMapsRunesToItsOwnSource(t *testing.T) {
	const src = "func main() {\n\tprintln(\"hi\")\n}"
	m := Plain(src)
	if m == nil {
		t.Fatal("Plain returned no model")
	}
	if got := string(m.Runes); got != src {
		t.Fatalf("runes are %q, want %q", got, src)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Fatalf("selecting the code copies %q, want %q", got, src)
	}
	if got, want := m.Slice(0, 3), "fun"; got != want {
		t.Errorf("a substring copies %q, want %q", got, want)
	}
	if got, want := m.Slice(15, 20), "print"; got != want {
		t.Errorf("a substring after the newline copies %q, want %q", got, want)
	}
	offset := 0
	for r, want := range []rune(src) {
		if got := m.SourceAt(r, false); got != offset {
			t.Fatalf("SourceAt(%d, false) = %d, want %d", r, got, offset)
		}
		if got := m.SourceAt(r, true); got != offset {
			t.Fatalf("SourceAt(%d, true) = %d, want %d", r, got, offset)
		}
		offset += len(string(want))
	}
	if got := m.SourceAt(len(m.Runes), false); got != len(src) {
		t.Errorf("the end maps to %d, want %d", got, len(src))
	}
	for _, mk := range m.Marks {
		if !mk.Exact {
			t.Fatalf("mark at rune %d is not exact, though the source is its text", mk.Rune)
		}
	}
	if len(m.Runs) != 1 || m.Runs[0].From != 0 || m.Runs[0].To != len(m.Runes) {
		t.Fatalf("runs are %+v, want the whole text in one unstyled run", m.Runs)
	}
}

// TestPlainEmpty has no runes and no source to copy.
func TestPlainEmpty(t *testing.T) {
	m := Plain("")
	if m == nil {
		t.Fatal("Plain returned no model")
	}
	if len(m.Runes) != 0 || len(m.Marks) != 0 || len(m.Runs) != 0 {
		t.Fatalf("an empty text has %d runes, %d marks, %d runs", len(m.Runes), len(m.Marks), len(m.Runs))
	}
	if got := m.Slice(0, 0); got != "" {
		t.Fatalf("an empty text copies %q", got)
	}
}

// TestPlainParagraph checks that a paragraph without syntax maps rune for
// rune, and that both ends of a selection land on the rune's byte.
func TestPlainParagraph(t *testing.T) {
	const src = "hello world"
	m := modelOf(t, src, 1)
	if got := string(m.Runes); got != src {
		t.Fatalf("runes are %q, want %q", got, src)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Fatalf("selecting the line copies %q, want %q", got, src)
	}
	for r := 0; r <= len(m.Runes); r++ {
		if got := m.SourceAt(r, false); got != r {
			t.Errorf("SourceAt(%d, false) = %d, want %d", r, got, r)
		}
		if got := m.SourceAt(r, true); got != r {
			t.Errorf("SourceAt(%d, true) = %d, want %d", r, got, r)
		}
	}
	for _, mk := range m.Marks {
		if !mk.Exact {
			t.Fatalf("mark at rune %d is not exact, though the source is its text", mk.Rune)
		}
	}
}

// TestEmphasisAndCodeKeepTheirMarkers checks the mapping Tern has: the glyphs
// of "A bold word and code here." copy back as their source, markers included
// when the selection spans them, and without them when it selects only the
// text inside.
func TestEmphasisAndCodeKeepTheirMarkers(t *testing.T) {
	const src = "A **bold** word and `code` here."
	m := modelOf(t, src, 1)
	if got, want := string(m.Runes), "A bold word and code here."; got != want {
		t.Fatalf("runes are %q, want %q", got, want)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Fatalf("selecting the line copies %q, want %q", got, src)
	}
	if got, want := m.Slice(2, 6), "bold"; got != want {
		t.Errorf("selecting the strong text copies %q, want %q", got, want)
	}
	if got, want := m.Slice(16, 20), "code"; got != want {
		t.Errorf("selecting the code copies %q, want %q", got, want)
	}
	if got, want := m.Marks[1], (Mark{Rune: 2, Src: 4, End: 8, Exact: true}); got != want {
		t.Errorf("strong text maps as %+v, want %+v", got, want)
	}
	var bold, code bool
	for _, run := range m.Runs {
		switch {
		case run.From == 2 && run.To == 6:
			bold = run.Weight == StrongWeight
		case run.From == 16 && run.To == 20:
			code = run.Code
		}
	}
	if !bold {
		t.Error("strong text is not a weighted run")
	}
	if !code {
		t.Error("code text is not a code run")
	}

	m = modelOf(t, "*em* text", 1)
	if got, want := string(m.Runes), "em text"; got != want {
		t.Fatalf("runes are %q, want %q", got, want)
	}
	if got, want := m.Slice(0, len(m.Runes)), "*em* text"; got != want {
		t.Errorf("selecting the line copies %q, want %q", got, want)
	}
	if run := m.Runs[0]; run.From != 0 || run.To != 2 || !run.Italic {
		t.Errorf("emphasis is %+v, want an italic run over its two runes", run)
	}
}

// TestSoftBreakIsASpace checks that a line ending inside a paragraph renders
// as the space MyGo draws, while a selection that reaches the break copies the
// source's newline.
func TestSoftBreakIsASpace(t *testing.T) {
	const src = "one\ntwo"
	m := modelOf(t, src, 1)
	if got, want := string(m.Runes), "one two"; got != want {
		t.Fatalf("runes are %q, want %q", got, want)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Errorf("selecting both lines copies %q, want %q", got, src)
	}
	if got, want := m.Slice(0, 3), "one"; got != want {
		t.Errorf("selecting before the break copies %q, want %q", got, want)
	}
	if got, want := m.Slice(4, 7), "two"; got != want {
		t.Errorf("selecting after the break copies %q, want %q", got, want)
	}
	if got, want := m.SourceAt(3, false), 3; got != want {
		t.Errorf("the break starts at %d, want %d", got, want)
	}
	if got, want := m.SourceAt(3, true), 3; got != want {
		t.Errorf("the text before the break ends at %d, want %d", got, want)
	}
}

// TestListItemKeepsItsMarker checks that a selection of a list item's text
// takes the item's marker, as Tern copies it, whether the model is built from
// the item or from its first paragraph.
func TestListItemKeepsItsMarker(t *testing.T) {
	const src = "- alpha bullet"
	for _, block := range []int{2, 3} { // the item and its paragraph
		m := modelOf(t, src, block)
		if got, want := string(m.Runes), "alpha bullet"; got != want {
			t.Fatalf("block %d: runes are %q, want %q", block, got, want)
		}
		if got := m.Slice(0, len(m.Runes)); got != src {
			t.Errorf("block %d: selecting the item copies %q, want %q", block, got, src)
		}
		if got, want := m.Slice(1, len(m.Runes)), "lpha bullet"; got != want {
			t.Errorf("block %d: selecting past the first rune copies %q, want %q", block, got, want)
		}
	}
	const ordered = "1. first"
	if got := modelOf(t, ordered, 2).Slice(0, 5); got != ordered {
		t.Errorf("ordered item copies %q, want %q", got, ordered)
	}
}

// TestCJKText checks that the mapping counts bytes, not runes, through
// multi-byte text.
func TestCJKText(t *testing.T) {
	const src = "世界很大"
	m := modelOf(t, src, 1)
	if len(m.Runes) != 4 {
		t.Fatalf("runes are %q, want four", string(m.Runes))
	}
	for r, want := range []int{0, 3, 6, 9, 12} {
		if got := m.SourceAt(r, false); got != want {
			t.Errorf("SourceAt(%d, false) = %d, want %d", r, got, want)
		}
		if got := m.SourceAt(r, true); got != want {
			t.Errorf("SourceAt(%d, true) = %d, want %d", r, got, want)
		}
	}
	if got, want := m.Slice(1, 3), "界很"; got != want {
		t.Errorf("selecting two runes copies %q, want %q", got, want)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Errorf("selecting the line copies %q, want %q", got, src)
	}
}

// TestHardLineBreak checks a hard break: the two spaces that make it paint no
// glyphs, so a selection that stops before the break leaves them out, and one
// that takes the break takes them with the newline.
func TestHardLineBreak(t *testing.T) {
	const src = "line one  \nline two"
	m := modelOf(t, src, 1)
	if got, want := string(m.Runes), "line one\nline two"; got != want {
		t.Fatalf("runes are %q, want %q", got, want)
	}
	if got, want := m.Slice(0, 8), "line one"; got != want {
		t.Errorf("selecting before the break copies %q, want %q", got, want)
	}
	if got, want := m.Slice(0, 9), "line one  \n"; got != want {
		t.Errorf("selecting through the break copies %q, want %q", got, want)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Errorf("selecting both lines copies %q, want %q", got, src)
	}
	if got, want := m.SourceAt(8, false), 10; got != want {
		t.Errorf("the break starts at %d, want %d", got, want)
	}
	if got, want := m.SourceAt(8, true), 8; got != want {
		t.Errorf("the text before the break ends at %d, want %d", got, want)
	}
	if m.Marks[1].Exact {
		t.Error("the break's mark claims to be its source's bytes")
	}
}

// TestEscapesAndEntitiesMapToTheirWrittenForm documents the escape policy: the
// parser decodes "\*" and "&amp;", so their text is not the source and cannot
// map byte for byte. Each is a mark of its own covering the written form,
// flagged not exact, so a selection of the rune copies what wrote it. A rune
// inside a mark that covers several runes — a code span with a line ending —
// cannot say where its boundary is: SourceAt falls back to the mark's end
// rather than answering with an offset it cannot know.
func TestEscapesAndEntitiesMapToTheirWrittenForm(t *testing.T) {
	const src = `hello \*world\* &amp; more`
	m := modelOf(t, src, 1)
	if got, want := string(m.Runes), "hello *world* & more"; got != want {
		t.Fatalf("runes are %q, want %q", got, want)
	}
	if got := m.Slice(0, len(m.Runes)); got != src {
		t.Fatalf("selecting the line copies %q, want %q", got, src)
	}
	if got, want := m.Slice(6, 7), `\*`; got != want {
		t.Errorf("selecting the escaped star copies %q, want %q", got, want)
	}
	if got, want := m.Slice(14, 15), "&amp;"; got != want {
		t.Errorf("selecting the entity copies %q, want %q", got, want)
	}
	if got, want := m.Slice(7, 12), "world"; got != want {
		t.Errorf("selecting the word between them copies %q, want %q", got, want)
	}
	if got, want := m.Marks[1], (Mark{Rune: 6, Src: 6, End: 8, Exact: false}); got != want {
		t.Errorf("the escaped star maps as %+v, want %+v", got, want)
	}
	if got, want := m.Marks[5], (Mark{Rune: 14, Src: 16, End: 21, Exact: false}); got != want {
		t.Errorf("the entity maps as %+v, want %+v", got, want)
	}

	const wrapped = "a `x\ny` b"
	m = modelOf(t, wrapped, 1)
	if got, want := m.SourceAt(3, false), 6; got != want {
		t.Errorf("SourceAt inside a rune whose written form is not its text = %d, want the mark's end %d", got, want)
	}
}

// TestFromMarkdownWalksAContainersSubtreeInDocumentOrder checks the documented
// promise for a container: the first block of its subtree that holds inline
// text comes back, not a later sibling of the container and not nil. The root
// is the case that used to fail: a document whose first top-level block is a
// list found no paragraph, because only direct children were inspected.
func TestFromMarkdownWalksAContainersSubtreeInDocumentOrder(t *testing.T) {
	const src = "- first\n\n> quoted"
	tests := []struct {
		kind  parser.Kind
		runes string
		slice string
	}{
		{parser.Root, "first", "- first"},
		{parser.List, "first", "- first"},
		{parser.Item, "first", "- first"},
		{parser.Quote, "quoted", "quoted"},
	}
	d := parser.Parse(src)
	for _, tt := range tests {
		i := -1
		for j := 0; j < d.Len(); j++ {
			if d.Block(j).Kind == tt.kind {
				i = j
				break
			}
		}
		if i < 0 {
			t.Fatalf("%v block is not in the document", tt.kind)
		}
		m := FromMarkdown(d, i)
		if m == nil {
			t.Errorf("FromMarkdown(%q, %v) returned no model", src, tt.kind)
			continue
		}
		if got := string(m.Runes); got != tt.runes {
			t.Errorf("block %v: runes are %q, want %q", tt.kind, got, tt.runes)
		}
		if got := m.Slice(0, len(m.Runes)); got != tt.slice {
			t.Errorf("block %v: selecting the line copies %q, want %q", tt.kind, got, tt.slice)
		}
	}

	const table = "| a | b |\n| --- | --- |\n| c | d |"
	td := parser.Parse(table)
	m := FromMarkdown(td, 1)
	if m == nil || string(m.Runes) != "a" {
		t.Fatalf("FromMarkdown(%q, table) = %v, want the header cell %q", table, m, "a")
	}
	if got := m.Slice(0, len(m.Runes)); got != "a" {
		t.Errorf("the table's first cell copies %q, want %q", got, "a")
	}
}
