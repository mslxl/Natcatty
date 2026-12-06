package sessionui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/locales"
)

// Copy on a native Markdown block puts the source the view was built from on
// the clipboard, markers included: the chord reads the pane's one selection
// and writes what the block's text nodes copy.
func TestCopyChordWritesTheMarkdownSourceSlice(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "A **bold** word\r\n")
	// A notice draws a banner above the flow: the release below lands on it,
	// where no flow handler runs.
	surface.screenNotice = ScreenNoticeSaved
	for i := 0; i < 3; i++ {
		tester.Frame()
	}

	row, ok := tester.Find("A bold word")
	if !ok {
		t.Fatalf("the rendered paragraph is not drawn: %q", tester.Texts())
	}
	tester.Press(row.X+1, row.Y+row.H/2)
	tester.Move(row.X+row.W-1, row.Y+row.H/2)
	tester.Release(row.X+row.W-1, row.Y+row.H/2)
	tester.Frame()

	tester.SetClipboard("untouched")
	tester.Key(liveCopyMods(), ui.KeyC)
	if got, want := tester.Clipboard(), "A **bold** word"; got != want {
		t.Fatalf("the chord wrote %q, want the source slice %q", got, want)
	}
}

// A block switched to Raw copies its canonical lines, not the drawn rows: the
// chord reads the same selection, whose rows carry the block's output.
func TestCopyChordWritesTheRawViewLines(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "- alpha\r\n- beta\r\n")

	if _, ok := tester.Find("alpha"); !ok {
		t.Fatalf("the native row is not drawn: %q", tester.Texts())
	}
	// Switch the block to Raw: its toolbar draws the two views side by side.
	raw, ok := tester.Find("Raw")
	if !ok {
		t.Fatalf("the Raw control is not drawn: %q", tester.Texts())
	}
	tester.ClickAt(raw.X+raw.W/2, raw.Y+raw.H/2)
	tester.Frame()
	if got, want := surface.flow.store.RawLines(surface.flow.store.Snapshot()[0].ID), []string{"alpha", "beta"}; len(got) != len(want) {
		t.Fatalf("raw lines = %q, want %q", got, want)
	}

	first, ok := tester.Find("alpha")
	if !ok {
		t.Fatalf("the raw row is not drawn: %q", tester.Texts())
	}
	last, ok := tester.Find("beta")
	if !ok {
		t.Fatalf("the second raw row is not drawn: %q", tester.Texts())
	}
	tester.Press(first.X+1, first.Y+first.H/2)
	tester.Move(last.X+last.W-1, last.Y+last.H/2)
	tester.Release(last.X+last.W-1, last.Y+last.H/2)
	tester.Frame()

	tester.SetClipboard("untouched")
	tester.Key(liveCopyMods(), ui.KeyC)
	got := tester.Clipboard()
	if !strings.Contains(got, "alpha") || !strings.Contains(got, "beta") {
		t.Fatalf("the chord wrote %q, want both raw lines", got)
	}
	if strings.Contains(got, "total") {
		t.Fatalf("the chord wrote %q, which is not the block's output", got)
	}
}

// The block's own Copy button still writes the command's raw output, whatever
// a selection over the view would copy.
func TestBlockCopyButtonWritesTheRawOutput(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "- alpha\r\n- beta\r\n")

	row, ok := tester.Find("alpha")
	if !ok {
		t.Fatalf("the native row is not drawn: %q", tester.Texts())
	}
	// The bar that carries Copy shows on hover.
	tester.Move(row.X+row.W/2, row.Y+row.H/2)
	tester.Frame()
	button, ok := tester.Find("Copy the raw output")
	if !ok {
		t.Fatalf("the block's Copy button is not drawn: %q", tester.Texts())
	}
	tester.SetClipboard("untouched")
	tester.ClickAt(button.X+button.W/2, button.Y+button.H/2)
	tester.Frame()

	got := tester.Clipboard()
	if got == "untouched" {
		t.Fatal("the Copy button wrote nothing")
	}
	if !strings.Contains(got, "alpha") || !strings.Contains(got, "beta") {
		t.Fatalf("the Copy button wrote %q, want the command's output", got)
	}
	if strings.Contains(got, "**") {
		t.Fatalf("the Copy button wrote %q, which is the rendered source, not the output", got)
	}
}

// The menu's Copy is the same write as the chord.
func TestTranscriptMenuCopiesTheSelectedSource(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "A **bold** word\r\n")

	row, ok := tester.Find("A bold word")
	if !ok {
		t.Fatalf("the rendered paragraph is not drawn: %q", tester.Texts())
	}
	tester.Press(row.X+1, row.Y+row.H/2)
	tester.Move(row.X+row.W-1, row.Y+row.H/2)
	tester.Release(row.X+row.W-1, row.Y+row.H/2)
	tester.Frame()

	tester.RightClickAt(row.X+row.W/2, row.Y+row.H/2)
	tester.Frame()
	m := locales.In("en")
	if err := tester.ChooseMenuItem(m.SessionMenuCopy()); err != nil {
		t.Fatalf("Copy in the transcript menu: %v (menu %v)", err, tester.Menu())
	}
	if got, want := tester.Clipboard(), "A **bold** word"; got != want {
		t.Fatalf("the menu wrote %q, want %q", got, want)
	}
}

// A drag whose release lands above the flow — on the surface's own top edge —
// still ends: the surface sees the release the flow never receives, ends the
// drag, and Copy on select writes the selection once.
func TestCopyOnSelectWritesWhenTheReleaseLandsAboveTheFlow(t *testing.T) {
	surface, transport := newScriptedSurface(t, WithCopyOnSelect(func() bool { return true }))
	tester := ui.NewTester(func(c *ui.Context) { surfaceFrame(c, surface, true) }, 900, 600)
	tester.SetLocale("en")
	for i := 0; i < 4; i++ {
		tester.Frame()
	}
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "A **bold** word\r\n")

	row, ok := tester.Find("A bold word")
	if !ok {
		t.Fatalf("the rendered paragraph is not drawn: %q", tester.Texts())
	}
	tester.SetClipboard("untouched")
	tester.Press(row.X+1, row.Y+row.H/2)
	tester.Move(row.X+row.W-1, row.Y+row.H/2)
	// The surface's own top edge sits above the flow's first row: this
	// release reaches the surface, never the flow.
	tester.Release(row.X+row.W-1, 32)
	tester.Frame()
	tester.Frame()

	if got, want := surface.transcriptSelection.Text(), "A **bold** word"; got != want {
		t.Fatalf("the drag selected %q, want %q", got, want)
	}
	if surface.transcriptSelection.Dragging() {
		t.Fatal("the drag is still open after a release above the flow")
	}
	if got, want := tester.Clipboard(), "A **bold** word"; got != want {
		t.Fatalf("a release above the flow wrote %q, want %q", got, want)
	}
}

// The surface ends a drag the flow never saw end: a release recorded while the
// selection was still dragging closes it on the next build, so the Pane can
// settle it and Copy on select writes once.
func TestSurfaceEndsADragItsFlowDidNotSeeEnd(t *testing.T) {
	surface, transport, tester := newSelectionSurface(t)
	emitPlainCommand(t, surface, transport, tester, 1, "cat NOTES.md", "A **bold** word\r\n")

	row, ok := tester.Find("A bold word")
	if !ok {
		t.Fatalf("the rendered paragraph is not drawn: %q", tester.Texts())
	}
	tester.Press(row.X+1, row.Y+row.H/2)
	tester.Move(row.X+row.W-1, row.Y+row.H/2)
	if !surface.transcriptSelection.Dragging() {
		t.Fatal("the press did not start a drag")
	}
	// The window delivered the release somewhere the flow does not reach.
	surface.dragRelease = true
	tester.Frame()

	if surface.transcriptSelection.Dragging() {
		t.Fatal("the surface left the drag open")
	}
	if got, want := surface.transcriptSelection.Text(), "A **bold** word"; got != want {
		t.Fatalf("the drag selected %q, want %q", got, want)
	}
}
