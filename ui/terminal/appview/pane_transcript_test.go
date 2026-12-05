package appview

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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
