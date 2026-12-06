package lensview

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A cut run is what the text system itself draws for a single line: the same
// graphemes, the same ellipsis. The native path must show exactly the runes its
// model holds, or Copy would read text the view hides.
func TestFitLineMatchesSingleLine(t *testing.T) {
	const family = "monospace"
	const size = 14
	font := ui.Font{Family: family, Size: size}
	th := ui.LightTheme()
	for _, tc := range []struct {
		name  string
		text  string
		width float32
	}{
		{"fits", "alpha beta gamma delta", 2000},
		{"words", "alpha beta gamma delta", 120},
		{"words narrow", "alpha beta gamma delta", 60},
		{"trailing spaces", "alpha   ", 60},
		{"fractional", strings.Repeat("word ", 30), 99.5},
		{"one glyph over", strings.Repeat("x", 80), 101},
		{"newline", "one\ntwo", 200},
		{"empty", "", 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var spans []ui.Span
			if tc.text != "" {
				spans = []ui.Span{{Text: tc.text}}
			}
			native := ui.NewTester(func(c *ui.Context) {
				c.SetTheme(th)
				ui.Column(c).Padding(10).Children(func() {
					ui.Box(c).Width(tc.width).ClipX().Children(func() {
						cut := fitLine(c, spans, font, ui.LeftToRight, tc.width)
						ui.RichText(c, cut...).Font(family).FontSize(size).SingleLine().Ellipsis("…")
					})
				})
			}, 400, 120)
			ref := ui.NewTester(func(c *ui.Context) {
				c.SetTheme(th)
				ui.Column(c).Padding(10).Children(func() {
					ui.Box(c).Width(tc.width).ClipX().Children(func() {
						ui.RichText(c, spans...).Font(family).FontSize(size).SingleLine().Ellipsis("…")
					})
				})
			}, 400, 120)
			native.Frame()
			ref.Frame()
			a, b := native.Image(), ref.Image()
			if bytes.Equal(a.Pix, b.Pix) {
				return
			}
			diff := 0
			for i := 0; i < len(a.Pix); i += 4 {
				if bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
					continue
				}
				if diff == 0 {
					x, y := (i/4)%a.Bounds().Dx(), (i/4)/a.Bounds().Dx()
					t.Logf("first differing pixel (%d,%d): %v vs %v", x, y, a.Pix[i:i+4], b.Pix[i:i+4])
				}
				diff++
			}
			t.Fatalf("%d pixels differ from the single-line frame", diff)
		})
	}
}
