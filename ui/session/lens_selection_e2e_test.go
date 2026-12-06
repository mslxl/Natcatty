package sessionui

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// emitPlainCommand runs one command no lens claims, with its own output, so
// the block is drawn as terminal cells.
func emitPlainCommand(t *testing.T, surface *Surface, transport *scriptedTransport, tester *ui.Tester, want int, cmd, output string) {
	t.Helper()
	transport.emit("\x1b]133;A\x07\x1b]133;B\x07✦ work ❯ ")
	transport.emit(cmd + "\r\n")
	transport.emit("\x1b]1337;NetcattyExec;zsh;" + base64.StdEncoding.EncodeToString([]byte("/tmp/work")) + ";" + base64.StdEncoding.EncodeToString([]byte(cmd)) + "\x07\x1b]133;C\x07")
	transport.emit(output)
	transport.emit("\x1b]133;D;0\x07\x1b]133;A\x07\x1b]133;B\x07✦ work ❯ ")
	waitForFinishedTerminalBlock(t, surface, want)
	for i := 0; i < 8; i++ {
		tester.Frame()
	}
}

// emitNativeCommand runs one command a lens claims, with the raw output the
// lens reads, so the finished block draws the lens view instead of cells.
func emitNativeCommand(t *testing.T, surface *Surface, transport *scriptedTransport, tester *ui.Tester, want int, cmd, output string) {
	t.Helper()
	emitPlainCommand(t, surface, transport, tester, want, cmd, output)
}

// A drag that starts in one command's rows and ends in another's is one
// selection, and its text is the rows the pointer crossed: the two commands'
// prompt rows included, the live screen's separate selection replaced.
func TestTranscriptSelectionCrossesPlainCommands(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "echo alpha1", "alpha1\r\n")
	emitPlainCommand(t, surface, transport, tester, 2, "echo beta1", "beta1\r\n")

	first, ok := tester.Find("alpha1")
	if !ok {
		t.Fatalf("alpha1 not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta1")
	if !ok {
		t.Fatalf("beta1 not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)
	tester.Frame()

	got := surface.transcriptSelection.Text()
	want := "alpha1\n✦ work ❯\n✦ work ❯ echo beta1\nbeta1"
	if got != want {
		t.Fatalf("cross-command selection = %q, want %q", got, want)
	}

	if err := tester.RightClick("beta1"); err != nil {
		t.Fatalf("right-click the selected row: %v (texts %v)", err, tester.Texts())
	}
	tester.Frame()
	m := locales.In("en")
	if err := tester.ChooseMenuItem(m.SessionMenuCopy()); err != nil {
		t.Fatalf("Copy in the transcript menu: %v (menu %v)", err, tester.Menu())
	}
	if clipboard := tester.Clipboard(); clipboard != want {
		t.Fatalf("transcript menu Copy wrote %q, want %q", clipboard, want)
	}
}

// A native lens body's text is rows of the one transcript. A drag may start on
// a rendered table row, end in another command's row, and copy what is shown in
// the rows it crossed: the file names the view draws, not the listing's
// canonical lines and not the column heads, which are chrome.
func TestTranscriptSelectionCrossesNativeLensBodies(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitNativeCommand(t, surface, transport, tester, 1, "ls -l",
		"total 8\r\n-rw-r--r--  1 m  staff  123 Nov 22 10:00 file-a.txt\r\n")
	emitNativeCommand(t, surface, transport, tester, 2, "ls -l",
		"total 8\r\n-rw-r--r--  1 m  staff  123 Nov 22 10:00 file-b.txt\r\n")

	first, ok := tester.Find("file-a.txt")
	if !ok {
		t.Fatalf("file-a.txt not drawn by the first lens: %q", tester.Texts())
	}
	last, ok := tester.Find("file-b.txt")
	if !ok {
		t.Fatalf("file-b.txt not drawn by the second lens: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)
	tester.Frame()

	got := surface.transcriptSelection.Text()
	if !strings.HasPrefix(got, "file-a.txt") {
		t.Fatalf("selection %q does not start at the first body's rendered row file-a.txt", got)
	}
	if !strings.HasSuffix(got, "file-b.txt") {
		t.Fatalf("selection %q does not end at the second body's rendered row file-b.txt", got)
	}
	// Every row the drag crossed is text of the pane's document, so the copy
	// takes them in the order they are drawn: the second command's prompt, then
	// its table's head, then its body row, then the file name the drag ended on.
	prompt := strings.Index(got, "ls -l")
	head := strings.Index(got, "Mode")
	name := strings.Index(got, "file-b.txt")
	if prompt < 0 || head < 0 || name < 0 || !(prompt < head && head < name) {
		t.Fatalf("selection %q does not cross the rows in document order", got)
	}

	// With a selection, the native body's menu is the transcript's: Copy takes
	// exactly the rows the drag crossed, the same text the chord would copy.
	if err := tester.RightClick("file-b.txt"); err != nil {
		t.Fatalf("right-click the native body: %v (texts %v)", err, tester.Texts())
	}
	tester.Frame()
	m := locales.In("en")
	if err := tester.ChooseMenuItem(m.SessionMenuCopy()); err != nil {
		t.Fatalf("Copy in the native body menu: %v (menu %v)", err, tester.Menu())
	}
	if clipboard := tester.Clipboard(); clipboard != got {
		t.Fatalf("native body Copy wrote %q, want the selection %q", clipboard, got)
	}
}

// The live screen is the document's last band: a drag that starts in a
// finished command's output and ends on the live prompt is one selection, and
// the live body's menu Copy takes the same rows. Before the live grid fed the
// transcript, the selection stopped at the last finished row.
func TestTranscriptSelectionReachesTheLiveScreen(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "echo alpha1", "alpha1\r\n")
	surface.terminal.Feed([]byte("zebra-live"))
	for i := 0; i < 8; i++ {
		tester.Frame()
	}

	out, ok := tester.Find("alpha1")
	if !ok {
		t.Fatalf("alpha1 not drawn: %q", tester.Texts())
	}
	live, ok := tester.Find("✦ work ❯ zebra-live")
	if !ok {
		t.Fatalf("the live prompt not drawn: %q", tester.Texts())
	}
	tester.Press(out.X+1, out.Y+out.H/2)
	tester.Move(live.X+live.W-1, live.Y+live.H/2)
	tester.Release(live.X+live.W-1, live.Y+live.H/2)
	tester.Frame()

	got := surface.transcriptSelection.Text()
	want := "alpha1\n✦ work ❯ zebra-live"
	if got != want {
		t.Fatalf("history-to-live selection = %q, want %q", got, want)
	}

	// The live body's menu is the transcript's too: Copy takes the rows the
	// drag crossed, not just the live cells.
	if err := tester.RightClick("✦ work ❯ zebra-live"); err != nil {
		t.Fatalf("right-click the live prompt: %v (texts %v)", err, tester.Texts())
	}
	tester.Frame()
	m := locales.In("en")
	if err := tester.ChooseMenuItem(m.SessionMenuCopy()); err != nil {
		t.Fatalf("Copy in the live menu: %v (menu %v)", err, tester.Menu())
	}
	if clipboard := tester.Clipboard(); clipboard != want {
		t.Fatalf("live menu Copy wrote %q, want %q", clipboard, want)
	}
}

// A selection made while a command runs names the live screen's rows, and the
// block that replaces them draws the same rows of the document: when the
// command ends the selection is carried onto the block's prompt band and
// output, so Copy still returns what the user selected. Before the carry, the
// selection was dropped with the live rows the moment the block took over.
func TestLiveSelectionFollowsItsCommandIntoTheBlock(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	transport.emit("\x1b]133;A\x07\x1b]133;B\x07✦ work ❯ ")
	transport.emit("echo gamma1\r\n")
	transport.emit("\x1b]1337;NetcattyExec;zsh;" +
		base64.StdEncoding.EncodeToString([]byte("/tmp/work")) + ";" +
		base64.StdEncoding.EncodeToString([]byte("echo gamma1")) +
		"\x07\x1b]133;C\x07")
	transport.emit("gamma1\r\n")

	var out ui.Rect
	deadline := time.Now().Add(3 * time.Second)
	for {
		tester.Frame()
		if r, ok := tester.Find("gamma1"); ok {
			out = r
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the running command's output was not drawn: %q", tester.Texts())
		}
		time.Sleep(5 * time.Millisecond)
	}
	tester.Press(out.X+1, out.Y+out.H/2)
	tester.Move(out.X+out.W-1, out.Y+out.H/2)
	tester.Release(out.X+out.W-1, out.Y+out.H/2)
	tester.Frame()
	if got, want := surface.transcriptSelection.Text(), "gamma1"; got != want {
		t.Fatalf("live selection = %q, want %q", got, want)
	}

	// The command ends: its live rows become the block's prompt band and
	// output rows. The selection is the same document range, though the frame
	// that draws it changed.
	transport.emit("\x1b]133;D;0\x07\x1b]133;A\x07\x1b]133;B\x07✦ work ❯ ")
	waitForFinishedTerminalBlock(t, surface, 1)
	for i := 0; i < 8; i++ {
		tester.Frame()
	}
	if got, want := surface.transcriptSelection.Text(), "gamma1"; got != want {
		t.Fatalf("selection after the block replaced the live rows = %q, want %q", got, want)
	}
	// The text alone could come from the selection's saved copy. The carried
	// row is the block's own now: its selection highlight covers the canonical
	// line the block draws.
	key := transcript.Key{Kind: transcript.Output, Owner: 0, Index: 0}
	if _, _, ok := surface.transcriptSelection.Cover(key); !ok {
		t.Fatal("the selection did not move onto the finished block's own output row")
	}
}

// A drag that stays inside one native row selects that row's rendered text:
// the row is a text node of the pane's document, and Copy takes what it shows.
func TestNativeLensRowDragSelectsItsRenderedText(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitNativeCommand(t, surface, transport, tester, 1, "ls -l",
		"total 8\r\n-rw-r--r--  1 m  staff  123 Nov 22 10:00 file-c.txt\r\n")

	row, ok := tester.Find("file-c.txt")
	if !ok {
		t.Fatalf("file-c.txt not drawn by the lens: %q", tester.Texts())
	}
	tester.Press(row.X+1, row.Y+row.H/2)
	tester.Move(row.X+row.W-1, row.Y+row.H/2)
	tester.Release(row.X+row.W-1, row.Y+row.H/2)
	tester.Frame()

	if got := surface.transcriptSelection.Text(); got != "file-c.txt" {
		t.Fatalf("row selection = %q, want the rendered row file-c.txt", got)
	}
}
