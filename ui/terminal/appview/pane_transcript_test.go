package appview

import (
	"runtime"
	"testing"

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
