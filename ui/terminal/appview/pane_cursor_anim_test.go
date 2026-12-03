package appview

// Headless checks for the Pane's cursor animation (ticket 07, layer B). The
// animation is advanced in the build, so each test drives the frame clock with
// ui.Tester.Advance and reads the red band the cursor paints. Only the cursor
// (and its VFX, which take its colour) is red in these tests.

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/terminal/cursoranim"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
)

// newAnimPaneTerminal builds a terminal holding text at a 40x8 grid, or skips
// when the native plugin is unavailable.
func newAnimPaneTerminal(t *testing.T, text string) *terminal.Terminal {
	t.Helper()
	term, err := terminal.New(terminal.Options{Conn: newNopConn(), Scrollback: 64 << 10})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Resize(40, 8)
	term.Feed([]byte(text))
	return term
}

// animPaneTester builds one live Pane with a red block cursor and the given
// animation state (nil keeps the static path). The cursor never blinks, so the
// only thing that hides it is the animation itself.
func animPaneTester(t *testing.T, term *terminal.Terminal, anim *cursoranim.State) *ui.Tester {
	t.Helper()
	return animPaneTesterWith(t, term, anim, nil)
}

// animPaneTesterWith builds the same pane with an optional text-input client,
// so a test can put the system's composition in force.
func animPaneTesterWith(t *testing.T, term *terminal.Terminal, anim *cursoranim.State, textInput ui.TextInputClient) *ui.Tester {
	t.Helper()
	eng := lens.NewEngine()
	store := model.NewStore(eng)
	eng.Attach(store)
	var scroll ui.ScrollState
	var follow Follow
	var blinkStart time.Time
	return ui.NewTester(func(c *ui.Context) {
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 8}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{},
			Cursor{
				Style:      terminal.CursorBlock,
				Color:      ui.RGBA(255, 0, 0, 1),
				BlinkStart: &blinkStart,
				Focused:    true,
			},
			nil, Hooks{CursorAnim: anim, TextInput: textInput}, func(string) {})
	}, 900, 300)
}

// cursorBand returns the red cursor band on the row closest to wantY, and its
// horizontal range, using the package's existing red helpers.
func cursorBand(img *image.RGBA, minX, wantY int) (left, right float32, top, bottom int, ok bool) {
	top, bottom, ok = cursorBandNear(img, minX, wantY)
	if !ok {
		return 0, 0, 0, 0, false
	}
	left, right = cursorXRange(img, top, bottom, minX)
	return left, right, top, bottom, true
}

// TestPaneCursorAnimationAdvancesAndSettles feeds a cursor move and checks that
// the red band is strictly between the old and new cells partway through the
// animation, then lands on the target cell once it settles.
func TestPaneCursorAnimationAdvancesAndSettles(t *testing.T) {
	term := newAnimPaneTerminal(t, "PROMPT> ")
	anim := new(cursoranim.State)
	opts := cursoranim.DefaultOptions()
	opts.AnimationLength = 150 * time.Millisecond
	opts.TrailSize = 0 // every corner moves together: a clean band to measure
	anim.SetOptions(opts)
	tester := animPaneTester(t, term, anim)

	// The first frame snaps the cursor to its cell, so the at-rest overlay is
	// what paints it.
	tester.Frame()
	rect, ok := findTextPrefix(tester, "PROMPT>")
	if !ok {
		t.Fatalf("the prompt row is not drawn: %q", tester.Texts())
	}
	cellW, cellH := CellSize()
	if cellW <= 0 || cellH <= 0 {
		t.Fatal("the live cells were not measured")
	}
	startLeft, _, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y))
	if !ok {
		t.Fatalf("no cursor is drawn on the prompt row at (%.1f,%.1f)", rect.X, rect.Y)
	}
	wantStart := float32(rect.X) + 8*cellW
	if startLeft < wantStart-2 || startLeft > wantStart+2 {
		t.Fatalf("the initial cursor is not at column 8: left %.1f, want %.1f", startLeft, wantStart)
	}

	// Move the cursor to column 0 on the same row.
	term.Feed([]byte("\x1b[1;1H"))
	tester.Advance(75 * time.Millisecond)
	midLeft, _, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y))
	if !ok {
		t.Fatalf("no cursor is drawn partway through the move")
	}
	targetLeft := float32(rect.X)
	if midLeft <= targetLeft+1 {
		t.Fatalf("the cursor already sits at the target at half the move: left %.1f, target %.1f", midLeft, targetLeft)
	}
	if midLeft >= startLeft-2*cellW {
		t.Fatalf("the cursor has not advanced from its old cell at half the move: left %.1f, start %.1f", midLeft, startLeft)
	}

	tester.Advance(400 * time.Millisecond)
	endLeft, endRight, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y))
	if !ok {
		t.Fatalf("no cursor is drawn after the move settled")
	}
	if endLeft < targetLeft-2 || endLeft > targetLeft+2 {
		t.Fatalf("the cursor did not settle at column 0: left %.1f, want %.1f", endLeft, targetLeft)
	}
	if got := endRight - endLeft + 1; got < cellW-2 || got > cellW+2 {
		t.Fatalf("the settled cursor width is %.0f, want %.0f", got, cellW)
	}
}

// TestPaneWideCursorBlockSpansTwoCells puts the cursor on a wide character and
// checks its block is two cells wide.
func TestPaneWideCursorBlockSpansTwoCells(t *testing.T) {
	term := newAnimPaneTerminal(t, "你\x1b[1;1H")
	anim := new(cursoranim.State)
	anim.SetOptions(cursoranim.DefaultOptions())
	tester := animPaneTester(t, term, anim)
	tester.Frame()

	rect, ok := findTextPrefix(tester, "你")
	if !ok {
		t.Fatalf("the wide-character row is not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	left, right, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y))
	if !ok {
		t.Fatalf("no cursor is drawn on the wide-character row")
	}
	if want := float32(rect.X); left < want-2 || left > want+2 {
		t.Fatalf("the wide cursor does not start at the cell: left %.1f, want %.1f", left, want)
	}
	if got := right - left + 1; got < 2*cellW-2 || got > 2*cellW+2 {
		t.Fatalf("the wide cursor block is %.0f wide, want two cells (%.0f)", got, 2*cellW)
	}
}

// TestPaneCursorVFXAppearsAndExpires turns on the sonicboom highlight, moves the
// cursor, and checks red ink beyond the cursor block appears during the burst
// and is gone after its lifetime.
func TestPaneCursorVFXAppearsAndExpires(t *testing.T) {
	term := newAnimPaneTerminal(t, "PROMPT> ")
	anim := new(cursoranim.State)
	opts := cursoranim.DefaultOptions()
	opts.AnimationLength = 150 * time.Millisecond
	opts.VfxModes = []cursoranim.Mode{cursoranim.ModeSonicboom}
	anim.SetOptions(opts)
	tester := animPaneTester(t, term, anim)
	tester.Frame()

	term.Feed([]byte("\x1b[1;1H"))
	tester.Advance(120 * time.Millisecond)
	burst := redishPixels(tester.Image())

	tester.Advance(600 * time.Millisecond)
	settled := redishPixels(tester.Image())

	if burst <= settled+100 {
		t.Fatalf("the sonicboom burst did not paint beyond the settled cursor: burst %d, settled %d", burst, settled)
	}
}

// redishPixels counts pixels tinted by the cursor's red, including the VFX
// which blend over the background at their alpha. The pure cursor is red; the
// background is not.
func redishPixels(img *image.RGBA) int {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			off := img.PixOffset(x, y)
			r, g, bl := int(img.Pix[off]), int(img.Pix[off+1]), int(img.Pix[off+2])
			if r > 100 && r > g+40 && r > bl+40 {
				n++
			}
		}
	}
	return n
}

// TestPaneCursorHiddenDuringIMEComposition checks that a system composition
// hides the cursor and its VFX, and that the cursor returns once the mark is
// committed or cancelled.
func TestPaneCursorHiddenDuringIMEComposition(t *testing.T) {
	term := newAnimPaneTerminal(t, "PROMPT> ")
	anim := new(cursoranim.State)
	anim.SetOptions(cursoranim.DefaultOptions())
	client := NewInputClient(func([]byte) {})
	tester := animPaneTesterWith(t, term, anim, client)
	tester.Frame()

	rect, ok := findTextPrefix(tester, "PROMPT>")
	if !ok {
		t.Fatalf("the prompt row is not drawn: %q", tester.Texts())
	}
	if _, _, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y)); !ok {
		t.Fatal("no cursor is drawn before the composition starts")
	}

	client.SetMarkedText(nil, "にほん", ui.TextInputRange{Start: 0, End: 3})
	tester.Frame()
	if _, _, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y)); ok {
		t.Fatal("the cursor is still drawn while the input method composes")
	}

	client.UnmarkText()
	tester.Frame()
	if _, _, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y)); !ok {
		t.Fatal("the cursor did not return after the composition ended")
	}
}

// TestPaneCursorWithoutAnimationStaysStatic checks the anim == nil path: a
// moved cursor is at its new cell on the very next frame, with no interpolation
// and no stretched band.
func TestPaneCursorWithoutAnimationStaysStatic(t *testing.T) {
	term := newAnimPaneTerminal(t, "PROMPT> ")
	tester := animPaneTester(t, term, nil)
	tester.Frame()

	rect, ok := findTextPrefix(tester, "PROMPT>")
	if !ok {
		t.Fatalf("the prompt row is not drawn: %q", tester.Texts())
	}
	cellW, _ := CellSize()
	term.Feed([]byte("\x1b[1;1H"))
	tester.Frame()

	left, right, _, _, ok := cursorBand(tester.Image(), int(rect.X)-2, int(rect.Y))
	if !ok {
		t.Fatal("no cursor is drawn after the move")
	}
	if want := float32(rect.X); left < want-2 || left > want+2 {
		t.Fatalf("the static cursor did not jump to column 0: left %.1f, want %.1f", left, want)
	}
	if got := right - left + 1; got < cellW-2 || got > cellW+2 {
		t.Fatalf("the static cursor width is %.0f, want %.0f", got, cellW)
	}
}
