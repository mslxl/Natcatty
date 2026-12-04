package lensview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
)

// LineBands describes the view's one line-based surface: the code editor
// (one widget holding its lines) or the ANSI mini terminal (one element per
// screen row). A view with two such surfaces cannot say which lines belong to
// which, so it records nothing and the caller keeps its fallback mapping.
func TestBandsRecordOneSurfaceOnly(t *testing.T) {
	code := lens.Code{Text: "one\ntwo", Lang: "text"}
	ansi := lens.ANSI{Text: "\x1b[31mred\x1b[0m"}

	bandsOf := func(n lens.Node) *LineBands {
		var b *LineBands
		tester := ui.NewTester(func(c *ui.Context) {
			// A recorder is per frame, as the caller declares it while it
			// builds its body: the next frame's surface would otherwise look
			// like a second surface.
			b = &LineBands{}
			RenderIntoMenuBands(c, n, "bands-test", nil, nil, b)
		}, 400, 300)
		tester.Frame()
		return b
	}

	if b := bandsOf(code); len(b.Lines) != 2 || len(b.Rows) != 0 {
		t.Fatalf("code bands = %d lines, %d rows; want the editor's 2 lines", len(b.Lines), len(b.Rows))
	}
	b := bandsOf(ansi)
	if len(b.Rows) != 1 || len(b.Lines) != 0 {
		t.Fatalf("ANSI bands = %d lines, %d rows; want the screen's 1 row", len(b.Lines), len(b.Rows))
	}
	if b.Rows[0].Text != "red" {
		t.Fatalf("ANSI row text = %q, want %q", b.Rows[0].Text, "red")
	}

	both := bandsOf(lens.Column{Children: []lens.Node{code, ansi}})
	if len(both.Lines) != 0 || len(both.Rows) != 0 {
		t.Fatalf("two surfaces kept %d lines, %d rows; want none", len(both.Lines), len(both.Rows))
	}
}

// A node that named its source lines reports the element the view drew for it,
// so the caller can register those lines at the element's box. Unlike the line
// surface, several sourced nodes can share one view without ambiguity.
func TestBandsRecordSourcedNodes(t *testing.T) {
	bandsOf := func(n lens.Node) *LineBands {
		var b *LineBands
		tester := ui.NewTester(func(c *ui.Context) {
			b = &LineBands{}
			RenderIntoMenuBands(c, n, "bands-test", nil, nil, b)
		}, 400, 300)
		tester.Frame()
		return b
	}

	list := lens.List{Items: []lens.Item{
		{Label: []lens.Span{{Text: "one"}}, Src: lens.LineSrc(3)},
		{Label: []lens.Span{{Text: "two"}}}, // no source: not recorded
	}}
	if b := bandsOf(list); len(b.SourceRows) != 1 || b.SourceRows[0].Src != lens.LineSrc(3) {
		t.Fatalf("list sources = %+v, want only the item that named line 3", b.SourceRows)
	}

	table := lens.Table{
		Cols:    []lens.Col{{Head: "Name"}},
		Rows:    [][]lens.Cell{{{Spans: []lens.Span{{Text: "a"}}}}, {{Spans: []lens.Span{{Text: "b"}}}}},
		HeadSrc: lens.LineSrc(0),
		RowSrc:  []lens.Src{lens.LineSrc(1), lens.LineSrc(2)},
	}
	b := bandsOf(table)
	want := []lens.Src{lens.LineSrc(0), lens.LineSrc(1), lens.LineSrc(2)}
	if len(b.SourceRows) != len(want) {
		t.Fatalf("table sources = %+v, want the header and both rows", b.SourceRows)
	}
	for i := range want {
		if b.SourceRows[i].Src != want[i] {
			t.Fatalf("table source %d = %+v, want %+v", i, b.SourceRows[i].Src, want[i])
		}
	}
}
