package appview

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mslxl/natcatty/ui/terminal"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// Copy is two paths in one chord: with a selection it writes the selection to
// the clipboard; with none it is not the terminal's to take, so it writes
// nothing and never reaches the program as Ctrl+C. A program that copies for
// itself does so with OSC 52, not through this chord.
func TestCopyChordCopiesOnlyWithASelection(t *testing.T) {
	conn, term := newProbeTerm(t, "hello world", false)

	eng := lens.NewEngine()
	store := model.NewStore(eng)
	eng.Attach(store)
	var scroll ui.ScrollState
	var follow Follow
	var tr transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{}, Cursor{}, nil, probeHooks(&tr, nil), func(string) {})
	}, 900, 300)
	tester.Frame()

	row, ok := findTextPrefix(tester, "hello world")
	if !ok {
		t.Fatalf("live row not found: %q", tester.Texts())
	}
	y := row.Y + row.H/2
	tester.Press(row.X+1, y)
	tester.Move(row.X+row.W-1, y)
	tester.Release(row.X+row.W-1, y)
	tester.Frame()

	// Both entry points the platform offers are the same Copy: the chord and
	// the Edit menu's command.
	for _, tc := range []struct {
		name string
		send func(*ui.Tester)
	}{
		{"chord", func(tt *ui.Tester) { tt.Key(copyMods(), ui.KeyC) }},
		{"edit menu", func(tt *ui.Tester) { tt.Command("copy") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester.SetClipboard("keep me")
			tc.send(tester)
			tester.Frame()
			if got := tester.Clipboard(); got != "hello world" {
				t.Fatalf("Copy with a selection wrote %q, want %q", got, "hello world")
			}
		})
	}

	// No selection: the chord stays out of the clipboard and out of the
	// program's input.
	tr.Clear()
	tester.SetClipboard("keep me")
	before := conn.Written()
	tester.Key(copyMods(), ui.KeyC)
	tester.Frame()
	if got := tester.Clipboard(); got != "keep me" {
		t.Fatalf("Copy with no selection wrote %q, want the clipboard untouched", got)
	}
	time.Sleep(30 * time.Millisecond)
	if got := conn.Written(); got != before {
		t.Fatalf("Copy with no selection reached the program: added %q", strings.TrimPrefix(got, before))
	}
}

// selectionMenu is the part of the Session's terminal menu the probes read:
// Copy and Select All are always shown, disabled while the surface has no
// action for them (buildTerminalMenu in ui/session).
func selectionMenu(m *ui.Menu, acts MenuActions) {
	copyItem := m.Item("Copy").Disabled(acts.Copy == nil)
	if copyItem.Chosen() && acts.Copy != nil {
		acts.Copy()
	}
	selectAll := m.Item("Select All").Disabled(acts.SelectAll == nil)
	if selectAll.Chosen() && acts.SelectAll != nil {
		acts.SelectAll()
	}
}

// nativeProbeStore is two finished blocks: a plain cell, and a native lens
// view whose canonical raw lines differ from the text it draws.
func nativeProbeStore(t *testing.T) (*model.Store, int) {
	t.Helper()
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "raw", Typed: "raw"})
	store.Append([]byte("\nalpha\n"))
	store.End(0)
	id := store.Begin(model.Cmd{Line: "lens", Typed: "lens"})
	store.Append([]byte("\nbeta-one\nbeta-two\n"))
	store.End(0)
	store.SetNative(id, "test", nil, lens.T("beta rendered"), nil)
	return store, id
}

// A native lens body opens the block's own menu while there is no selection:
// its Copy is the canonical raw output and it offers no Select All. A drag over
// the body makes the transcript selection, and the same right-click then opens
// the transcript's menu, whose Select All takes the whole scrollback.
func TestNativeContextMenuFollowsTheTranscriptSelection(t *testing.T) {
	store, id := nativeProbeStore(t)
	wantRaw := store.RawText(id)
	if wantRaw != "beta-one\nbeta-two" {
		t.Fatalf("the probe's raw output is %q", wantRaw)
	}

	_, term := newProbeTerm(t, "", false)
	eng := lens.NewEngine()
	eng.Attach(store)
	var scroll ui.ScrollState
	var follow Follow
	var tr transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 10}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{Key: "native-menu", Focus: true, Transcript: &tr, Menu: selectionMenu}, func(string) {})
	}, 900, 500)
	tester.Frame()
	tester.Frame()

	body, ok := tester.Find("beta rendered")
	if !ok {
		t.Fatalf("the native view is not drawn: %q", tester.Texts())
	}
	if err := tester.RightClick("beta rendered"); err != nil {
		t.Fatalf("right-click the native view: %v", err)
	}
	tester.Frame()
	if got := strings.Join(tester.Menu(), "|"); got != "Copy|Select All" {
		t.Fatalf("native menu = %q, want Copy|Select All", got)
	}
	if err := tester.ChooseMenuItem("Select All"); err == nil {
		t.Fatal("the native menu offered Select All, which is the transcript's item")
	}
	tester.CloseMenu()

	tester.SetClipboard("keep me")
	if err := tester.RightClick("beta rendered"); err != nil {
		t.Fatalf("right-click the native view: %v", err)
	}
	tester.Frame()
	if err := tester.ChooseMenuItem("Copy"); err != nil {
		t.Fatalf("Copy from the native menu: %v", err)
	}
	if got := tester.Clipboard(); got != wantRaw {
		t.Fatalf("the native menu's Copy wrote %q, want the raw output %q", got, wantRaw)
	}

	// Drag over the native body: the projected lines join the transcript's
	// one selection.
	tester.Press(body.X+1, body.Y+body.H/2)
	tester.Move(body.X+body.W-1, body.Y+body.H/2)
	tester.Release(body.X+body.W-1, body.Y+body.H/2)
	tester.Frame()
	if tr.Empty() {
		t.Fatalf("a drag over the native view made no transcript selection: %q", tester.Texts())
	}

	if err := tester.RightClick("beta rendered"); err != nil {
		t.Fatalf("right-click the selected native view: %v", err)
	}
	tester.Frame()
	if err := tester.ChooseMenuItem("Select All"); err != nil {
		t.Fatalf("the transcript menu's Select All: %v", err)
	}
	tester.Frame()
	if got := tr.Text(); !strings.Contains(got, "alpha") {
		t.Fatalf("Select All from the native view selected %q, want the whole scrollback", got)
	}
}

// Pressing and dragging in a native view selects its text, but the keyboard
// belongs to the live input: a press on the view would otherwise clear MyGo's
// focus id, so the Pane reports the press to the Session (Hooks.Click), which
// asks for the terminal's focus on the next frame. The key typed after the
// drag reaches the program.
func TestDraggingANativeViewKeepsTheKeyboardOnTheTerminalInput(t *testing.T) {
	store, _ := nativeProbeStore(t)
	conn, term := newProbeTerm(t, "PS> ", false)

	eng := lens.NewEngine()
	eng.Attach(store)
	var scroll ui.ScrollState
	var follow Follow
	var tr transcript.Selection
	focused := false
	focusNext := true
	tester := ui.NewTester(func(c *ui.Context) {
		focus := focusNext
		focusNext = false
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 10}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{
				Key:        "native-drag-focus",
				Focus:      focus,
				Transcript: &tr,
				Focused:    func(v bool) { focused = v },
				Click:      func() { focusNext = true },
			}, func(string) {})
	}, 900, 500)
	tester.Frame()
	if !focused {
		t.Fatal("the terminal input did not take the first frame's focus")
	}

	body, ok := tester.Find("beta rendered")
	if !ok {
		t.Fatalf("the native view is not drawn: %q", tester.Texts())
	}
	tester.Press(body.X+1, body.Y+body.H/2)
	tester.Move(body.X+body.W-1, body.Y+body.H/2)
	tester.Release(body.X+body.W-1, body.Y+body.H/2)
	tester.Frame()
	if tr.Empty() {
		t.Fatal("a drag over the native view made no selection")
	}
	if !focused {
		t.Fatal("the drag left the keyboard off the terminal input")
	}

	tester.TypeKey(0, ui.KeyX, "x")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && conn.Written() != "x" {
		time.Sleep(time.Millisecond)
	}
	if got := conn.Written(); got != "x" {
		t.Fatalf("typing after the drag reached %q, want x", got)
	}
}

// The live input is the terminal's one focusable: it holds the keyboard, a
// typed key reaches the program through the text client, and an input method's
// composition is committed to the program as its text. The selection work
// done on the flow must not take any of that away.
func TestTerminalInputTakesFocusAndTypes(t *testing.T) {
	conn, term := newProbeTerm(t, "PS> ", false)

	eng := lens.NewEngine()
	store := model.NewStore(eng)
	eng.Attach(store)
	var scroll ui.ScrollState
	var follow Follow
	client := NewInputClient(func(b []byte) { term.Send(b) })
	focused := false
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 10}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
			Hooks{
				Key:       "terminal-input-focus",
				Focus:     true,
				TextInput: client,
				Focused:   func(v bool) { focused = v },
			}, func(string) {})
	}, 900, 400)
	tester.Frame()
	if !focused {
		t.Fatal("the terminal input did not take focus")
	}

	tester.TypeKey(0, ui.KeyX, "x")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && conn.Written() != "x" {
		time.Sleep(time.Millisecond)
	}
	if got := conn.Written(); got != "x" {
		t.Fatalf("typing reached %q, want x", got)
	}

	if !takesPlatformTextInput {
		// These platforms send the layout's characters as InputText, which
		// the handler forwards directly; the Pane declares no text-input
		// client, so there is no composition to commit.
		return
	}
	tester.Compose("にほ", 2)
	if got := client.Marked(); got != "にほ" {
		t.Fatalf("the composition in force = %q, want にほ", got)
	}
	tester.Type("日本")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && conn.Written() != "x日本" {
		time.Sleep(time.Millisecond)
	}
	if got := conn.Written(); got != "x日本" {
		t.Fatalf("the composition commit reached %q, want x日本", got)
	}
	if got := client.Marked(); got != "" {
		t.Fatalf("the composition survived its commit: %q", got)
	}
}

// newProbeTerm builds the live screen the regression probes read: one row of
// text, and the program's mouse reporting state when report is set.
func newProbeTerm(t *testing.T, text string, report bool) (*nopConn, *terminal.Terminal) {
	t.Helper()
	conn := newNopConn()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
	if err != nil {
		t.Skipf("the terminal plugin is unavailable here: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Resize(40, 6)
	if report {
		text += "\x1b[?1000h\x1b[?1006h"
	}
	term.Feed([]byte(text))
	return conn, term
}

// waitWritten waits until the program received a write matching want.
func waitWritten(t *testing.T, conn *nopConn, want func(string) bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !want(conn.Written()) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: program received %q", what, conn.Written())
		}
		time.Sleep(time.Millisecond)
	}
}

// probeHooks builds the hooks a probe Pane needs: a transcript selection, or
// the bare Pane's live-cell selection, and the keyboard on the live input.
func probeHooks(tr *transcript.Selection, live *Selection) Hooks {
	hooks := Hooks{Key: "selection-regression", Focus: true}
	if tr != nil {
		hooks.Transcript = tr
	}
	if live != nil {
		hooks.Selection = live
	}
	return hooks
}

// A program that reports the mouse takes the pointer for itself: a drag over
// the live text starts no selection and the press and release reach the
// program. Both the transcript's one selection and the bare Pane's cell
// selection obey the gate.
func TestProgramMouseReportingTakesADrag(t *testing.T) {
	for _, tc := range []struct {
		name       string
		transcript bool
	}{
		{"transcript selection", true},
		{"live cell selection", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, term := newProbeTerm(t, "hello world", true)

			eng := lens.NewEngine()
			store := model.NewStore(eng)
			eng.Attach(store)
			var scroll ui.ScrollState
			var follow Follow
			var tr transcript.Selection
			var live Selection
			hooks := probeHooks(nil, &live)
			if tc.transcript {
				hooks = probeHooks(&tr, nil)
			}
			tester := ui.NewTester(func(c *ui.Context) {
				Pane(c, store, eng, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
					nil, Bell{Col: -1, Row: -1}, Tail{}, Cursor{}, nil, hooks, func(string) {})
			}, 900, 300)
			tester.Frame()

			row, ok := findTextPrefix(tester, "hello world")
			if !ok {
				t.Fatalf("live row not found: %q", tester.Texts())
			}
			y := row.Y + row.H/2

			// ?1000 reports the press and the release (not the moves), so two
			// reports is the whole drag.
			tester.Press(row.X+1, y)
			tester.Move(row.X+row.W-1, y)
			tester.Release(row.X+row.W-1, y)
			waitWritten(t, conn, func(s string) bool {
				return strings.Count(s, "\x1b[<0;") >= 2
			}, "the drag's mouse report")

			if tc.transcript {
				if !tr.Empty() {
					t.Fatalf("a drag with mouse reporting on selected %q", tr.Text())
				}
			} else if !live.Empty() {
				a, b := live.Bounds()
				t.Fatalf("a drag with mouse reporting on selected %+v..%+v", a, b)
			}
		})
	}
}

// Shift is the terminal's own selection gesture, so it skips the program's
// mouse report and selects text instead. The Tester's Press, Move and Release
// carry no modifiers (only ClickAtWith does), so the drag's anchor is placed
// before the program claims the mouse and the Shift press at the far end
// extends it: a Shift press and a drag end up at the same transcript calls,
// and the program hears none of it.
func TestShiftSelectsWhileAProgramReportsTheMouse(t *testing.T) {
	conn, term := newProbeTerm(t, "hello world", false)

	eng := lens.NewEngine()
	store := model.NewStore(eng)
	eng.Attach(store)
	var scroll ui.ScrollState
	var follow Follow
	var tr transcript.Selection
	tester := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, eng, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{}, Cursor{}, nil, probeHooks(&tr, nil), func(string) {})
	}, 900, 300)
	tester.Frame()

	row, ok := findTextPrefix(tester, "hello world")
	if !ok {
		t.Fatalf("live row not found: %q", tester.Texts())
	}
	y := row.Y + row.H/2

	// The press starts the selection while the program has no mouse claim.
	tester.Press(row.X+1, y)
	term.Feed([]byte("\x1b[?1000h\x1b[?1006h"))
	tester.Frame()
	before := conn.Written()

	// The Shift press now extends the drag to the far cell; a plain press
	// would have been reported to the program and left the selection alone.
	tester.ClickAtWith(ui.Shift, row.X+row.W-1, y)
	tester.Frame()

	if got := tr.Text(); got != "hello world" {
		t.Fatalf("Shift drag selected %q, want %q", got, "hello world")
	}
	time.Sleep(30 * time.Millisecond)
	if got := conn.Written(); got != before {
		t.Fatalf("a Shift drag reached the program: added %q", strings.TrimPrefix(got, before))
	}
}
