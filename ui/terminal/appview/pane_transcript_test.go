package appview

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// copyMods is the chord the Pane takes Copy on: Command on macOS, and
// Control+Shift elsewhere so Control+C stays the program's interrupt.
func transcriptCopyMods() ui.Modifiers {
	if runtime.GOOS == "darwin" {
		return ui.Cmd
	}
	return ui.Cmd | ui.Shift
}

// The transcript is one selection over every finished command: a drag that
// starts on one command's prompt and ends in the next command's output takes
// both, and the Copy chord reads the canonical rows. The live screen's own
// selection is replaced, as a press elsewhere starts a new selection.
func TestTranscriptSelectionCrossesCommandsAndCopies(t *testing.T) {
	conn := newNopConn()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer func() { _ = term.Close() }()
	term.Resize(40, 6)
	term.Feed([]byte("PS> "))

	store := model.NewStore(nil)
	for _, out := range []string{"\nalpha1\nalpha2\n", "\nbeta1\n"} {
		store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
	}
	prompts := func(id int) [][]ui.Span {
		return [][]ui.Span{{{Text: []string{"$ alpha", "$ beta"}[id], Color: ui.RGBA(255, 255, 255, 1)}}}
	}

	var scroll ui.ScrollState
	var follow Follow
	var live Selection
	var sel transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{
				Key:        "transcript-selection",
				Focus:      true,
				Selection:  &live,
				Transcript: &sel,
				PromptRows: prompts,
			}, func(string) {})
	}, 900, 500)
	tester.Frame()
	tester.Frame()

	first, ok := tester.Find("$ alpha")
	if !ok {
		t.Fatalf("first prompt row not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta1")
	if !ok {
		t.Fatalf("second command's output not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)
	tester.Frame()

	const want = "$ alpha\nalpha1\nalpha2\n$ beta\nbeta1"
	if got := sel.Text(); got != want {
		t.Fatalf("transcript selection = %q, want %q", got, want)
	}
	if !live.Empty() {
		a, b := live.Bounds()
		t.Fatalf("the live selection survived a transcript drag: %v..%v", a, b)
	}

	// The keyboard path: the terminal input still owns the keyboard and the
	// Pane copies the transcript between frames.
	tester.Frame()
	tester.Key(transcriptCopyMods(), ui.KeyC)
	if got := tester.Clipboard(); got != want {
		t.Fatalf("Copied %q, want %q", got, want)
	}
}

// A left press in the flow ends the transcript's selection, but a Shift press
// extends it instead: a drag selecting one word followed by a Shift-click at
// the end of the row keeps both words rather than clearing the drag's work.
func TestShiftClickExtendsTheTranscriptSelection(t *testing.T) {
	conn := newNopConn()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer func() { _ = term.Close() }()
	term.Resize(40, 6)
	term.Feed([]byte("PS> "))

	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "echo", Typed: "echo"})
	store.Append([]byte("hello world\n"))
	store.End(0)

	var scroll ui.ScrollState
	var follow Follow
	var sel transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "transcript-shift", Focus: true, Transcript: &sel}, func(string) {})
	}, 900, 400)
	tester.Frame()
	tester.Frame()

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	tester.Press(row.X+cellW/2, y)
	tester.Move(row.X+4.5*cellW, y)
	tester.Release(row.X+4.5*cellW, y)
	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("drag selected %q, want %q", got, want)
	}

	tester.ClickAtWith(ui.Shift, row.X+row.W-1, y)
	if sel.Empty() {
		t.Fatal("the Shift-click cleared the selection instead of extending it")
	}
	if got, want := sel.Text(), "hello world"; got != want {
		t.Fatalf("Shift-click selected %q, want %q", got, want)
	}
}

// A double click in the finished scrollback takes the whole word under the
// pointer, with Tern's rule: letters, digits and underscores are one word,
// other runes split it, and CJK text is one word with the Latin after it.
// The Pane follows the pointer every frame while the button is down and
// repeats the move just before the release, so the word must survive those
// moves; the measured inputs are the ones the live grid uses.
func TestTranscriptDoubleClickSelectsTheWholeWord(t *testing.T) {
	cases := []struct {
		name string
		line string
		col  int
		want string
	}{
		{"first word", "hello,world", 1, "hello"},
		{"second word", "hello,world", 7, "world"},
		{"single-cell word", "a/b/c", 2, "b"},
		{"hyphen splits", "foo-bar", 1, "foo"},
		{"single-digit word", "1.2.3", 2, "2"},
		{"underscore joins", "foo_bar", 3, "foo_bar"},
		{"cjk word", "世界很大", 2, "世界很大"},
		{"cjk with latin", "世界abc", 2, "世界abc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn := newNopConn()
			term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
			if err != nil {
				t.Skipf("the terminal plugin is unavailable here: %v", err)
			}
			defer func() { _ = term.Close() }()
			term.Resize(40, 6)
			term.Feed([]byte("PS> "))

			store := model.NewStore(nil)
			store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
			store.Append([]byte(c.line + "\n"))
			store.End(0)

			var scroll ui.ScrollState
			var follow Follow
			var sel transcript.Selection
			tester := ui.NewTester(func(cx *ui.Context) {
				Pane(cx, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
					nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
					Hooks{Key: "transcript-double-click", Focus: true, Transcript: &sel}, func(string) {})
			}, 900, 500)
			tester.Frame()
			tester.Frame()

			row, ok := tester.Find(c.line)
			if !ok {
				t.Fatalf("output row %q not drawn: %q", c.line, tester.Texts())
			}
			cellW, _ := CellSize()
			x, y := row.X+(float32(c.col)+0.5)*cellW, row.Y+row.H/2
			tester.ClickAt(x, y)
			tester.ClickAt(x, y)
			tester.Frame()

			if got := sel.Text(); got != c.want {
				t.Fatalf("double click at column %d selected %q, want the word %q", c.col, got, c.want)
			}
		})
	}
}

// A plain press after a word selection clears it, and a drag that starts
// after one is an ordinary drag: the multi-click's press alone is fixed.
func TestWordSelectionYieldsToALaterPress(t *testing.T) {
	conn := newNopConn()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer func() { _ = term.Close() }()
	term.Resize(40, 6)
	term.Feed([]byte("PS> "))

	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
	store.Append([]byte("hello world\n"))
	store.End(0)

	var scroll ui.ScrollState
	var follow Follow
	var sel transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "transcript-word-press", Focus: true, Transcript: &sel}, func(string) {})
	}, 900, 400)
	tester.Frame()
	tester.Frame()

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	wordX := row.X + 1.5*cellW
	tester.ClickAt(wordX, y)
	tester.ClickAt(wordX, y)
	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("double click selected %q, want %q", got, want)
	}

	// A fresh plain press at another word clears the selection; the press
	// itself is a click, not a one-cell selection.
	tester.Advance(time.Second)
	worldX := row.X + 7.5*cellW
	tester.ClickAt(worldX, y)
	if !sel.Empty() {
		t.Fatalf("a plain press left %q selected", sel.Text())
	}

	// A new press and drag selects the cells it crosses, not the old word.
	tester.Advance(time.Second)
	fromX, toX := row.X+6*cellW+1, row.X+10*cellW+1
	tester.Press(fromX, y)
	tester.Move(toX, y)
	tester.Release(toX, y)
	if got, want := sel.Text(), "world"; got != want {
		t.Fatalf("drag after a word selection selected %q, want %q", got, want)
	}
}

// A drag held past the bottom of the flow's viewport scrolls it a row a frame
// and keeps extending the selection: a row that was below the viewport when
// the press landed is selected by the time the pointer comes back in.
func TestDragPastTheFlowEdgeScrollsAndExtendsTheSelection(t *testing.T) {
	conn := newNopConn()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer func() { _ = term.Close() }()
	term.Resize(40, 6)
	term.Feed([]byte("PS> "))

	lines := make([]string, 30)
	for i := range lines {
		lines[i] = fmt.Sprintf("row%02d", i)
	}
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "seq", Typed: "seq"})
	store.Append([]byte(strings.Join(lines, "\n") + "\n"))
	store.End(0)

	var scroll ui.ScrollState
	var follow Follow
	var sel transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "transcript-edge", Focus: true, Transcript: &sel}, func(string) {})
	}, 900, 300)
	tester.Frame()
	tester.Frame()
	// The first frames follow the flow's end; scroll the reader up without
	// the wheel so the drag below has room to scroll into.
	follow.Detach()
	scroll.Y = 0
	tester.Frame()
	tester.Frame()

	first, ok := tester.Find("row02")
	if !ok {
		t.Fatalf("the first output row was not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("row29")
	if !ok {
		t.Fatalf("the last output row was not drawn: %q", tester.Texts())
	}
	if last.Y < 300 {
		t.Fatalf("the content is not taller than the viewport: last row at y=%g", last.Y)
	}

	y := first.Y + first.H/2
	tester.Press(first.X+1, y)
	// Past the flow's bottom edge, inside the window so the pointer stays on
	// the pane and only the drag's own tick moves the flow.
	tester.Move(first.X+1, 295)
	for i := 0; i < 5; i++ {
		tester.Frame()
	}

	if sel.Empty() {
		t.Fatal("dragging past the edge made no selection")
	}
	if got := sel.Text(); !strings.Contains(got, "row29") {
		t.Fatalf("the drag did not scroll to a row below the viewport: selected %q", got)
	}
	tester.Release(first.X+1, 295)
}

// copyOnSelectPane builds a Pane over store and counts every text its copy
// callback writes, so a test can tell the release's write from the Copy
// chord's.
func copyOnSelectPane(t *testing.T, store *model.Store, eng *lens.Engine, term *terminal.Terminal, tail Tail, theme *ui.Theme, on bool) (*ui.Tester, *transcript.Selection, *[]string) {
	t.Helper()
	var scroll ui.ScrollState
	var follow Follow
	sel := &transcript.Selection{}
	var writes []string
	tester := ui.NewTester(func(c *ui.Context) {
		if theme != nil {
			c.SetTheme(theme)
		}
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, tail, Cursor{}, nil,
			Hooks{Key: "copy-on-select", Focus: true, Transcript: sel, CopyOnSelect: on},
			func(text string) { writes = append(writes, text) })
	}, 900, 500)
	tester.Frame()
	tester.Frame()
	return tester, sel, &writes
}

// copyOnSelectOutputStore is one finished command whose output row says
// "hello world".
func copyOnSelectOutputStore(t *testing.T) *model.Store {
	t.Helper()
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "echo", Typed: "echo"})
	store.Append([]byte("hello world\n"))
	store.End(0)
	return store
}

// nativeRuneCenter is the centre of rune i's glyph in a native paragraph, as
// the view shapes it, so a drag names that rune.
func nativeRuneCenter(box ui.Rect, layout *ui.TextLayout, text string, i int) (float32, float32) {
	runes := []rune(text)
	units := 0
	for _, r := range runes[:i] {
		units += utf16.RuneLen(r)
	}
	start := layout.Caret(units)
	end := layout.Caret(units + utf16.RuneLen(runes[i]))
	return box.X + (start.X+end.X)/2, box.Y + start.Y + start.H/2
}

// Off is the default: a drag selects but leaves the clipboard untouched, and
// the Copy chord is what writes it.
func TestCopyOnSelectOffLeavesTheClipboardToTheCopyChord(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	tester, sel, writes := copyOnSelectPane(t, store, nil, term, Tail{PromptRowKnown: true}, nil, false)

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	tester.SetClipboard("untouched")
	tester.Press(row.X+cellW/2, y)
	tester.Move(row.X+4.5*cellW, y)
	// Off means untouched while the button is down too, not only after it.
	tester.Frame()
	if got := tester.Clipboard(); got != "untouched" {
		t.Fatalf("a drag in progress changed the clipboard to %q", got)
	}
	tester.Release(row.X+4.5*cellW, y)
	tester.Frame()
	if got := tester.Clipboard(); got != "untouched" {
		t.Fatalf("a released drag changed the clipboard to %q", got)
	}

	if len(*writes) != 0 {
		t.Fatalf("copy on select off wrote %q", *writes)
	}
	if got := tester.Clipboard(); got != "untouched" {
		t.Fatalf("a drag changed the clipboard to %q", got)
	}
	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("drag selected %q, want %q", got, want)
	}

	tester.Frame()
	tester.Key(transcriptCopyMods(), ui.KeyC)
	if got, want := tester.Clipboard(), "hello"; got != want {
		t.Fatalf("Copied %q, want %q", got, want)
	}
}

// On writes the selection once, when the pointer goes up: a move before the
// release writes nothing.
func TestCopyOnSelectWritesOnceWhenThePointerGoesUp(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	tester, sel, writes := copyOnSelectPane(t, store, nil, term, Tail{PromptRowKnown: true}, nil, true)

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	x0, x1 := row.X+cellW/2, row.X+4.5*cellW
	tester.Press(x0, y)
	tester.Move(x1, y)
	if len(*writes) != 0 {
		t.Fatalf("copy on select wrote %q before the pointer went up", *writes)
	}
	tester.Release(x1, y)
	if len(*writes) != 1 || (*writes)[0] != "hello" {
		t.Fatalf("copy on select wrote %q, want one write of %q", *writes, "hello")
	}
	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("drag selected %q, want %q", got, want)
	}
}

// The live grid is transcript rows like the finished blocks: copy on select
// applies there too.
func TestCopyOnSelectCoversTheLiveGrid(t *testing.T) {
	_, term := newProbeTerm(t, "hello world", false)
	tester, sel, writes := copyOnSelectPane(t, model.NewStore(nil), nil, term, Tail{}, nil, true)

	row, ok := tester.Find("hello world ")
	if !ok {
		t.Fatalf("live row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	x0, x1 := row.X+cellW/2, row.X+4.5*cellW
	tester.Press(x0, y)
	tester.Move(x1, y)
	if len(*writes) != 0 {
		t.Fatalf("copy on select wrote %q before the pointer went up", *writes)
	}
	tester.Release(x1, y)
	if len(*writes) != 1 || (*writes)[0] != "hello" {
		t.Fatalf("copy on select wrote %q, want one write of %q", *writes, "hello")
	}
	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("drag selected %q, want %q", got, want)
	}
}

// A native Markdown paragraph selects by rune: a drag over part of it writes
// the source it covers, once, on the release.
func TestCopyOnSelectCoversNativeRows(t *testing.T) {
	const source = "alpha beta gamma"
	_, term := newProbeTerm(t, "PS> ", false)
	store := model.NewStore(nil)
	id := store.Begin(model.Cmd{Line: "cat", Typed: "cat"})
	store.Append([]byte(source + "\n"))
	store.End(0)
	store.SetNative(id, "test", nil, lens.Markdown{Text: source}, nil)
	eng := lens.NewEngine()
	eng.Attach(store)
	theme := ui.LightTheme()
	theme.FontSize = 14
	tester, sel, writes := copyOnSelectPane(t, store, eng, term, Tail{PromptRowKnown: true}, theme, true)

	box, ok := tester.Find(source)
	if !ok {
		t.Fatalf("native paragraph not drawn: %q", tester.Texts())
	}
	layout := ui.ShapeRichText([]ui.Span{{Text: source}},
		ui.Font{Family: "monospace", Size: 14, LineHeight: 1.5}, box.W)
	x0, y0 := nativeRuneCenter(box, layout, source, 6)
	x1, y1 := nativeRuneCenter(box, layout, source, 9)
	tester.Press(x0, y0)
	tester.Move(x1, y1)
	if len(*writes) != 0 {
		t.Fatalf("copy on select wrote %q before the pointer went up", *writes)
	}
	tester.Release(x1, y1)
	if len(*writes) != 1 || (*writes)[0] != "beta" {
		t.Fatalf("copy on select wrote %q, want one write of %q", *writes, "beta")
	}
	if got, want := sel.Text(), "beta"; got != want {
		t.Fatalf("drag selected %q, want %q", got, want)
	}
}

// A click or an empty selection has nothing to copy: copy on select writes
// nothing.
func TestCopyOnSelectIgnoresAClick(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	tester, sel, writes := copyOnSelectPane(t, store, nil, term, Tail{PromptRowKnown: true}, nil, true)

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	tester.ClickAt(row.X+cellW/2, row.Y+row.H/2)
	if len(*writes) != 0 {
		t.Fatalf("a click wrote %q", *writes)
	}
	if !sel.Empty() {
		t.Fatalf("a click left %q selected", sel.Text())
	}
}

// A program that reports the mouse owns the drag: no selection starts, so
// copy on select writes nothing.
func TestCopyOnSelectDoesNotWriteWhenTheProgramReportsTheMouse(t *testing.T) {
	_, term := newProbeTerm(t, "hello world", true)
	tester, sel, writes := copyOnSelectPane(t, model.NewStore(nil), nil, term, Tail{}, nil, true)

	row, ok := tester.Find("hello world ")
	if !ok {
		t.Fatalf("live row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	tester.Press(row.X+cellW/2, y)
	tester.Move(row.X+4.5*cellW, y)
	tester.Release(row.X+4.5*cellW, y)
	if len(*writes) != 0 {
		t.Fatalf("a drag the program reports wrote %q", *writes)
	}
	if !sel.Empty() {
		t.Fatalf("a drag the program reports selected %q", sel.Text())
	}
}

// A triple click selects its row as the gesture's whole: the release writes
// that row once, like any other drag's end.
func TestCopyOnSelectWritesATripleClicksRowOnRelease(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	tester, sel, writes := copyOnSelectPane(t, store, nil, term, Tail{PromptRowKnown: true}, nil, true)

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	x, y := row.X+cellW/2, row.Y+row.H/2
	tester.ClickAt(x, y)
	tester.ClickAt(x, y)
	before := len(*writes)
	tester.Press(x, y)
	if len(*writes) != before {
		t.Fatalf("the triple click wrote %q before the pointer went up", (*writes)[before:])
	}
	tester.Release(x, y)
	if got, want := sel.Text(), "hello world"; got != want {
		t.Fatalf("triple click selected %q, want %q", got, want)
	}
	if len(*writes) != before+1 || (*writes)[before] != "hello world" {
		t.Fatalf("the triple click wrote %q on release, want exactly one write of %q",
			(*writes)[before:], "hello world")
	}
}

// A drag that starts in one command and ends in another is one selection: the
// release writes the whole span once.
// On writes the selection even when the release lands outside the flow, on
// the terminal's own bar: the frame that finds the drag over closes it, so no
// release handler has to see it.
func TestCopyOnSelectWritesWhenTheReleaseLeavesTheFlow(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	tester, sel, writes := copyOnSelectPane(t, store, nil, term, Tail{PromptRowKnown: true}, nil, true)

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	tester.Press(row.X+cellW/2, y)
	tester.Move(row.X+4.5*cellW, y)
	tester.Release(row.X+4.5*cellW, -40)
	tester.Frame()
	tester.Frame()

	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("the drag selected %q, want %q", got, want)
	}
	if len(*writes) != 1 || (*writes)[0] != "hello" {
		t.Fatalf("a release outside the flow wrote %q, want one write of %q", *writes, "hello")
	}
}

// Turning Copy on select on after a selection was made while it was off does
// not copy that selection: the drag left nothing armed behind it.
// A raw view's rows copy on release too: the setting does not care which
// kind of row the selection crossed.
func TestCopyOnSelectCoversRawRows(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	if !store.RequestRaw(0) {
		t.Fatal("the block did not switch to raw")
	}
	store.ConfirmRaw()
	tester, sel, writes := copyOnSelectPane(t, store, nil, term, Tail{PromptRowKnown: true}, nil, true)

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("raw row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	tester.Press(row.X+cellW/2, y)
	tester.Move(row.X+4.5*cellW, y)
	if len(*writes) != 0 {
		t.Fatalf("the drag wrote %q before the pointer went up", *writes)
	}
	tester.Release(row.X+4.5*cellW, y)
	tester.Frame()
	if got, want := sel.Text(), "hello"; got != want {
		t.Fatalf("the drag selected %q, want %q", got, want)
	}
	if len(*writes) != 1 || (*writes)[0] != "hello" {
		t.Fatalf("the release wrote %q, want one write of %q", *writes, "hello")
	}
}

func TestCopyOnSelectDoesNotWriteASelectionMadeWhileOff(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := copyOnSelectOutputStore(t)
	var scroll ui.ScrollState
	var follow Follow
	sel := &transcript.Selection{}
	on := false
	var writes []string
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "copy-on-select", Focus: true, Transcript: sel, CopyOnSelect: on},
			func(text string) { writes = append(writes, text) })
	}, 900, 500)
	tester.Frame()
	tester.Frame()

	row, ok := tester.Find("hello world")
	if !ok {
		t.Fatalf("output row not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	y := row.Y + row.H/2
	tester.Press(row.X+cellW/2, y)
	tester.Move(row.X+4.5*cellW, y)
	tester.Release(row.X+4.5*cellW, y)
	tester.Frame()
	if len(writes) != 0 {
		t.Fatalf("off wrote %q", writes)
	}

	// The setting turns on afterwards: the settled drag must not resurface.
	// Rebuilding the Pane with the new value is what the app does each frame.
	tester2 := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "copy-on-select", Focus: true, Transcript: sel, CopyOnSelect: true},
			func(text string) { writes = append(writes, text) })
	}, 900, 500)
	tester2.Frame()
	tester2.Frame()
	if len(writes) != 0 {
		t.Fatalf("turning the setting on copied a selection made while it was off: %q", writes)
	}
}

func TestCopyOnSelectWritesACrossBlockDragOnRelease(t *testing.T) {
	_, term := newProbeTerm(t, "PS> ", false)
	store := model.NewStore(nil)
	for _, out := range []string{"\nalpha1\nalpha2\n", "\nbeta1\n"} {
		store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
		store.Append([]byte(out))
		store.End(0)
	}
	prompts := func(id int) [][]ui.Span {
		return [][]ui.Span{{{Text: []string{"$ alpha", "$ beta"}[id], Color: ui.RGBA(255, 255, 255, 1)}}}
	}
	var scroll ui.ScrollState
	var follow Follow
	sel := &transcript.Selection{}
	var writes []string
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "copy-on-select-cross", Focus: true, Transcript: sel, CopyOnSelect: true, PromptRows: prompts},
			func(text string) { writes = append(writes, text) })
	}, 900, 500)
	tester.Frame()
	tester.Frame()

	first, ok := tester.Find("$ alpha")
	if !ok {
		t.Fatalf("first prompt row not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta1")
	if !ok {
		t.Fatalf("second command's output not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	if len(writes) != 0 {
		t.Fatalf("copy on select wrote %q before the pointer went up", writes)
	}
	tester.Release(last.X+last.W-1, last.Y+last.H/2)

	const want = "$ alpha\nalpha1\nalpha2\n$ beta\nbeta1"
	if len(writes) != 1 || writes[0] != want {
		t.Fatalf("copy on select wrote %q, want one write of %q", writes, want)
	}
}
