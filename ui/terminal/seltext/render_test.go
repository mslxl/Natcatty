package seltext

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func red() ui.Color { return ui.RGBA(255, 0, 0, 1) }

// spanTexts joins the texts of spans, to check their pieces and order at once.
func spanTexts(spans []ui.Span) string {
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.Text)
	}
	return b.String()
}

// TestRenderSplitsInsideASpan checks that a selection strictly inside one run
// yields three spans, the selection's own in the middle, and that only it is
// highlighted.
func TestRenderSplitsInsideASpan(t *testing.T) {
	m := modelOf(t, "hello world", 1)
	spans := Render(m, 3, 8, red())
	if len(spans) != 3 {
		t.Fatalf("render made %d spans, want 3: %q", len(spans), spanTexts(spans))
	}
	for i, want := range []string{"hel", "lo wo", "rld"} {
		if spans[i].Text != want {
			t.Errorf("span %d is %q, want %q", i, spans[i].Text, want)
		}
	}
	if spans[0].Background.A != 0 || spans[2].Background.A != 0 {
		t.Errorf("an unselected piece is highlighted: %+v, %+v", spans[0], spans[2])
	}
	if spans[1].Background != red() {
		t.Errorf("the selected piece is %v, want %v", spans[1].Background, red())
	}
	if got := spanTexts(spans); got != "hello world" {
		t.Errorf("the spans hold %q, want the whole line", got)
	}
	for _, sp := range spans {
		if sp.Color.A != 0 {
			t.Errorf("span %q sets a colour, want the element's own", sp.Text)
		}
	}
}

// TestRenderCrossesBoldBoundary checks that a selection stepping over a style
// boundary highlights both sides, and keeps the style of each.
func TestRenderCrossesBoldBoundary(t *testing.T) {
	m := modelOf(t, "A **bold** word", 1)
	spans := Render(m, 1, 9, red())
	if len(spans) != 5 {
		t.Fatalf("render made %d spans, want 5: %q", len(spans), spanTexts(spans))
	}
	for i, want := range []string{"A", " ", "bold", " wo", "rd"} {
		if spans[i].Text != want {
			t.Errorf("span %d is %q, want %q", i, spans[i].Text, want)
		}
	}
	for _, i := range []int{1, 2, 3} {
		if spans[i].Background != red() {
			t.Errorf("span %q is not highlighted: %v", spans[i].Text, spans[i].Background)
		}
	}
	for _, i := range []int{0, 4} {
		if spans[i].Background.A != 0 {
			t.Errorf("span %q is highlighted: %v", spans[i].Text, spans[i].Background)
		}
	}
	if spans[2].Weight != StrongWeight {
		t.Errorf("the selected bold span weighs %d, want %d", spans[2].Weight, StrongWeight)
	}
	if spans[1].Weight != 0 || spans[3].Weight != 0 {
		t.Error("the selection changed the weight of the text around the bold run")
	}
}

// TestRenderKeepsUnselectedBackground checks that a code run outside the
// selection keeps its own background, and that a selected code run keeps it
// under the selection rather than losing it.
func TestRenderKeepsUnselectedBackground(t *testing.T) {
	m := modelOf(t, "say `code` now", 1)
	spans := Render(m, 0, 3, red())
	var code *ui.Span
	for i := range spans {
		if spans[i].Text == "code" {
			code = &spans[i]
		}
	}
	if code == nil {
		t.Fatalf("no code span in %q", spanTexts(spans))
	}
	if code.Background != CodeBackground {
		t.Errorf("unselected code is highlighted %v, want its own %v", code.Background, CodeBackground)
	}
	if code.Font != CodeFont || code.Radius != CodeRadius {
		t.Errorf("code lost its font or radius: %+v", *code)
	}
	if code.Background == red() {
		t.Error("unselected code took the selection colour")
	}

	old := CodeBackground
	CodeBackground = ui.RGB(0, 0, 255)
	defer func() { CodeBackground = old }()
	spans = Render(m, 4, 8, ui.RGBA(255, 0, 0, 0.5))
	for _, sp := range spans {
		if sp.Text != "code" {
			continue
		}
		// Half red over opaque blue: the red channel keeps half of the
		// selection, the blue channel half of the code's background.
		if sp.Background.A != 255 || !near(sp.Background.R, 128) || sp.Background.G != 0 || !near(sp.Background.B, 127) {
			t.Errorf("selected code is %+v, want the selection over its background", sp.Background)
		}
		return
	}
	t.Fatal("no selected code span")
}

func near(a, b uint8) bool { return a+1 >= b && a <= b+1 }

// TestRenderEmptySelectionLeavesRunsWhole checks that nothing is split, and no
// background set, when the selection is empty.
func TestRenderEmptySelectionLeavesRunsWhole(t *testing.T) {
	m := modelOf(t, "A **bold** word", 1)
	spans := Render(m, 4, 4, red())
	if len(spans) != len(m.Runs) {
		t.Fatalf("render made %d spans, want the model's %d", len(spans), len(m.Runs))
	}
	for _, sp := range spans {
		if sp.Background.A != 0 {
			t.Errorf("span %q is highlighted: %v", sp.Text, sp.Background)
		}
	}
}

// TestPaintSplitsTokenSpans checks that a selection over spans built by a
// highlighter keeps every token's colour and weight, and changes only the
// background of the pieces it covers.
func TestPaintSplitsTokenSpans(t *testing.T) {
	spans := []ui.Span{
		{Text: "alpha", Color: ui.RGB(1, 2, 3)},
		{Text: "\n", Color: ui.RGB(4, 5, 6)},
		{Text: "beta", Color: ui.RGB(7, 8, 9), Weight: 600},
	}
	got := Paint(spans, 3, 8, red()) // "ha\nbe"
	if text := spanTexts(got); text != "alpha\nbeta" {
		t.Fatalf("paint holds %q, want the whole text", text)
	}
	if len(got) != 5 {
		t.Fatalf("paint made %d spans, want 5: %q", len(got), spanTexts(got))
	}
	for i, want := range []string{"alp", "ha", "\n", "be", "ta"} {
		if got[i].Text != want {
			t.Errorf("span %d is %q, want %q", i, got[i].Text, want)
		}
	}
	for _, i := range []int{1, 2, 3} {
		if got[i].Background != red() {
			t.Errorf("span %q is not highlighted: %v", got[i].Text, got[i].Background)
		}
	}
	for _, i := range []int{0, 4} {
		if got[i].Background.A != 0 {
			t.Errorf("span %q is highlighted: %v", got[i].Text, got[i].Background)
		}
	}
	if got[0].Color != spans[0].Color || got[2].Color != spans[1].Color || got[3].Color != spans[2].Color {
		t.Error("paint changed a token's colour")
	}
	if got[3].Weight != 600 || got[4].Weight != 600 {
		t.Errorf("paint changed a token's weight: %+v, %+v", got[3], got[4])
	}
	if spans[1].Background.A != 0 {
		t.Error("paint changed its input")
	}
}

// TestPaintEmptySelectionLeavesSpansWhole checks that no selection copies the
// spans as they came.
func TestPaintEmptySelectionLeavesSpansWhole(t *testing.T) {
	spans := []ui.Span{{Text: "alpha", Color: ui.RGB(1, 2, 3)}}
	got := Paint(spans, 2, 2, red())
	if len(got) != 1 || got[0] != spans[0] {
		t.Fatalf("paint with an empty selection = %+v, want %+v", got, spans)
	}
	if len(Paint(nil, 0, 3, red())) != 0 {
		t.Fatal("paint of no spans made spans")
	}
}
