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
	from = max(0, min(from, len(m.Runes)))
	to = max(0, min(to, len(m.Runes)))
	if from > to {
		from, to = to, from
	}
	var spans []ui.Span
	for _, run := range m.Runs {
		for a := run.From; a < run.To; {
			b := run.To
			if from < to {
				if from > a && from < b {
					b = from
				}
				if to > a && to < b {
					b = to
				}
			}
			sp := ui.Span{Text: string(m.Runes[a:b]), Weight: run.Weight, Italic: run.Italic}
			if run.Code {
				sp.Font = CodeFont
				sp.Background = CodeBackground
				sp.Radius = CodeRadius
			}
			if from < to && a >= from && b <= to {
				sp.Background = over(sel, sp.Background)
			}
			spans = append(spans, sp)
			a = b
		}
	}
	return spans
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
