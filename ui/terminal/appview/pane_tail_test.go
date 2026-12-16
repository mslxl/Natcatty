package appview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/ui/terminal"
)

// A tail replay must show the same rows and put the cursor on the same
// absolute replay row as a replay of the whole snapshot, while leaving the
// terminal's own viewport where the user left it.
func TestTailReplayKeepsRowNamesAndCursor(t *testing.T) {
	term, err := terminal.New(terminal.Options{Conn: newNopConn()})
	if err != nil {
		t.Skip(err)
	}
	defer term.Close()
	term.Resize(40, 10)
	var sb strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sb, "line %04d\r\n", i)
	}
	term.Feed([]byte(sb.String()))

	size := Size{Cols: 40, Rows: 10}
	full := parseScreenWithTheme(term.Snapshot(), size.Cols, size.Rows, false, Cursor{}, nil)
	data, dropped, alt, _ := term.SnapshotTail(maxGridRows)
	if alt {
		t.Fatal("the main screen was reported as an alternate screen")
	}
	tail := parseScreenWithTheme(data, size.Cols, size.Rows, false, Cursor{}, nil)
	tail.dropped += dropped

	fullLines, fullCursor, _ := full.Lines()
	tailLines, tailCursor, _ := tail.Lines()
	if len(tailLines) != maxGridRows {
		t.Fatalf("tail has %d rows, want %d", len(tailLines), maxGridRows)
	}
	if len(fullLines) < len(tailLines) {
		t.Fatalf("full replay has %d rows, tail %d", len(fullLines), len(tailLines))
	}
	offset := len(fullLines) - len(tailLines)
	for i := range tailLines {
		if got, want := rowText(tailLines[i]), rowText(fullLines[offset+i]); got != want {
			t.Fatalf("tail row %d = %q, want %q", i, got, want)
		}
	}
	if got, want := tailCursor+tail.dropped, fullCursor+full.dropped; got != want {
		t.Fatalf("tail cursor row %d, full replay %d", got, want)
	}
}
