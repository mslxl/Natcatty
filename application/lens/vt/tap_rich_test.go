package vt

import (
	"strings"
	"testing"

	"github.com/mslxl/natcatty/application/lens/model"
)

// richFrame writes a rich Live frame as the library does: each line starts at
// column zero with an erase, and the cursor is left on the last line.
func richFrame(lines []string) []byte {
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("\r\x1b[2K")
		b.WriteString(line)
	}
	b.WriteString("\r")
	return []byte(b.String())
}

// richRedraw is the same frame replacing the old one: erase the last line,
// move up one line at a time erasing as it goes, then write the new frame.
func richRedraw(lines []string) []byte {
	var b strings.Builder
	b.WriteString("\x1b[2K")
	for i := 1; i < len(lines); i++ {
		b.WriteString("\x1b[1A\x1b[2K")
	}
	return append([]byte(b.String()), richFrame(lines)...)
}

// richPrintAbove is what rich does when console.print runs while a Live region
// is active: erase the region and move to its top, print the lines there, then
// redraw the live renderable below them without erasing each row again.
func richPrintAbove(lines, logs []string) []byte {
	var b strings.Builder
	b.WriteString("\x1b[2K")
	for i := 1; i < len(lines); i++ {
		b.WriteString("\x1b[1A\x1b[2K")
	}
	for _, log := range logs {
		b.WriteString(log)
		b.WriteString("\r\n")
	}
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(line)
	}
	b.WriteString("\r")
	return []byte(b.String())
}

// A rich Live region redraws itself by moving the cursor up over the rows it
// wrote last time. After a width change those rows still describe the old
// layout: they are the only record of how many lines the redraw takes back.
// Dropping them on the resize made every redraw append another copy, which is
// what made a progress block flicker and grow.
func TestTapRetractsRichLiveRedrawAfterAColumnChange(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(80)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	tap.Feed(richFrame([]string{"old-1", "old-2", "old-3"}))

	tap.SetCols(60)
	tap.Feed(richRedraw([]string{"new-1", "new-2", "new-3"}))
	tap.Feed([]byte("\x1b]133;D;0\x07"))

	if got := strings.Join(store.RawLines(0), "|"); got != "new-1|new-2|new-3" {
		t.Fatalf("raw = %q, want only the redrawn frame", got)
	}
}

// Long progress lines soft-wrap at the capture width. A redraw moves up over
// display rows, while the store keeps logical lines: the rewind must take back
// whole wrapped lines, not refuse the move and append the new frame.
func TestTapRetractsRichLiveLinesThatWrap(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(20)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	long := func(s string) string { return strings.Repeat(s, 36) }
	tap.Feed(richFrame([]string{long("a"), long("b"), long("c")}))

	tap.Feed([]byte("\x1b[6A"))
	tap.Feed(richFrame([]string{long("x"), long("y"), long("z")}))
	tap.Feed([]byte("\x1b]133;D;0\x07"))

	got := store.RawLines(0)
	if len(got) != 3 || !strings.HasPrefix(got[0], "xxxxxx") {
		t.Fatalf("raw = %q, want only the redrawn frame", got)
	}
}

// A resize can change a line from fitting to wrapping, or the reverse. The
// redraw must replace the old region rather than leave its cells behind at the
// new width.
func TestTapReplaysRichLiveRedrawCleanlyAfterResize(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(80)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	tap.Feed(richFrame([]string{"old-1", "old-2", "old-3"}))

	tap.SetCols(40)
	tap.Feed(richRedraw([]string{"new-1", "new-2", "new-3"}))
	tap.Feed([]byte("\x1b]133;D;0\x07"))
	if got := store.RawLines(0); len(got) != 3 || got[0] != "new-1" {
		t.Fatalf("after shrinking: raw = %q, want only the redrawn frame", got)
	}

	// The command ended; start another one to exercise the other direction.
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	tap.Feed(richFrame([]string{"old-1", "old-2", "old-3"}))
	tap.SetCols(80)
	tap.Feed(richRedraw([]string{"next-1", "next-2", "next-3"}))
	tap.Feed([]byte("\x1b]133;D;0\x07"))
	if got := store.RawLines(1); len(got) != 3 || got[0] != "next-1" {
		t.Fatalf("after growing: raw = %q, want only the redrawn frame", got)
	}
}

// Dragging a window produces a run of width changes, often with no redraw in
// between. Each redraw after the drag must still replace the frame written at
// the width before the drag started.
func TestTapRetractsRichLiveThroughADrag(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(80)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	frame := []string{"frame-1-aaaaaaaaaaaa", "frame-2-bbbbbbbbbbbb", "frame-3-cccccccccccc"}
	tap.Feed(richFrame(frame))

	widths := []int{70, 60, 50, 40, 50, 60, 70, 80}
	for _, cols := range widths {
		tap.SetCols(cols)
		tap.Feed(richRedraw(frame))
	}
	tap.Feed(richRedraw([]string{"final-1", "final-2", "final-3"}))
	tap.Feed([]byte("\x1b]133;D;0\x07"))
	if got := store.RawLines(0); len(got) != 3 || got[0] != "final-1" {
		t.Fatalf("after drag: raw = %q, want the final frame", got)
	}
}

// Logging while a rich Live region is running erases the region, prints the
// log above it, and redraws the region below. The redraw must stop at the
// region's top: walking further up takes the log (and the command's earlier
// output) back out of the block.
func TestTapKeepsLogLinesPrintedAboveARichLiveRegion(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(80)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	tap.Feed([]byte("INFO loading model...\r\n"))
	frame := []string{"frame-1", "frame-2", "frame-3"}
	tap.Feed(richFrame(frame))
	tap.Feed(richRedraw(frame))
	tap.Feed(richPrintAbove(frame, []string{"INFO stage one", "INFO stage two"}))
	tap.Feed(richRedraw(frame))
	tap.Feed([]byte("\x1b]133;D;0\x07"))

	want := "INFO loading model...|INFO stage one|INFO stage two|frame-1|frame-2|frame-3"
	if got := strings.Join(store.RawLines(0), "|"); got != want {
		t.Fatalf("raw = %q, want %q", got, want)
	}
}

// A PTY read can end inside a multi-byte rune. Decoding the fragment on its
// own wrote one replacement cell per byte, so a row that fit the terminal
// became wider than it: the capture screen wrapped it, the program's cursor-up
// moves stopped matching the display rows, and every repaint appended another
// copy of the progress region.
func TestTapJoinsARuneSplitAcrossReads(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(10)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	line := strings.Repeat("一", 5) // ten cells: exactly one row
	data := []byte("\r\x1b[2K" + line + "\r\n")
	for i := range data {
		tap.Feed(data[i : i+1])
	}
	tap.Feed([]byte("\x1b]133;D;0\x07"))

	got := store.RawLines(0)
	if len(got) != 1 || got[0] != line {
		t.Fatalf("raw = %q, want one line %q", got, line)
	}
	if strings.Contains(store.RawText(0), "\uFFFD") {
		t.Fatalf("raw contains replacement characters: %q", store.RawText(0))
	}
}

// A Live region can shrink when a stage finishes. The rows the old frame used
// are erased by the redraw prefix but not rewritten; reopening them as output
// turned each one into a blank line.
func TestTapDropsErasedRowsWhenTheFrameShrinks(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(80)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	tap.Feed(richFrame([]string{"one", "two", "three", "four", "five"}))
	tap.Feed([]byte("\x1b[2K\x1b[1A\x1b[2K\x1b[1A\x1b[2K\x1b[1A\x1b[2K\x1b[1A\x1b[2K"))
	tap.Feed(richFrame([]string{"a", "b"}))
	tap.Feed([]byte("\x1b]133;D;0\x07"))

	got := store.RawLines(0)
	want := []string{"a", "b"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("raw = %q, want %q without blank rows", got, want)
	}
}

// A program can render a line wider than the terminal (rich reads its width
// once and a resize can land in between). The terminal wraps the line, but the
// program still moves up once per line it wrote, so the cursor stops inside
// the region. The repaint still has to replace the whole region.
func TestTapReplacesAFrameTheTerminalWrapped(t *testing.T) {
	store := model.NewStore(nil)
	tap := New(store).WithCols(20)
	tap.Feed([]byte("\x1b]133;C;babeldoc\x07"))
	line := func(s string) string { return s + strings.Repeat("x", 30) }
	first := []string{line("one "), line("two "), line("three ")}
	second := []string{line("a "), line("b "), line("c ")}
	tap.Feed(richFrame(first))
	// Six display rows for three written lines: the program's two cursor-ups
	// land in the middle of the wrapped region.
	tap.Feed([]byte("\r\x1b[2K\x1b[1A\x1b[2K\x1b[1A\x1b[2K"))
	tap.Feed(richFrame(second))
	tap.Feed([]byte("\x1b]133;D;0\x07"))

	got := store.RawLines(0)
	if strings.Join(got, "|") != strings.Join(second, "|") {
		t.Fatalf("raw = %q, want the redrawn frame %q", got, second)
	}
}
