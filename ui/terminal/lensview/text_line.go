package lensview

import (
	"unicode"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"
)

// fitLine cuts spans to the room one line has, ending them with the ellipsis
// MyGo appends when SingleLine or MaxLines cuts text. The element a native text
// row draws shows exactly the runes the row's model holds, so Copy reads what
// the view shows; the cut is only needed where the view draws a node on one
// line (a table cell, a key of a key-value pair, a tree row).
//
// It follows the text system's own cut: as many graphemes as fit beside the
// ellipsis, trailing spaces dropped, and the ellipsis in the style of the text
// it ends. Width zero, or a run that already fits, is returned whole.
func fitLine(c *ui.Context, spans []ui.Span, font ui.Font, dir ui.Direction, width float32) []ui.Span {
	if width <= 0 || len(spans) == 0 {
		return spans
	}
	runes := []rune(spanText(spans))
	if len(runes) == 0 {
		return spans
	}
	// One line ends at the first line break: the rest is not drawn, and the
	// ellipsis stands where the view stops.
	limit, more := len(runes), false
	for i, r := range runes {
		if r == '\n' {
			limit, more = i, true
			break
		}
	}
	line := runes[:limit]
	paragraph := cutRunes(spans, limit)
	// The UTF-16 offset of each rune, the index a TextLayout takes.
	unitsAt := make([]int, limit+1)
	for i, r := range line {
		unitsAt[i+1] = unitsAt[i] + utf16.RuneLen(r)
	}
	layout := ui.ShapeRichTextWith(paragraph, font, ui.TextShape{Direction: dir})
	// Spaces ending the line take no room, as the element drops them.
	visible := trimTrailingSpace(line, limit)
	if !more && layout.Caret(unitsAt[visible]).X <= width+0.01 {
		return spans
	}
	mark := glyphWidth(c, font, "…")
	keep := 0
	for keep < limit {
		next := layout.NextBoundary(unitsAt[keep])
		k := keep
		for k < limit && unitsAt[k] < next {
			k++
		}
		if k <= keep || layout.Caret(unitsAt[k]).X+mark > width {
			break
		}
		keep = k
	}
	keep = trimTrailingSpace(line, keep)
	// The element wraps at its own width, measured a hair differently from a
	// caret position: drop graphemes until the run is one line for sure.
	for {
		out := append(cutRunes(paragraph, keep), ellipsisSpan(paragraph, keep))
		if keep == 0 || fitsLine(ui.ShapeRichTextWith(out, font, ui.TextShape{Width: width, Direction: dir}), width) {
			return out
		}
		keep = trimTrailingSpace(line, keep-1)
	}
}

// ellipsisSpan is the ellipsis a cut run ends with: the style of the rune it
// follows, or the element's own when nothing is kept.
func ellipsisSpan(spans []ui.Span, keep int) ui.Span {
	kept := cutRunes(spans, keep)
	var ell ui.Span
	if n := len(kept); n > 0 {
		ell = kept[n-1]
	}
	ell.Text = "…"
	return ell
}

// trimTrailingSpace drops the spaces before keep, as the text system does
// before it puts the ellipsis on the cut.
func trimTrailingSpace(runes []rune, keep int) int {
	for keep > 0 && unicode.IsSpace(runes[keep-1]) {
		keep--
	}
	return keep
}

// fitsLine reports whether a shaped text stays on one line within width.
func fitsLine(l *ui.TextLayout, width float32) bool {
	if l == nil {
		return true
	}
	if w, _ := l.Size(); w > width+0.01 {
		return false
	}
	return len(l.Lines()) <= 1
}

// cutRunes cuts spans to their first n runes.
func cutRunes(spans []ui.Span, n int) []ui.Span {
	if n < 0 {
		n = 0
	}
	out := make([]ui.Span, 0, len(spans))
	left := n
	for _, sp := range spans {
		if left <= 0 {
			break
		}
		r := []rune(sp.Text)
		if len(r) <= left {
			out = append(out, sp)
			left -= len(r)
			continue
		}
		sp.Text = string(r[:left])
		out = append(out, sp)
		left = 0
	}
	return out
}

// glyphWidth measures s in font.
func glyphWidth(c *ui.Context, font ui.Font, s string) float32 {
	w, _ := c.MeasureText(0, ui.Span{
		Text: s, Font: font.Family, Size: font.Size, Weight: font.Weight,
		Italic: font.Italic, Features: font.Features,
	})
	return w
}

// textAdvance is the room s takes on a line, the spaces it ends with included.
// A measurement drops those, as the text system drops them at a line's end, so
// s is measured with a letter beside it and the letter's own width is taken
// away.
func textAdvance(c *ui.Context, font ui.Font, s string) float32 {
	return glyphWidth(c, font, s+"x") - glyphWidth(c, font, "x")
}
