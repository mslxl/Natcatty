package seltext

import "github.com/egoist/mygo/ui"

const (
	// CodeFont is the family of code runs.
	CodeFont = "monospace"
	// CodeRadius rounds the background of a code run, as the Markdown view
	// draws an inline code span.
	CodeRadius = 3
)

// CodeBackground is the background of code runs: a neutral tint that shows on
// light and dark backgrounds alike. A selected piece keeps it under the
// selection, which Render composites over it. A view that themes code sets it
// before it renders.
var CodeBackground = ui.RGBA(127, 127, 127, 0.16)

// Render returns spans for ui.RichText, split at rendered runes from and to.
// Each piece inside the selection takes the selection colour composited over
// its own background; nothing outside it changes. from and to may come in
// either order and are clamped to the model's runes; an empty selection leaves
// the runs whole.
func Render(m *Model, from, to int, sel ui.Color) []ui.Span {
	if m == nil {
		return nil
	}
	spans := make([]ui.Span, 0, len(m.Runs))
	for _, run := range m.Runs {
		sp := ui.Span{Text: string(m.Runes[run.From:run.To]), Weight: run.Weight, Italic: run.Italic}
		if run.Code {
			sp.Font = CodeFont
			sp.Background = CodeBackground
			sp.Radius = CodeRadius
		}
		spans = append(spans, sp)
	}
	return Paint(spans, from, to, sel)
}

// Paint returns spans split at rendered runes from and to, with the pieces
// inside the selection carrying the selection colour composited over their own
// background. It is Render for spans that do not come from a model's runs, as
// a code block's token-coloured spans are. from and to may come in either
// order and are clamped to the spans' runes; an empty selection leaves the
// spans whole.
func Paint(spans []ui.Span, from, to int, sel ui.Color) []ui.Span {
	total := 0
	for _, sp := range spans {
		total += len([]rune(sp.Text))
	}
	from = max(0, min(from, total))
	to = max(0, min(to, total))
	if from > to {
		from, to = to, from
	}
	if from == to {
		return spans
	}
	out := make([]ui.Span, 0, len(spans)+2)
	at := 0
	for _, sp := range spans {
		runes := []rune(sp.Text)
		n := len(runes)
		a := max(0, from-at)
		b := min(n, to-at)
		if a >= b {
			out = append(out, sp)
			at += n
			continue
		}
		if a > 0 {
			out = append(out, withText(sp, string(runes[:a])))
		}
		selected := withText(sp, string(runes[a:b]))
		selected.Background = over(sel, sp.Background)
		out = append(out, selected)
		if b < n {
			out = append(out, withText(sp, string(runes[b:])))
		}
		at += n
	}
	return out
}

// withText returns sp with its text replaced.
func withText(sp ui.Span, text string) ui.Span {
	sp.Text = text
	return sp
}

// over returns top composited over base, both with straight alpha.
func over(top, base ui.Color) ui.Color {
	if top.A == 0 {
		return base
	}
	if base.A == 0 {
		return top
	}
	ta := float32(top.A) / 255
	ba := float32(base.A) / 255
	oa := ta + ba*(1-ta)
	mix := func(t, b uint8) uint8 {
		return uint8((float32(t)*ta+float32(b)*ba*(1-ta))/oa + 0.5)
	}
	return ui.Color{
		R: mix(top.R, base.R),
		G: mix(top.G, base.G),
		B: mix(top.B, base.B),
		A: uint8(oa*255 + 0.5),
	}
}
