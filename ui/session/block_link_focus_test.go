package sessionui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A link inside a finished block takes a click, not the keyboard. After it is
// pressed, typing has to reach the shell again: the block reports the press and
// the Session asks for the terminal's focus, as it does for a press on the
// block's text.
func TestPressingALinkInABlockKeepsTypingAlive(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "see [label](https://example.com) here\r\n")

	link, ok := tester.Find("label")
	if !ok {
		t.Fatalf("the link is not drawn: %q", tester.Texts())
	}
	before := transport.Input()
	tester.ClickAt(link.X+link.W/2, link.Y+link.H/2)
	tester.Frame()
	tester.Frame()

	tester.TypeKey(0, ui.KeyX, "x")
	if !waitFor(t, func() bool { return transport.Input() != before }) {
		t.Fatalf("typing after pressing the link never reached the transport: %q", transport.Input())
	}
	if got := strings.TrimPrefix(transport.Input(), before); got != "x" {
		t.Fatalf("typing after pressing the link sent %q, want x", got)
	}
}
