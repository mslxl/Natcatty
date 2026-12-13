package lensview

import (
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/ui/terminal/surface"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// nativeLens draws n as a lens view whose own text nodes are rows of one
// transcript selection, as a block's native view does. The terminal font is
// pinned so the column budgets and the text are measured in the same face.
func nativeLens(t *testing.T, theme *ui.Theme, n lens.Node) (*ui.Tester, *transcript.Selection) {
	t.Helper()
	return nativeLensAt(t, theme, n, 600, 400)
}

func nativeLensAt(t *testing.T, theme *ui.Theme, n lens.Node, w, h int) (*ui.Tester, *transcript.Selection) {
	t.Helper()
	surface.SetTerminalFont("monospace", 14, nil)
	t.Cleanup(func() { surface.SetTerminalFont("", 0, nil) })
	if theme == nil {
		theme = ui.LightTheme()
		theme.FontSize = 14
	}
	sel := &transcript.Selection{}
	render := func(c *ui.Context) {
		c.SetTheme(theme)
		sel.Reset(1)
		rows := &TextRows{Selection: sel, Owner: 1, Color: theme.Selection}
		ui.Column(c).FillWidth().Children(func() {
			RenderIntoMenuText(c, n, "lens-native-test", nil, nil, rows)
		})
		sel.Commit()
	}
	tester := ui.NewTester(render, w, h)
	tester.Frame()
	tester.Frame()
	return tester, sel
}

// plainLens draws n with no selection sink, so every text node takes the
// view's plain path: the frame proves a native text row neither moves nor
// restyles what the view draws around it. The widgets the native path stands
// in for (a badge's pill, a tree's items) are compared with MyGo's own in the
// reference tests below.
func plainLens(t *testing.T, n lens.Node) *ui.Tester {
	t.Helper()
	return plainLensAt(t, n, 600, 400)
}

func plainLensAt(t *testing.T, n lens.Node, w, h int) *ui.Tester {
	t.Helper()
	surface.SetTerminalFont("monospace", 14, nil)
	t.Cleanup(func() { surface.SetTerminalFont("", 0, nil) })
	theme := ui.LightTheme()
	theme.FontSize = 14
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme)
		ui.Column(c).FillWidth().Children(func() {
			RenderIntoMenu(c, n, "lens-native-test", nil, nil)
		})
	}, w, h)
	tester.Frame()
	tester.Frame()
	return tester
}

// lensFont is the font a text node is drawn in: the projection's family at the
// size and weight the node overrides.
func lensFont(size float32, weight int) ui.Font {
	family, _ := surface.TerminalFont()
	if family == "" {
		family = "monospace"
	}
	return ui.Font{Family: family, Size: size, Weight: weight}
}

// shownText is a run of text drawn in the frame, shaped as its element is.
type shownText struct {
	box    ui.Rect
	text   string
	layout *ui.TextLayout
}

// textOf finds text in the frame and shapes it in font at its box.
func textOf(t *testing.T, tester *ui.Tester, text string, font ui.Font) *shownText {
	t.Helper()
	box, ok := tester.Find(text)
	if !ok {
		t.Fatalf("%q is not drawn: %q", text, tester.Texts())
	}
	layout := ui.ShapeRichText([]ui.Span{{Text: text}}, font, box.W)
	return &shownText{box: box, text: text, layout: layout}
}

// at is the window point at the centre of the rune at index i.
func (p *shownText) at(i int) (float32, float32) {
	runes := []rune(p.text)
	u := 0
	for _, r := range runes[:i] {
		u += utf16.RuneLen(r)
	}
	c0 := p.layout.Caret(u)
	c1 := p.layout.Caret(u + utf16.RuneLen(runes[i]))
	return p.box.X + (c0.X+c1.X)/2, p.box.Y + c0.Y + c0.H/2
}

// drag selects from rune from to rune to with the transcript's pointer
// handling, as the Pane feeds it.
func drag(sel *transcript.Selection, p *shownText, from, to int) {
	x0, y0 := p.at(from)
	x1, y1 := p.at(to)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x0, y0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x1, y1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x1, y1)
}

// A lens view's own text selects by rune: a drag over a card's body, a list
// row, a tree row, a key-value pair or a table cell copies the runes it drew.
func TestNativeLensTextDragCopiesShownText(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	tests := []struct {
		name string
		node lens.Node
		text string
		from int
		to   int
		want string
	}{
		{
			name: "card body",
			node: lens.Card{Head: []lens.Span{{Text: "Build"}}, Children: []lens.Node{
				lens.Text{Spans: []lens.Span{{Text: "alpha beta gamma"}}},
			}},
			text: "alpha beta gamma", from: 6, to: 9, want: "beta",
		},
		{
			name: "list row",
			node: lens.List{Items: []lens.Item{{Label: []lens.Span{{Text: "alpha beta"}}}}},
			text: "alpha beta", from: 6, to: 9, want: "beta",
		},
		{
			name: "tree row",
			node: lens.Tree{Nodes: []lens.TreeNode{{Label: []lens.Span{{Text: "alpha beta"}}}}},
			text: "alpha beta", from: 0, to: 4, want: "alpha",
		},
		{
			name: "kv key",
			node: lens.KV{Items: [][2][]lens.Span{{{{Text: "name"}}, {{Text: "natcatty"}}}}},
			text: "name", from: 1, to: 2, want: "am",
		},
		{
			name: "kv value",
			node: lens.KV{Items: [][2][]lens.Span{{{{Text: "name"}}, {{Text: "natcatty"}}}}},
			text: "natcatty", from: 3, to: 5, want: "cat",
		},
		{
			name: "table cell",
			node: lens.Table{
				Cols: []lens.Col{{ID: "a", Head: "name"}},
				Rows: [][]lens.Cell{{{Spans: []lens.Span{{Text: "alpha"}}}}},
			},
			text: "alpha", from: 1, to: 3, want: "lph",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tester, sel := nativeLens(t, theme, tc.node)
			font := lensFont(14, 0)
			p := textOf(t, tester, tc.text, font)
			drag(sel, p, tc.from, tc.to)
			if got := sel.Text(); got != tc.want {
				t.Fatalf("drag over %q copied %q, want %q", p.text, got, tc.want)
			}
		})
	}
}

// A badge is chrome: its label never becomes a row of the selection, so a
// drag over one copies nothing, as over a button or an icon.
func TestNativeLensBadgeLabelTakesNoPartInSelection(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	tester, sel := nativeLens(t, theme, lens.Badge{Text: "passed", Tone: "success"})
	box, ok := tester.Find("passed")
	if !ok {
		t.Fatalf("the badge's label is not drawn: %q", tester.Texts())
	}
	// Drive the pane's one selection the way a pointer does: if the label
	// were a text row, this drag would copy it.
	y := box.Y + box.H/2
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, box.X+1, y)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, box.X+box.W/2, y)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, box.X+box.W/2, y)
	if got := sel.Text(); got != "" {
		t.Fatalf("a drag over the badge copied %q, want nothing", got)
	}
}

// Adjacent text nodes are one document: a drag that starts on one row and ends
// on the next copies both, in the order they are drawn.
func TestNativeLensTextDragCrossesRows(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	tester, sel := nativeLens(t, theme, lens.List{Items: []lens.Item{
		{Label: []lens.Span{{Text: "alpha one"}}},
		{Label: []lens.Span{{Text: "beta two"}}},
	}})
	first := textOf(t, tester, "alpha one", lensFont(14, 0))
	second := textOf(t, tester, "beta two", lensFont(14, 0))
	x0, y0 := first.at(0)
	x1, y1 := second.at(len([]rune(second.text)) - 1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x0, y0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x1, y1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x1, y1)
	if got, want := sel.Text(), "alpha one\nbeta two"; got != want {
		t.Fatalf("a drag across two rows copied %q, want %q", got, want)
	}
}

// A button and an icon are not text nodes: a drag that covers the card they sit
// in never copies their labels or glyphs.
func TestNativeLensTextSkipsButtonsAndIcons(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	tester, sel := nativeLens(t, theme, lens.Card{
		Head: []lens.Span{{Text: "Build"}},
		Children: []lens.Node{
			lens.Text{Spans: []lens.Span{{Text: "card body"}}},
			lens.Button{Text: "Run it"},
			lens.List{Items: []lens.Item{{Icon: "package", Label: []lens.Span{{Text: "list label"}}}}},
		},
	})
	body := textOf(t, tester, "card body", lensFont(14, 0))
	label := textOf(t, tester, "list label", lensFont(14, 0))
	icon, ok := tester.Find("▣")
	if !ok {
		t.Fatalf("the icon glyph is not drawn: %q", tester.Texts())
	}
	// Drag from the icon's box, left of the label, down to the label's end: the
	// press lands on the label's first rune, and the icon stays out of the copy.
	x0, y0 := icon.X+icon.W/2, label.box.Y+label.box.H/2
	x1, y1 := label.at(len([]rune(label.text)) - 1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x0, y0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x1, y1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x1, y1)
	if got := sel.Text(); got != "list label" {
		t.Fatalf("a drag from the icon into the label copied %q, want %q", got, "list label")
	}

	// A drag across the whole card takes its text nodes and not the button's label.
	x0, y0 = body.at(0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x0, y0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x1, y1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x1, y1)
	got := sel.Text()
	if strings.Contains(got, "Run it") || strings.Contains(got, "▣") {
		t.Fatalf("the selection took a button or icon: %q", got)
	}
	if !strings.Contains(got, "card body") || !strings.Contains(got, "list label") {
		t.Fatalf("the selection lost the card's text: %q", got)
	}
}

// A key the view cuts short is a row of the runes it shows: Copy returns the
// truncated text, ellipsis included, and never the hidden tail.
func TestNativeLensTextTruncatedCopy(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	full := "key-" + strings.Repeat("x", 80)
	tester, sel := nativeLens(t, theme, lens.KV{Items: [][2][]lens.Span{{
		{{Text: full}}, {{Text: "value"}},
	}}})
	shown := ""
	for _, s := range tester.Texts() {
		if strings.HasPrefix(full, strings.TrimSuffix(s, "…")) && strings.HasSuffix(s, "…") {
			shown = s
		}
	}
	if shown == "" || len(shown) >= len(full) {
		t.Fatalf("the long key was not cut short: %q", tester.Texts())
	}
	p := textOf(t, tester, shown, lensFont(14, 0))
	drag(sel, p, 0, len([]rune(shown))-1)
	if got := sel.Text(); got != shown {
		t.Fatalf("a drag over the cut key copied %q, want the shown text %q", got, shown)
	}
	if got := sel.Text(); got == full {
		t.Fatalf("the selection copied the hidden tail: %q", got)
	}
}

// Each cell of a lens table is its own row: a drag in one cell copies that
// cell, and a drag between two cells copies each one's own text in order.
func TestNativeLensTableKeepsCellsApart(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	node := lens.Table{
		Cols: []lens.Col{{ID: "a", Head: "one"}, {ID: "b", Head: "two"}},
		Rows: [][]lens.Cell{{
			{Spans: []lens.Span{{Text: "alpha"}}},
			{Spans: []lens.Span{{Text: "beta"}}},
		}},
	}
	tester, sel := nativeLens(t, theme, node)
	alpha := textOf(t, tester, "alpha", lensFont(14, 0))
	beta := textOf(t, tester, "beta", lensFont(14, 0))

	drag(sel, alpha, 1, 3)
	if got, want := sel.Text(), "lph"; got != want {
		t.Fatalf("a drag inside one cell copied %q, want %q", got, want)
	}

	x0, y0 := alpha.at(0)
	x1, y1 := beta.at(len([]rune(beta.text)) - 1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerDown}, x0, y0)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerMove}, x1, y1)
	sel.Pointer(ui.InputEvent{Kind: ui.InputPointerUp}, x1, y1)
	if got, want := sel.Text(), "alpha\nbeta"; got != want {
		t.Fatalf("a drag from one cell into its neighbour copied %q, want %q", got, want)
	}
}

// A native text node paints its selection as span backgrounds, before the
// glyphs: with an opaque red selection the page behind the text turns red while
// the glyph cores keep their ink.
func TestNativeLensTextSelectionPaintsBehindGlyphs(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = 14
	th.Selection = ui.RGBA(255, 0, 0, 1)
	tester, sel := nativeLens(t, th, lens.Card{
		Head:     []lens.Span{{Text: "Build"}},
		Children: []lens.Node{lens.Text{Spans: []lens.Span{{Text: "alpha beta gamma"}}}},
	})
	p := textOf(t, tester, "alpha beta gamma", lensFont(14, 0))
	before := tester.Image()
	drag(sel, p, 6, 9)
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("the drag copied %q, want %q", got, want)
	}
	tester.Frame()
	after := tester.Image()

	runes := []rune(p.text)
	u := func(i int) int {
		n := 0
		for _, r := range runes[:i] {
			n += utf16.RuneLen(r)
		}
		return n
	}
	line := p.layout.Lines()[0]
	x0 := p.box.X + p.layout.Caret(u(6)).X
	x1 := p.box.X + p.layout.Caret(u(10)).X
	y0 := p.box.Y + line.Rect.Y
	y1 := y0 + line.Rect.H

	// The page below the glyphs (the line's bottom pixel) is the selection.
	bgx, bgy := int(x0+(x1-x0)/2), int(y1-1)
	r0, g0, b0, _ := before.At(bgx, bgy).RGBA()
	if r0>>8 < 240 || g0>>8 < 240 || b0>>8 < 240 {
		t.Fatalf("the pixel below the glyphs was not the page: %d %d %d", r0>>8, g0>>8, b0>>8)
	}
	r1, g1, b1, _ := after.At(bgx, bgy).RGBA()
	if r1>>8 < 240 || g1>>8 > 15 || b1>>8 > 15 {
		t.Fatalf("the selected background is RGB(%d,%d,%d), want opaque red", r1>>8, g1>>8, b1>>8)
	}

	cores := 0
	for y := int(y0); y < int(y1); y++ {
		for x := int(x0); x < int(x1); x++ {
			br, bg, bb, _ := before.At(x, y).RGBA()
			// A glyph's opaque core, the body text's near-black ink; the
			// antialiased edges blend with the background on purpose.
			if br>>8 > 28 || bg>>8 > 28 || bb>>8 > 28 {
				continue
			}
			cores++
			ar, ag, ab, _ := after.At(x, y).RGBA()
			if diff8(br>>8, ar>>8) > 8 || diff8(bg>>8, ag>>8) > 8 || diff8(bb>>8, ab>>8) > 8 {
				t.Fatalf("glyph pixel (%d,%d) changed from RGB(%d,%d,%d) to RGB(%d,%d,%d): the selection covers the glyphs",
					x, y, br>>8, bg>>8, bb>>8, ar>>8, ag>>8, ab>>8)
			}
		}
	}
	if cores == 0 {
		t.Fatal("no glyph core inside the selection to compare")
	}
}

// A native text node draws the frame it drew before it was native: the same
// glyphs, the same truncation. Only the selection is new.
func TestNativeLensTextMatchesThePlainFrame(t *testing.T) {
	theme := ui.LightTheme()
	theme.FontSize = 14
	nodes := map[string]lens.Node{
		"card": lens.Card{
			Head: []lens.Span{{Text: "Build"}},
			Meta: []lens.Span{{Text: "3 steps"}},
			Children: []lens.Node{lens.Text{Spans: []lens.Span{
				{Text: "card body text", Style: "strong"}, {Text: " and code", Style: "code"},
			}}},
		},
		"list": lens.List{Items: []lens.Item{
			{Label: []lens.Span{{Text: "alpha"}}, Detail: []lens.Span{{Text: "detail"}}, Value: []lens.Span{{Text: "42"}}},
			{Label: []lens.Span{{Text: "beta"}}},
		}},
		"tree": lens.Tree{Nodes: []lens.TreeNode{
			{Label: []lens.Span{{Text: "src"}}, Icon: "directory", Open: true, Children: []lens.TreeNode{
				{Label: []lens.Span{{Text: "main.go"}}, Icon: "file"},
				{Label: []lens.Span{{Text: "a very long file name that is cut somewhere.go"}}, Icon: "file"},
				{Label: []lens.Span{{Text: "deep"}}, Open: true, Children: []lens.TreeNode{
					{Label: []lens.Span{{Text: "inner.go"}}, Icon: "failed"},
				}},
			}},
			{Label: []lens.Span{{Text: "go.mod"}}},
		}},
		"kv": lens.KV{Items: [][2][]lens.Span{
			{{{Text: "name"}}, {{Text: "natcatty"}}},
			{{{Text: "a very long key name that will not fit its column at all"}}, {{Text: "value"}}},
		}},
		"badge": lens.Badge{Text: "passed", Tone: "success"},
		"section": lens.Section{
			Head:     []lens.Span{{Text: "ANSWER"}},
			Children: []lens.Node{lens.Text{Spans: []lens.Span{{Text: "section body"}}}},
		},
		"meter":    lens.Meter{Value: 0.42, Label: []lens.Span{{Text: "42%"}}},
		"progress": lens.Progress{Known: true, Value: 0.4, Label: []lens.Span{{Text: "building"}}},
		"overflow": lens.Overflow{Hidden: 12},
		"summary":  lens.TestSummary{Passed: 3, Failed: 1, Skipped: 2, Took: "1.2s"},
		"diagnostic": lens.Diagnostic{
			Severity: "warning", Code: "W042", Path: "src/a.go", Line: 12, Col: 3,
			Message:     "a diagnostic message that is long enough to wrap in a narrow view",
			Notes:       []string{"note one", "note two"},
			Suggestions: []lens.Suggestion{{Message: "rename it", Code: "x := 1", FirstLine: 1}},
		},
		"el": lens.El{Tag: "span", Text: "element text"},
		"table": lens.Table{
			Cols: []lens.Col{{ID: "a", Head: "name"}, {ID: "b", Head: "size"}},
			Rows: [][]lens.Cell{
				{{Spans: []lens.Span{{Text: "alpha.go"}}}, {Spans: []lens.Span{{Text: "12"}}}},
				{{Spans: []lens.Span{{Text: "beta.go"}}}, {Spans: []lens.Span{{Text: "345"}}}},
			},
		},
		"table marks": lens.Table{
			Cols: []lens.Col{{ID: "a", Head: "state"}, {ID: "b", Head: "path"}},
			Rows: [][]lens.Cell{
				{
					{Text: &lens.TextCell{Text: []lens.Span{{Text: "failed"}}, Icon: "failed", Tone: "error"}},
					{Text: &lens.TextCell{Text: []lens.Span{{Text: "a/very/long/path/that/runs/out/of/room.go"}}}},
				},
				{{Text: &lens.TextCell{Text: []lens.Span{{Text: "ok"}}, Dot: "success"}}, {Spans: []lens.Span{{Text: "b.go"}}}},
			},
		},
	}
	for name, node := range nodes {
		t.Run(name, func(t *testing.T) {
			native, _ := nativeLens(t, theme, node)
			plain := plainLens(t, node)
			sameFrame(t, native, plain, name)
		})
		t.Run(name+" narrow", func(t *testing.T) {
			native, _ := nativeLensAt(t, theme, node, 300, 400)
			plain := plainLensAt(t, node, 300, 400)
			sameFrame(t, native, plain, name)
		})
	}
}

// referenceLens draws whatever build makes for the projection's body, in the
// wrapper renderProjection builds: the terminal's font, and a container that
// takes no selection of its own.
func referenceLens(t *testing.T, theme *ui.Theme, build func(c *ui.Context)) *ui.Tester {
	t.Helper()
	surface.SetTerminalFont("monospace", 14, nil)
	t.Cleanup(func() { surface.SetTerminalFont("", 0, nil) })
	if theme == nil {
		theme = ui.LightTheme()
		theme.FontSize = 14
	}
	family, size := surface.TerminalFont()
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme)
		ui.Column(c).FillWidth().Children(func() {
			ui.Column(c).Unselectable().Font(family).FontSize(size).Children(func() { build(c) })
		})
	}, 600, 400)
	tester.Frame()
	tester.Frame()
	return tester
}

// A badge's pill is MyGo's badge with a native label: the frame is the one
// ui.Badge drew, so only the selection is new.
func TestNativeLensBadgeMatchesMyGoBadge(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = 14
	for _, tone := range []string{"", "success", "error"} {
		t.Run(tone, func(t *testing.T) {
			native, _ := nativeLens(t, th, lens.Badge{Text: "passed", Tone: tone})
			ref := referenceLens(t, th, func(c *ui.Context) {
				s := styleFor(c)
				fg, bg, ring := s.T2, s.ChipBG, s.L2
				if col, ok := toneColor(c, tone); ok {
					fg, bg, ring = col, withAlpha(col, 0.10), withAlpha(col, 0.22)
				}
				ui.Row(c).Children(func() {
					ui.Badge(c, "passed").MinHeight(18).Padding(0, 7).Radius(999).
						FontSize(s.SmallSize).FontWeight(500).
						TextColor(fg).Background(bg).InsetShadow(0, 0, 1, 0, ring)
				})
			})
			sameFrame(t, native, ref, tone)
		})
	}
}

// A test summary's pills are MyGo's tone badges with native labels; the frame
// is the one ui.Badge drew for each count.
func TestNativeLensToneBadgeMatchesMyGoBadge(t *testing.T) {
	th := ui.LightTheme()
	th.FontSize = 14
	native, _ := nativeLens(t, th, lens.TestSummary{Passed: 3, Failed: 1, Skipped: 2})
	ref := referenceLens(t, th, func(c *ui.Context) {
		s := styleFor(c)
		badge := func(label string, tone ui.Color) {
			ui.Badge(c, label).MinHeight(18).Padding(0, 7).Radius(999).FontSize(11).
				TextColor(tone).Background(withAlpha(tone, 0.10)).
				InsetShadow(0, 0, 1, 0, withAlpha(tone, 0.22))
		}
		ui.Row(c).Gap(8).Children(func() {
			badge("✓ 3", s.Success)
			badge("✗ 1", s.Danger)
			badge("⋯ 2", s.T3)
		})
	})
	sameFrame(t, native, ref, "test summary")
}

// A tree's rows are MyGo's tree items with native labels: the disclosure
// arrow, the indent, a node's icon glyph, the hover tint and the tree's key
// handling are the widget's own, so the frame is the one ui.TreeItem drew.
func TestNativeLensTreeMatchesMyGoTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		// sameFrame compares pixels exactly; Windows renders ClearType
		// subpixel fringes that neither frame can be normalized to.
		t.Skip("frame comparison is exact and Windows antialiasing differs")
	}
	th := ui.LightTheme()
	th.FontSize = 14
	tree := lens.Tree{Nodes: []lens.TreeNode{
		{Label: []lens.Span{{Text: "src"}}, Icon: "directory", Open: true, Children: []lens.TreeNode{
			{Label: []lens.Span{{Text: "main.go"}}, Icon: "file"},
			{Label: []lens.Span{{Text: "a very long file name that is cut somewhere.go"}}, Icon: "file"},
			{Label: []lens.Span{{Text: "results"}}, Open: true, Children: []lens.TreeNode{
				{Label: []lens.Span{{Text: "inner.go"}}, Icon: "failed"},
				{Label: []lens.Span{{Text: "slow.go"}}, Icon: "warning"},
				{Label: []lens.Span{{Text: "pass.go"}}, Icon: "success"},
			}},
		}},
		{Label: []lens.Span{{Text: "go.mod"}}},
	}}
	native, _ := nativeLens(t, th, tree)
	ref := referenceLens(t, th, func(c *ui.Context) {
		var build func(nodes []lens.TreeNode)
		build = func(nodes []lens.TreeNode) {
			for i := range nodes {
				nd := nodes[i]
				open := nd.Open
				var kids func()
				if len(nd.Children) > 0 {
					kids = func() { build(nd.Children) }
				}
				label := plain(nd.Label)
				if g, _ := iconGlyph(nd.Icon); g != "" {
					label = g + " " + label
				}
				ui.TreeItem(c, label, &open, kids)
			}
		}
		ui.Tree(c, func() { build(tree.Nodes) })
	})
	sameFrame(t, native, ref, "tree")
}

// diff8 is the distance between two 8-bit channel values.
func diff8(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}
