package terminal

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The live cursor's column is the terminal's own, but a newline is not a
// column: a write that ends in a line feed (or a carriage return) leaves the
// cursor on a row's first column before that line is drawn, and the prompt or
// redrawn line supplies the real column a moment later. CursorColumn keeps
// reporting the column the cursor had until then, so an Enter does not send
// the drawn cursor to the left edge and back.
func TestCursorColumnHoldsThroughABareNewline(t *testing.T) {
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer term.Close()
	term.Resize(40, 8)

	tests := []struct {
		name   string
		feed   string
		want   int
		wantOK bool
	}{
		{"text takes the column", "PROMPT> ", 8, false},
		{"a line feed holds it", "\r\r\n", 8, true},
		{"a mode reset does not take it", "\x1b[0m", 8, true},
		{"the prompt takes it back", "\r\x1b[JPROMPT> ", 8, false},
		{"a carriage return holds it", "\r", 8, true},
		{"output after the newline takes it", "\x1b[Knext", 4, false},
		{"a bare newline holds again", "\r\n", 4, true},
		{"a program position takes it", "\x1b[2;5H", 4, false},
	}
	for _, test := range tests {
		term.Feed([]byte(test.feed))
		col, held := term.CursorColumn()
		if col != test.want || held != test.wantOK {
			t.Errorf("%s: after %q CursorColumn() = %d, %v; want %d, %v",
				test.name, test.feed, col, held, test.want, test.wantOK)
		}
	}
}

// A program that is running owns its newlines: the hold is for a shell
// prompt being redrawn, and applying it to plain output would make the cursor
// jump back and forth on every line of a command like `yes`.
func TestCursorColumnDoesNotHoldForARunningProgram(t *testing.T) {
	// No ShellIntegration option: the command state comes from the marks
	// themselves, so a session that never turns the option on still keeps
	// plain output from oscillating.
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer term.Close()
	term.Resize(40, 8)

	term.Feed([]byte("\x1b]133;A\x07PROMPT> \x1b]133;B\x07\x1b]133;C\x07"))
	term.Feed([]byte("output"))
	if col, held := term.CursorColumn(); col != 14 || held {
		t.Fatalf("after the program's text CursorColumn() = %d, %v; want 14, false", col, held)
	}
	term.Feed([]byte("\r\n"))
	if col, held := term.CursorColumn(); held {
		t.Fatalf("a running program's newline held the column at %d", col)
	}
	term.Feed([]byte("\x1b]133;D;0\x07"))
	term.Feed([]byte("\r\n"))
	if col, held := term.CursorColumn(); !held {
		t.Fatalf("after the command ended CursorColumn() = %d, %v; want a held column", col, held)
	}
}

// A synchronized update is a redraw in one piece: its first write may end in
// a newline, and the program positions the cursor before the update closes.
// The hold follows the bytes, not the update, so the position the program
// sets inside the update is the one that shows.
func TestCursorColumnFollowsASynchronizedUpdate(t *testing.T) {
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer term.Close()
	term.Resize(40, 8)

	term.Feed([]byte("  1 "))
	if col, held := term.CursorColumn(); col != 4 || held {
		t.Fatalf("before the update CursorColumn() = %d, %v; want 4, false", col, held)
	}
	term.Feed([]byte("\x1b[?2026h\r\n"))
	if col, held := term.CursorColumn(); col != 4 || !held {
		t.Fatalf("inside the update CursorColumn() = %d, %v; want the held 4, true", col, held)
	}
	term.Feed([]byte("\x1b(B\x1b[m  2 \x1b[K\x1b[2;5H\x1b[?2026l"))
	if col, held := term.CursorColumn(); col != 4 || held {
		t.Fatalf("closing the update CursorColumn() = %d, %v; want 4, false", col, held)
	}
}

// The view draws the held column: after a bare newline the red cursor stays
// on the prompt's column instead of jumping to the row's first cell, and the
// line that follows takes its own column when it is drawn.
func TestViewHoldsTheCursorColumnAcrossANewline(t *testing.T) {
	term, err := New(Options{Conn: newPipe(), Theme: animTheme(), Cursor: CursorBlock, NoBlink: true})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 500, 200)
	term.Feed([]byte("PROMPT> "))
	tt.Frame()
	v := term.v
	if v.scale == 0 {
		t.Fatal("the terminal did not lay out")
	}
	if _, _, ok := redBand(tt, v, 0); !ok {
		t.Fatal("no cursor drawn on the prompt")
	}

	term.Feed([]byte("\r\n"))
	tt.Frame()
	// The shell resets its modes before drawing the prompt; that draws
	// nothing on the line and must not drop the held column.
	term.Feed([]byte("\x1b[0m"))
	tt.Frame()
	min, _, ok := redBand(tt, v, 1)
	if !ok {
		t.Fatal("no cursor drawn on the new line")
	}
	if want := v.ox + 8*v.cellW; absInt(min-want) > 3 {
		t.Errorf("after the newline the cursor is at x %d, want the prompt's column %d", min, want)
	}

	term.Feed([]byte("    X"))
	tt.Frame()
	min, _, ok = redBand(tt, v, 1)
	if !ok {
		t.Fatal("no cursor drawn after the line")
	}
	if want := v.ox + 5*v.cellW; absInt(min-want) > 3 {
		t.Errorf("after the line the cursor is at x %d, want %d", min, want)
	}
}
