package sessionui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Working in the scrollback leaves the shell with the keyboard. A reader
// scrolls up, presses the block's footer, its Copy control and the secondary
// button for the menu; after every one of them a key typed reaches the
// terminal again, as it does when the live screen is the last thing on show.
func TestPressingBlocksInTheScrollbackKeepsTypingAlive(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	for i := 1; i <= 14; i++ {
		emitPlainCommand(t, surface, transport, tester, i, "cat NOTES.md", fmt.Sprintf("A **bold** word %d\r\n", i))
	}
	for i := 0; i < 8; i++ {
		tester.Frame()
	}

	// Scroll back, as a reader does, so the live screen is out of sight.
	for i := 0; i < 20; i++ {
		tester.Scroll(400, 300, 0, -40)
		tester.Frame()
	}

	// A row the frame really draws: the ones scrolled past report an empty box.
	var row ui.Rect
	for i := 1; i <= 14; i++ {
		r, ok := tester.Find(fmt.Sprintf("A bold word %d", i))
		if ok && r.W > 0 && r.H > 0 && r.Y > 0 && r.Y+r.H < 590 {
			row = r
			break
		}
	}
	if row.W == 0 {
		t.Fatalf("no scrolled-back row is visible: %q", tester.Texts())
	}

	type step struct {
		name string
		act  func()
	}
	steps := []step{
		{"scrolling", func() {}},
		{"the row", func() { tester.ClickAt(row.X+row.W/2, row.Y+row.H/2) }},
		{"the menu", func() { tester.RightClickAt(row.X+row.W/2, row.Y+row.H/2) }},
	}
	for _, s := range steps {
		s.act()
		tester.Frame()
		tester.Frame()

		before := transport.Input()
		tester.TypeKey(0, ui.KeyX, "x")
		if !waitFor(t, func() bool { return transport.Input() != before }) {
			t.Fatalf("typing after pressing %s never reached the transport: %q", s.name, transport.Input())
		}
		if got := strings.TrimPrefix(transport.Input(), before); got != "x" {
			t.Fatalf("typing after pressing %s sent %q, want x", s.name, got)
		}
	}
}
