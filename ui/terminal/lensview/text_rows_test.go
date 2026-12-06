package lensview

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// footnoteFrame draws src as a Markdown view. The native view takes its blocks
// through markdownBlock, as a lens body does. The reference leaves MyGo to
// draw the footnote number, rule and spacing, and draws each definition's
// paragraph as a body-size RichText: the frame HEAD drew, where MyGo's 0.875 em
// footnote base was not applied. A table keeps the view's own cells, as HEAD
// drew it.
func footnoteFrame(t *testing.T, src string, native bool) *ui.Tester {
	t.Helper()
	theme := ui.LightTheme()
	theme.FontSize = 14
	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		c.SetTheme(theme)
		md := markdown.DefaultTheme(c.Theme())
		opts := &markdown.Options{Theme: md, WrapCode: true, ShareSelection: true}
		if native {
			text := &TextRows{Selection: sel, Owner: 1}
			opts.Block = func(c *ui.Context, d *parser.Document, i int) bool {
				return markdownBlock(c, d, i, md, text)
			}
		} else {
			opts.Block = func(c *ui.Context, d *parser.Document, i int) bool {
				switch d.Block(i).Kind {
				case parser.Table:
					renderMarkdownTable(c, d, i, md, nil)
					return true
				case parser.Paragraph:
					if !inFootnoteDefinition(d, i) {
						return false
					}
					ui.RichText(c, ui.Span{Text: strings.TrimRight(d.Lines(i), "\n")})
					return true
				}
				return false
			}
		}
		sel.Reset(1)
		ui.Column(c).FillWidth().Children(func() { markdown.View(c, src, opts) })
		sel.Commit()
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()
	return tester
}

// inFootnoteDefinition reports whether block i is inside a footnote definition.
func inFootnoteDefinition(d *parser.Document, i int) bool {
	for p := d.Block(i).Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.FootnoteDefinition {
			return true
		}
	}
	return false
}

// A footnote definition's paragraph is a native text row at the body size
// HEAD used, not MyGo's 0.875 em footnote base: the frame matches the
// reference exactly, both for a definition alone and beside a heading, list,
// table and quote.
func TestNativeFootnoteDefinitionMatchesHeadFrame(t *testing.T) {
	for _, src := range []string{
		"see note[^1] here\n\n[^1]: the note text",
		"see note[^1] here\n\n[^1]: note",
		"# heading\n\n- item\n\n| a | b |\n| - | - |\n| c | d |\n\n> quoted\n\nsee note[^1] here\n\n[^1]: the note text",
	} {
		sameFrame(t, footnoteFrame(t, src, true), footnoteFrame(t, src, false), src)
	}
}

// sameFrame fails when the two frames differ, naming the first pixel that
// does.
func sameFrame(t *testing.T, got, want *ui.Tester, what string) {
	t.Helper()
	a, b := got.Image(), want.Image()
	if a.Bounds() != b.Bounds() {
		t.Fatalf("%s: frame bounds %v, want %v", what, a.Bounds(), b.Bounds())
	}
	if bytes.Equal(a.Pix, b.Pix) {
		return
	}
	diff := 0
	for i := 0; i < len(a.Pix); i += 4 {
		if !bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
			if diff == 0 {
				x := (i / 4) % a.Bounds().Dx()
				y := (i / 4) / a.Bounds().Dx()
				t.Logf("%s: first differing pixel (%d,%d): got %v, want %v",
					what, x, y, a.Pix[i:i+4], b.Pix[i:i+4])
			}
			diff++
		}
	}
	t.Fatalf("%s: %d pixels differ from the body-size frame", what, diff)
}
