package terminal

import (
	"fmt"
	"strings"
	"testing"
)

func TestSnapshotTailRestoresViewportAndInvalidates(t *testing.T) {
	term, err := New(Options{Conn: newPipe()})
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

	term.mu.Lock()
	term.term.ScrollToRow(0)
	before := term.term.Scrollbar().Offset
	term.mu.Unlock()
	data, from, alt, _ := term.SnapshotTail(400)
	if alt || from == 0 || len(data) == 0 {
		t.Fatalf("tail = %d bytes from %d alt %v", len(data), from, alt)
	}
	term.mu.Lock()
	after := term.term.Scrollbar().Offset
	term.mu.Unlock()
	if after != before {
		t.Fatalf("tail replay moved the viewport from %d to %d", before, after)
	}

	// A write changes the revision; the next tail must not reuse the old one.
	if strings.Contains(string(data), "new row") {
		t.Fatal("the first tail already holds the new output")
	}
	term.Feed([]byte("new row\r\n"))
	data2, _, _, _ := term.SnapshotTail(400)
	if !strings.Contains(string(data2), "new row") {
		t.Fatal("tail replay was not rebuilt after output")
	}
}
