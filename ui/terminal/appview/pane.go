// Package appview lays the window out the way Terminal does: the terminal's own screen
// is replayed from the plugin's snapshot into ordinary rows, so command cells and
// terminal lines live in one scroll space instead of a terminal pane plus a block
// pane. Terminal draws its own grid for the same reason.
package appview

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mslxl/natcatty/ui/terminal"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/blockview"
	"github.com/mslxl/natcatty/ui/terminal/cursoranim"
	"github.com/mslxl/natcatty/ui/terminal/effects"
	"github.com/mslxl/natcatty/ui/terminal/lensview"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// Size is the live grid: the terminal is resized to it, and its snapshot is replayed
// at the same size so cursor addressing lands where the program meant it.
type Size struct{ Cols, Rows int }

// Hooks keep application-specific terminal behavior attached while the pane
// owns the visible grid. They are deliberately small: the pane still handles
// VT input, mouse reporting, scrolling and URL hit testing itself.
type Hooks struct {
	// FrameCache caches the live screen's replay across frames. The Pane is
	// rebuilt every frame; without it, a steady frame re-parses the tail and
	// a scrolled-back terminal's frame still costs the same as new output.
	// Nil keeps the uncached path.
	FrameCache *FrameCache
	Input      func(ui.InputEvent) bool
	Drag       func(bool)
	Drop       func([]string)
	// Focused reports whether the live input element held the keyboard after
	// this Pane was built. The Session uses it to distinguish an async flow
	// rebuild from an intentional focus change to Compose or a menu.
	Focused func(bool)
	// OwnView reports, every frame, whether it was drawn by the terminal's own
	// view rather than the pane's cell grid (see Images), and whether the
	// replay is a full-screen program's alternate screen. That view sizes the
	// terminal to its own box, so nothing else may size it too, and leaving
	// the screen is when the pictures that asked for it are done.
	OwnView func(pictures, alt bool)
	// Images reports that the running full-screen program draws pictures with
	// the graphics protocol. A terminal snapshot holds text alone, so the pane's
	// cell grid can replay a program's screen but never its pictures: a program
	// that placed one is drawn with the terminal's own view instead. Other
	// full-screen programs keep the cell grid, with the pane's selection,
	// scrolling and mouse handling.
	Images bool
	// Key identifies the live terminal container across frames and terminal
	// recreation (for example Resume). A stable key keeps the text-input
	// element's focus when the flow inserts a finished command block.
	Key any
	// Click is called when the pointer goes down on a finished command's row
	// or block. A Lens body is a projection, not a text scope, and MyGo clears
	// its focus id on a press that no control takes; Terminal's flow is still
	// the shell's input surface, so the Session requests the terminal's focus
	// again. The block still selects text and its buttons still work.
	Click func()
	// Menu adds the application's items to every context menu the Pane opens:
	// the live screen, blank space, finished blocks, raw cells and Lens
	// bodies. acts holds the selection commands for the surface the menu was
	// opened over: the live cells, the transcript rows, or a Lens block's
	// canonical output. Copy is nil when the surface has nothing to copy, and
	// the application shows it disabled (see MenuActions). Nil shows no menu.
	Menu func(m *ui.Menu, acts MenuActions)
	// Focus requests the one frame in which the Pane should take keyboard
	// focus. A steady frame leaves focus with controls such as Compose.
	Focus bool
	// Refocus repairs a retained terminal whose input node lost focus while
	// the active pane was rebuilt (for example when a Lens row is inserted).
	// It is only consulted when the node was focused on the previous frame;
	// another control that intentionally took focus therefore keeps it.
	Refocus bool
	// KeepFocus preserves an already focused terminal on every frame. The
	// current box's logical focus is checked before requesting it, so a click
	// into Compose or another control is respected. FocusWithin deliberately
	// does not include native window focus: the logical owner must survive a
	// temporary window blur so the window-focus callback can restore input.
	// Focus() only updates MyGo's in-memory focus id; it does not call the
	// native window focus API.
	KeepFocus bool
	// Pressed, when set, is armed by any pointer press inside the Pane, before
	// the handlers decide what to do with it. The caller reads it on the next
	// frame: a press that did not land in a text input hands the keyboard back
	// to the terminal, whichever element took the press.
	Pressed *bool
	// TextInput is the terminal's connection to the system's input methods: a
	// committed composition is text the program reads, and a marked one is
	// only drawn by the system's candidate window. It must stay the same
	// pointer across frames, because MyGo ends a composition when the client
	// changes, and it should send through whatever terminal is attached now
	// (Resume replaces it). See takesPlatformTextInput for why a terminal
	// declares text input at all.
	TextInput ui.TextInputClient
	// Selection is the live screen's text selection, dragged with the pointer
	// and copied with the platform's Copy gesture. The caller owns it because
	// the Pane is rebuilt every frame. It is nil when the caller offers no
	// selection.
	Selection *Selection
	// Transcript is the one selection over the finished scrollback: startup
	// rows, every finished command's prompt band and captured output, in flow
	// order. A drag that starts in one command's output can end in another's,
	// and Copy reads the same canonical rows. The caller owns it because the
	// Pane is rebuilt every frame; nil leaves the rows unselectable.
	Transcript *transcript.Selection
	// CopyOnSelect writes the transcript's selection through the Pane's
	// onCopy when a drag ends. It never writes while the drag moves, and a
	// click or an empty selection writes nothing. Off leaves the clipboard to
	// the Copy chord and the menus.
	CopyOnSelect bool
	// OpenLink is asked to open the link a Command+click names in the live
	// screen: an OSC 8 hyperlink, a URL printed as text, or a printed file
	// path. It returns whether it took the link. A URL it declines opens in
	// the system's browser; a file path it declines opens nothing, as
	// Terminal's Options.OpenLink leaves paths to the app. Nil opens every
	// URL and no path.
	OpenLink func(link string, path bool) bool
	// Hover is the link Command is held over in the live screen. The caller
	// owns it because the Pane is rebuilt every frame: the Pane writes it as
	// the pointer moves and reads it to underline the link. Nil keeps the
	// underline off and nothing else.
	Hover *Hover
	// PromptRows returns the rows the shell drew for a finished block's prompt
	// and its echoed input, exactly as the live grid had them (see PromptRows
	// above). The flow captures them at the command's OSC 133;C mark, so a
	// block's prompt is the shell's own — any PS1, starship or powerlevel10k —
	// not one this app draws. Nil, or nil rows for a block, falls back to the
	// typed line alone; a prompt is never invented.
	PromptRows func(blockID int) [][]ui.Span
	// PromptAnchor returns the absolute replay row where a finished block's
	// prompt run starts, the OSC 133;B boundary the rows above were captured
	// from. The live screen drew those same rows at that row while the command
	// ran, so the Pane hands the row to the transcript, which carries a
	// selection made there onto the block's own rows (see
	// transcript.Selection.CarryLive). ok is false when the row has scrolled out
	// of the replay or was never recorded. Nil keeps a live selection from
	// following its command into the block.
	PromptAnchor func(blockID int) (row int, ok bool)
	// Viewport reports the room this Pane's live screen was laid out in: its
	// own flow's content box, measured in this frame from this Pane's scroll.
	// The caller keeps it per Pane and computes the grid from it (see
	// GridFor); it is never a package-level value a sibling can overwrite.
	Viewport func(w, h float32)
	// LiveAnchor receives where the live grid and its cursor row are, in
	// window coordinates, every frame. The caller owns it because the Pane is
	// rebuilt every frame, and reads it one frame behind — the same lag every
	// layout consumer works with. An overlay anchored at the cursor (the
	// autocomplete popup) cannot derive the position itself: the grid sits
	// below the flow's finished blocks, it renders only the live tail rather
	// than the terminal's whole screen, and the scroll container moves it —
	// three offsets no screen-row arithmetic can reconstruct. The Pane draws
	// the rows, so it is the one component that knows where they are. Nil
	// records nothing.
	LiveAnchor *LiveAnchor
	// CursorAnim is the persistent cursor animation state the Pane advances
	// each frame. The caller owns it because the Pane is rebuilt every frame;
	// nil keeps the static cursor path (the replay reverses the cell and the
	// static box paints it), which is what an inert copy and a Pane without a
	// terminal use.
	CursorAnim *cursoranim.State
	// CursorAnimSnap is the caller-owned one-shot snap request. The caller sets
	// it (through this pointer) for a frame that must snap — a resize, a font
	// change, alt-screen or focus changes and so on — and clears it after the
	// Pane has been built. Nil never snaps beyond the animation's own rules.
	CursorAnimSnap *bool
}

// LiveAnchor is where the live grid's box and cursor row are in the window,
// as the previous frame laid them out. Grid is the rounded background's
// border box; CursorRow is the row the cursor is on. Both are visual
// positions — the scroll container's offset is already in them — so an
// overlay can anchor at them directly.
type LiveAnchor struct {
	Grid      ui.Rect
	CursorRow ui.Rect
	HasCursor bool
}

// MenuActions are the selection commands of the surface a context menu opened
// over, at the time it was built. The Pane supplies them from the frame it was
// showing. Copy is nil when nothing can be copied, and SelectAll is nil when
// the surface has no whole to select (a native Lens projection copies raw but
// has no text selection of its own).
type MenuActions struct {
	// Live marks a menu that offers the terminal's Copy and Select All items,
	// as opposed to a menu with only the application's commands. A native
	// Lens body uses it for Copy alone: its view is a projection, so only the
	// block's raw output is canonical.
	Live         bool
	HasSelection bool
	Copy         func()
	SelectAll    func()
}

// Hover is the link the pointer with Command held rests over: what the link
// opens, whether it is a file path, and the cells' rectangle in DIPs relative
// to the Pane. A zero Hover is no link.
type Hover struct {
	Link string
	Path bool
	At   ui.Rect
}

// Cursor describes the application cursor preference that the native terminal
// widget normally paints for us. The self-drawn grid needs the same information.
type Cursor struct {
	Style terminal.CursorStyle
	Color ui.Color
	Blink bool
	// Wide reports that the cursor cell starts a wide character, so a block
	// cursor covers two cells. The Pane fills it from the replay grid; a caller
	// need not set it.
	Wide bool
	// BlinkStart anchors the blink phase. The caller owns it because the Pane
	// is rebuilt every frame; Live writes the current frame's time through the
	// pointer when the cursor moved or changed shape, so the blink restarts
	// from the new cell. A nil pointer (or a zero value) keeps the cursor
	// steady.
	BlinkStart *time.Time
	// Focused reports whether the live input holds the keyboard. An unfocused
	// cursor snaps instead of animating; the moving layer strokes a block
	// hollow if it ever does move.
	Focused bool
}

// Pane draws one flow: each finished command's prompt line and block (or, for a
// command no lens claimed, plain cells), then the live screen as the last thing
// in the scroll.
// flowPadY is the flow's vertical margin inside the scroll container. It is
// the scroll element's padding, so it frames the viewport rather than adding
// to what is scrolled: a viewport with nothing to scroll reports MaxY 0.
const flowPadY = 10

func Pane(c *ui.Context, store *model.Store, engine *lens.Engine, term *terminal.Terminal, size Size, images []lens.Image, scroll *ui.ScrollState, followState *Follow, ripple *effects.Ripple, bell Bell, tail Tail, cursor Cursor, theme *terminal.Theme, hooks Hooks, onCopy func(string)) ui.Element {
	epoch := store.Epoch()
	blocks := store.Snapshot()
	if len(blocks) > 0 {
		last := &blocks[len(blocks)-1]
		if _, ok := last.Native.(lens.ProgressLog); ok && !last.Exited {
			tail.RunningHasView = true
			tail.progressLog = true
		}
	}
	// Measure the cell before anything is built: the rows, the cursor and the
	// pointer all use it, and MeasureText lays the text out in this same frame.
	measureCell(c)
	// The transcript is rebuilt from the rows this frame draws; the selection
	// itself survives, so it keeps painting and copying across frames.
	if hooks.Transcript != nil {
		hooks.Transcript.Reset(cellWidth)
	}
	// Replay the live screen once, before the layout: a full-screen program
	// that placed a picture is drawn by the terminal's own view (see Live), and
	// that view paints the program's background itself. The flow's padding ring
	// would leave a strip of the pane's colour around it, so the program gets
	// the whole pane instead.
	// The replay is parsed without the cursor painted: whether the destination
	// cell is reversed depends on the animation (a moving cursor must not leave
	// a reversed ghost there), and the animation needs the cursor's cell and
	// shape first. Live decides the inversion after it advances the animation.
	showCursor := cursorBlinkLit(c, cursor)
	frame := hooks.FrameCache.Frame(term, size, false, cursor, theme)
	pictures := frame.AltScreen() && frame.sc != nil && hooks.Images
	// The position is read when the scroll element is built, so the follow decision
	// has to be made before it (MyGo applies a written Y at that frame's layout).
	cleared := followState.resetAfterClear(epoch)
	if cleared {
		if scroll != nil {
			scroll.Y = scroll.MaxY
		}
		if hooks.Selection != nil {
			hooks.Selection.Clear()
		}
		if hooks.Transcript != nil {
			hooks.Transcript.Clear()
		}
		if hooks.Hover != nil {
			*hooks.Hover = Hover{}
		}
	}
	pinned := followState.Update(scroll)
	// A command no lens claims draws cells where the live grid's rows were. They take
	// the grid's measured row height, the same cell every live row has.
	blockview.CellRowHeight = cellHeight
	blockview.CellWidth = cellWidth
	// The flow's breathing room belongs to the scroll container, not to the
	// content it scrolls. With it on the inner column the content was always
	// 20 DIP taller than the viewport, even for a single prompt: the flow
	// could scroll nowhere yet showed a scrollbar and, worse, the pinned end
	// (MaxY) and the offset the layout allowed disagreed by those 20 DIP, so
	// Follow decided the reader had scrolled up and stopped following the
	// live tail.
	// A full-screen program draws its own screen, background included. Keeping
	// the flow's vertical margin around it left a strip of the pane's colour
	// above and below the program's (yazi's black), so that view gets the whole
	// pane and the scroll drops the margin.
	s := ui.Scroll(c).Grow(1).FillWidth()
	if !pictures {
		s = s.PaddingY(flowPadY)
	}
	if scroll != nil {
		s = s.TrackScroll(scroll)
	}
	// A left press without Shift anywhere in the flow ends the scrollback's
	// selection. An observer runs outermost first, before the nearest handler:
	// a press on a transcript row clears the old selection and then starts the
	// new one, while a press on a Lens projection or on blank space leaves none
	// behind. Shift extends the selection in hand instead, as it does in the
	// live grid's own handler.
	// A release ends a drag the flow followed itself (see the pointer poll
	// below), wherever inside the flow it lands. Copy on select is not written
	// here: the frame settles the ended drag, so a release no handler saw ends
	// it too (see the Settle call at the end of the build).
	scrollX, scrollY := s.LocalToWindow(0, 0)
	s.ObserveInput(func(ev ui.InputEvent) {
		// Every press inside the Pane is reported, including the ones an inner
		// handler consumes: a press that leaves the keyboard on a control which
		// takes no text is repaired by the caller on the next frame.
		if hooks.Pressed != nil && ev.Kind == ui.InputPointerDown {
			*hooks.Pressed = true
		}
		if hooks.Transcript == nil {
			return
		}
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0 && ev.Mods&ui.Shift == 0 && !hooks.Transcript.Dragging():
			hooks.Transcript.Clear()
		case ev.Kind == ui.InputPointerUp && ev.Button == 0 && hooks.Transcript.Dragging():
			x, y := scrollX+ev.X, scrollY+ev.Y
			// The release ends the drag where the last move left the caret.
			// It does not move the caret itself: a release the window clamps
			// to the edge would otherwise snap the selection to the nearest
			// row — one the user never pointed at — and a release outside the
			// flow must leave the text the user saw standing.
			hooks.Transcript.Pointer(ev, x, y)
		}
	})
	// The flow's scroll is the innermost input handler for the finished
	// command rows (the live box below has its own handler), so a press on a
	// block reaches this before the widget asks about its click. Report it
	// and leave the event alone: the block still selects and its buttons still
	// work, and the Session gives the keyboard back to the shell.
	if hooks.Click != nil {
		s.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				hooks.Click()
			}
			return false
		})
	}
	// Every surface the application owns opens the same terminal menu. The
	// flow itself is the fallback for blank space between and around blocks:
	// it offers the live screen's Copy and Select All like the grid, so the
	// menu reads the same wherever the right-click lands. Finished blocks
	// attach their own form (the transcript's selection, or a native body's
	// canonical output); this one covers the chrome around them.
	var textMenu func(*ui.Menu)
	if hooks.Menu != nil {
		textMenu = func(m *ui.Menu) { hooks.Menu(m, MenuActions{}) }
		acts := liveMenuActions(c, frame, hooks)
		s = s.ContextMenu(func(m *ui.Menu) { hooks.Menu(m, acts) })
	}
	// The viewport is the scroll's content box: its padding is the flow's
	// margin, outside the part the content is measured against. Measuring the
	// border box here made the live grid one row taller than the space that
	// exists, which put the last row (where the prompt and the typed line sit)
	// below the flow's reachable end.
	var viewport ui.Rect
	if r := s.LayoutBounds(); r.W > 0 {
		if pictures {
			// The program's view paints its own background: it is the whole
			// scroll box, margins included, so that background reaches the
			// pane's edges.
			reportViewport(hooks, r.W, r.H-2*flowPadY)
			viewport = r
		} else if r.H > 2*flowPadY {
			reportViewport(hooks, r.W, r.H-2*flowPadY)
			viewport = ui.Rect{X: r.X, Y: r.Y + flowPadY, W: r.W, H: r.H - 2*flowPadY}
		}
	}
	var wave PaneWave
	s.Children(func() {
		// Keep the live terminal as the viewport-sized last child. Without a
		// finite height on this flow column, the self-drawn input box shrinks to
		// the prompt's rows; clicking the empty terminal area then lands outside
		// the focusable element and the next key appears to be lost.
		col := ui.Column(c).Gap(flowBlockGap).FillHeight()
		if !pictures {
			col = col.PaddingX(flowPadY)
		}
		col.Children(func() {
			// Finished blocks are the flow's record of the terminal, so they
			// stay even when a width change forgets the prompt boundary: the
			// reflow renames every row, but it does not remove the commands
			// already in the store. Gating the blocks on the boundary made the
			// whole flow vanish on every width change until the shell managed
			// to report a fresh OSC 133;B.
			//
			// Raw mode is the exception: there the screen itself is the record
			// and the blocks are not drawn at all (Surface leaves ShowHistory
			// false). A running command that already shows its lens view is
			// the other case: tailFrom crops it to the cursor row without a
			// boundary, so its block can be drawn while the boundary is
			// missing too. A full-screen program's alternate screen replaces
			// the whole terminal: the blocks record the main screen and must
			// not share the pane with the program, which needs all of it.
			renderHistory := !frame.AltScreen() &&
				(tail.ShowHistory || tail.PromptRowKnown || (tail.Running != "" && tail.RunningHasView))
			// Live needs to know the blocks above it are drawn: with no prompt
			// row it must not replay the rows those blocks already show. No
			// blocks means no history to crop against: the live screen stays
			// whole, as in a plain terminal.
			tail.ShowHistory = renderHistory && len(blocks) > 0
			startupEnd := 0
			if tail.Startup.sum != 0 {
				hasCommandBlocks := renderHistory && len(blocks) > 0 &&
					(len(blocks) > 1 || blocks[0].Exited || blocks[0].Native != nil)
				if !hasCommandBlocks && !tail.ScreenCleared {
					// Until a block replaces rows, startup output and the
					// prompt are contiguous in the live grid.
					tail.PromptRowKnown = false
				} else {
					startupEnd = tail.Startup.end(frame, liveStart(frame, tail))
				}
			}
			// The captured prompt rows were drawn on the terminal's background, so
			// they are given it back here: without it terminal-coloured text can sit
			// on a page background of the opposite lightness, the way a program's
			// output never does (the live grid always carries the terminal fill).
			termFG, termBG := TermColors(c, theme)
			selColor := SelectionColor(c, theme)
			var transcriptMenu func(*ui.Menu)
			if hooks.Menu != nil {
				acts := transcriptMenuActions(c, hooks)
				transcriptMenu = func(m *ui.Menu) { hooks.Menu(m, acts) }
			}
			blockSel := &blockview.Selection{
				Transcript: hooks.Transcript,
				Menu:       transcriptMenu,
				Color:      selColor,
				NativeMenu: func(b *model.Block) func(*ui.Menu) {
					if hooks.Menu == nil {
						return nil
					}
					acts := nativeMenuActions(c, store, b)
					return func(m *ui.Menu) { hooks.Menu(m, acts) }
				},
				Begin: func() {
					if hooks.Selection != nil {
						hooks.Selection.Clear()
					}
				},
				// A body or row that handles its own input is nearer in the hit
				// chain than the flow's handler, so the flow never hears the
				// press. Report it here: a left press asks for the terminal's
				// keyboard back.
				Press: hooks.Click,
			}
			// A command that is still running lives in the terminal: its output is
			// the live screen below, so a cell for it would show the same bytes
			// twice. Terminal swaps the cell in when the command ends, which is what
			// ClearOnExit does here (the screen is emptied as the flow gains the
			// cell).
			//
			// The exception is a running command whose lens already built a view:
			// Terminal draws that block while the command runs (its bar carries
			// the running colour, `data-state='running'`), and the view is the one
			// place its output shows. Tail.RunningHasView crops the same command's
			// rows out of the live area, so the block here is not a second copy.
			var rendered []int
			if renderHistory {
				for i := range blocks {
					if blocks[i].Evicted {
						continue
					}
					runningWithView := !blocks[i].Exited && blocks[i].Native != nil
					if !blocks[i].Exited && !runningWithView {
						continue
					}
					rendered = append(rendered, i)
				}
			}
			prompts := make([][][]ui.Span, len(rendered))
			for pos, i := range rendered {
				prompts[pos] = commandPromptRows(&blocks[i], hooks, termFG)
			}
			st := flowStateFor(store, epoch)
			built, heights := planFlow(c, store, st, blocks, rendered, prompts, viewport, scroll, pinned, startupEnd > 0, startupEnd, cellHeight)
			skipH := float32(0)
			skipN := 0
			flushSpacer := func() {
				if skipN > 0 {
					ui.Box(c).Height(skipH + flowBlockGap*float32(skipN-1)).FillWidth()
					skipH, skipN = 0, 0
				}
			}
			if startupEnd > 0 {
				el := renderStartup(c, frame, startupEnd, theme, hooks)
				el.DrawOver(func(_ *ui.Painter, r ui.Rect) { st.record(flowStartupKey, r.H, viewport.W, cellHeight) })
			}
			for pos, i := range rendered {
				// The command's rows were live rows until this block appeared:
				// carry a selection made there onto the block's own prompt band
				// and output lines before the block registers them. The live
				// text must match the captured row, so a program that repainted
				// its screen does not re-home the selection onto a line it never
				// showed.
				if hooks.Transcript != nil && hooks.PromptRows != nil && hooks.PromptAnchor != nil {
					if rows := hooks.PromptRows(blocks[i].ID); len(rows) > 0 {
						if row, ok := hooks.PromptAnchor(blocks[i].ID); ok {
							// RawLines canonicalizes the whole capture; only ask for
							// it when an endpoint really is one of these live rows.
							lines := func() []string { return store.RawLines(blocks[i].ID) }
							hooks.Transcript.CarryLive(0, row, rows, lines, blocks[i].ID)
						}
					}
				}
				if !built[pos] {
					registerSkippedBlockRows(store, &blocks[i], prompts[pos], blockSel.Transcript)
					skipH += heights[pos]
					skipN++
					continue
				}
				flushSpacer()
				key := flowBlockKey(store, &blocks[i])
				// The live grid sits `livePad` inside its rounded background; a
				// finished command's rows replace that grid, so they need the same
				// inset or the prompt jumps left and up the moment the command ends
				// (Terminal draws its grid and its blocks on one left edge). The block's
				// own 10 px body padding then sits inside it, as `.sf-block`'s does.
				cell := ui.Column(c).FillWidth()
				cell.DrawOver(func(_ *ui.Painter, r ui.Rect) { st.record(key, r.H, viewport.W, cellHeight) })
				cell.Children(func() {
					// The band replaces the live grid's own rows: it carries the
					// grid's top inset, and the body starts one cell row below the
					// last row the grid showed (as the output did in the terminal).
					// A block with no prompt rows at all keeps the inset on its own
					// body instead.
					bodyPad := float32(livePad)
					if renderCommandPrompt(c, &blocks[i], hooks, termFG, termBG, selColor) {
						bodyPad = 0
					}
					body := ui.Column(c).Padding(bodyPad, 0, 0, livePad).FillWidth()
					body.Children(func() {
						blockview.RenderCommandWithSelection(c, store, engine, &blocks[i], viewport, onCopy, textMenu, blockSel)
					})
				})
			}
			flushSpacer()
			wave = Live(c, frame, showCursor, term, size, images, followState, ripple, bell, tail, cursor, theme, viewport.H, renderHistory && len(blocks) > 0, hooks)
		})
	})
	// The bell's wave and ring belong to the whole pane, not to the live grid:
	// Terminal ripples its body, so the wave starts where the cursor is and runs
	// over every finished block and the flow's padding too. The live grid's box
	// moves with the flow (history above it, a scrolled flow), so its origin is
	// moved into the scroll's own box before the distortion is applied there.
	if wave.Running && ripple != nil {
		// Both boxes are the previous frame's layout. A live grid that was just
		// re-keyed (a tab switch, a pane focus change) has no box yet: translating
		// its origin by an empty box would put the wave's centre at the pane's
		// corner, so the distortion stays off until both boxes exist (the ring is
		// drawn separately and still shows). A flow that is moving (output
		// streaming, the wheel) leaves the centre one frame behind; at age zero the
		// wavefront has not left the origin and draws nothing, so the start is
		// never seen away from the cursor, and the next frame catches up.
		paneBox := s.LayoutBounds()
		if wave.Box.W > 0 && wave.Box.H > 0 && paneBox.W > 0 && paneBox.H > 0 {
			origin := paneWaveOrigin(wave.Box, paneBox, wave.Origin)
			s = s.Effect(paneWave(ripple, wave.Now, origin))
		}
	}
	if wave.Flash > 0 {
		// Terminal's tnBell: an inset ring over the content and a hint of ink,
		// fading out in 0.5 s, and taking no clicks.
		ink, tint := ui.RGBA(0, 0, 0, 0.55*wave.Flash), ui.RGBA(0, 0, 0, 0.04*wave.Flash)
		if c.Theme().Dark {
			ink, tint = ui.RGBA(255, 255, 255, 0.55*wave.Flash), ui.RGBA(255, 255, 255, 0.04*wave.Flash)
		}
		s = s.DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(r, tint, 4)
			p.Stroke(r, ink, 4, 1.5)
		})
	}
	// A drag that starts on a surface whose rows take no press of their own —
	// a native lens view's text rows are registered by the elements it draws,
	// and the view's own click targets keep the press — is followed here, after
	// every row of the frame is registered: the transcript moves its free end
	// to the pointer, as the handler of a raw row does itself. PointerPosition
	// asks for a frame on every move while the drag lasts; a pointer held past
	// the flow's edge scrolls it a row a frame instead (see dragAutoscroll).
	if hooks.Transcript != nil && hooks.Transcript.Dragging() {
		px, py, _ := s.PointerPosition()
		wx, wy := scrollX+px, scrollY+py
		// The flow's content box in the scroll element's own coordinates:
		// the pointer comes in those, so a transformed window does not move
		// the edge from under it.
		r := s.LayoutBounds()
		view := ui.Rect{W: r.W, H: r.H}
		if !pictures {
			view.Y, view.H = flowPadY, r.H-2*flowPadY
		}
		// A press that lands on the flow's padding is a click there, not a
		// drag past its edge: only a pointer that moved on its own may scroll
		// the flow, so the press alone never drops the live tail.
		if hooks.Transcript.PointerMoved() {
			if moved := dragAutoscroll(scroll, view, py); moved != 0 {
				// The rows were laid out before the scroll this frame adopts, so
				// the hit moves with it: the caret names the row coming under the
				// pointer, not the one that was there.
				wy += moved
				c.After(dragScrollInterval)
			}
		}
		hooks.Transcript.DragTo(wx, wy)
	}
	// A bare Pane's cell selection — the phone's only selection, and the
	// fallback for a live screen with no transcript — is followed the same
	// way: a pointer held past the flow's edge scrolls a row a frame, and the
	// caret names the cell that comes under it.
	if hooks.Transcript == nil && hooks.Selection != nil && hooks.Selection.Dragging() && wave.Cells != nil {
		px, py, _ := s.PointerPosition()
		wx, wy := scrollX+px, scrollY+py
		r := s.LayoutBounds()
		view := ui.Rect{W: r.W, H: r.H}
		if !pictures {
			view.Y, view.H = flowPadY, r.H-2*flowPadY
		}
		// As above, a press on the flow's padding is a click there, not a
		// drag past its edge.
		if hooks.Selection.PointerMoved() {
			if moved := dragAutoscroll(scroll, view, py); moved != 0 {
				wy += moved
				c.After(dragScrollInterval)
			}
		}
		if row, col, ok := wave.Cells(wx, wy); ok {
			hooks.Selection.Drag(row, col)
		}
	}
	// The rows are all registered: drop a selection whose endpoints no longer
	// name them (a cleared buffer, a block removed, a shifted replay).
	if hooks.Transcript != nil {
		hooks.Transcript.Commit()
		// The frame that first finds the drag over settles it, whether or not
		// the setting is on: settling disarms the drag, so turning Copy on
		// select later cannot write a selection the user made while it was
		// off. Asking the selection, rather than the release, is what lets a
		// release outside the flow — which no handler here sees — still copy.
		if text, ended := hooks.Transcript.Settle(); ended {
			if hooks.CopyOnSelect && onCopy != nil && text != "" {
				onCopy(text)
			}
		}
	}
	return s.Label("Terminal")
}

// dragScrollInterval is how often a drag held past the flow's edge advances.
const dragScrollInterval = 40 * time.Millisecond

// dragAutoscroll scrolls the flow one row towards a pointer dragged past the
// flow viewport's top or bottom, and reports how far the content moved.
// viewport is the flow's content box in the scroll element's coordinates, and
// py the pointer's own y in them. The transcript's drag calls it once per
// frame: a pointer held out keeps scrolling a row a frame rather than one per
// pointer event, and a pointer back inside the viewport moves nothing, so the
// frames stop.
func dragAutoscroll(scroll *ui.ScrollState, viewport ui.Rect, py float32) float32 {
	if scroll == nil || scroll.MaxY <= 0 || viewport.W <= 0 || viewport.H <= 0 {
		return 0
	}
	dir := 0
	switch {
	case py < viewport.Y:
		dir = -1
	case py >= viewport.Y+viewport.H:
		dir = 1
	}
	if dir == 0 {
		return 0
	}
	step := max(cellHeight, 1)
	before := scroll.Y
	scroll.Y = max(0, min(before+float32(dir)*step, scroll.MaxY))
	return scroll.Y - before
}

// reportViewport tells the caller the room this Pane's live screen got. An
// unmeasured or empty box is not reported, so a first frame keeps the terminal
// at its previous size instead of resizing it to nothing.
func reportViewport(hooks Hooks, w, h float32) {
	if hooks.Viewport != nil && w > 0 && h > 0 {
		hooks.Viewport(w, h)
	}
}

// liveStart names the first live row in this frame's capped replay.
func liveStart(frame Frame, tail Tail) int {
	if frame.AltScreen() {
		return 0
	}
	mainScreenProgram := tail.Running != "" && !tail.RunningHasView && tail.ScreenCleared
	if frame.sc != nil && mainScreenProgram {
		if frame.sc.top < len(frame.Lines) {
			return frame.sc.top
		}
		return 0
	}
	if tail.ShowHistory && !tail.PromptRowKnown && !tail.ScreenCleared {
		// A width change has just forgotten the prompt row while the finished
		// blocks stay in the flow. Without a boundary, the cursor row is the
		// only row that is certainly the current prompt or command: cropping
		// there keeps the reflowed rows above it (which the blocks already
		// show) out of the live area.
		if tail.Running == "" {
			if frame.CursorRow >= 0 && frame.CursorRow < len(frame.Lines) {
				return frame.CursorRow
			}
		} else if !tail.RunningHasView {
			// A command is streaming but its lens has no view yet: its output
			// must stay visible. Start at its echoed line when the replay has
			// one, and otherwise at the visible screen, never the scrollback.
			for i := len(frame.Lines) - 1; i >= 0; i-- {
				var b strings.Builder
				for _, sp := range frame.Lines[i] {
					b.WriteString(sp.Text)
				}
				if strings.Contains(strings.TrimRight(b.String(), " "), tail.Running) {
					return i
				}
			}
			if frame.sc != nil && frame.sc.top < len(frame.Lines) {
				return frame.sc.top
			}
			return 0
		}
	}
	awaitingPrompt := tail.HideScrollback && !tail.PromptRowKnown && !tail.RunningHasView
	if frame.sc != nil && awaitingPrompt {
		if frame.sc.top < len(frame.Lines) {
			return frame.sc.top
		}
		return 0
	}
	if tail.PromptRowKnown && frame.sc != nil {
		tail.PromptRow -= frame.sc.dropped
	}
	if tail.PromptPending && tail.Running == "" && tail.PromptRowKnown {
		// The finished command is already in its block while the shell
		// draws the next prompt at the cursor.
		tail.PromptRow = max(tail.PromptRow, frame.CursorRow)
	}
	return tailFrom(frame.Lines, frame.CursorRow, tail)
}

// Live draws the terminal's screen as rows of the flow and takes the keyboard for
// it: typing is translated into bytes the program reads.
// livePad is the pane's padding around its rows: the terminal's background reaches
// it, so the ripple's coordinates include it too.
const livePad = 6

func renderStartup(c *ui.Context, frame Frame, end int, theme *terminal.Theme, hooks Hooks) ui.Element {
	_, bg := TermColors(c, theme)
	rows := frame.gridLines(c, 0, end, hooks.Selection, theme)
	startupBG, startupDraw := wallpaper.Surface(c, bg)
	startup := ui.Column(c.Key("terminal-startup")).FillWidth().Gap(0).Padding(livePad, livePad, 0, livePad).Background(startupBG)
	if startupDraw != nil {
		startup.Draw(startupDraw)
	}
	startup.Children(func() {
		grid := ui.Column(c).FillWidth().Gap(0).KeepFocus()
		if hooks.Menu != nil {
			acts := liveMenuActions(c, frame, hooks)
			grid.ContextMenu(func(m *ui.Menu) { hooks.Menu(m, acts) })
		}
		ox, oy := grid.LocalToWindow(0, 0)
		grid.HandleInput(func(ev ui.InputEvent) bool {
			col, row, ok := pointerCell(rows, ev.X, ev.Y, frame.sc.cols)
			row = min(row, end-1)
			if ok && ev.Kind == ui.InputPointerDown && ev.Button == 0 && ev.Mods&ui.Cmd != 0 {
				if link, path, _, _ := frame.linkInRow(rows[row], row, col, hooks.OpenLink != nil); link != "" {
					if open := hooks.OpenLink; open == nil || !open(link, path) {
						if !path {
							c.OpenURL(link)
						}
					}
					return true
				}
			}
			// The startup rows are the transcript's first rows: a drag here
			// continues into the blocks below. The live screen's own selection
			// is replaced, as a press anywhere outside it starts anew.
			if hooks.Transcript != nil {
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 && hooks.Selection != nil {
					hooks.Selection.Clear()
				}
				if hooks.Transcript.Pointer(ev, ox+ev.X, oy+ev.Y) {
					c.Invalidate()
					return true
				}
			}
			return false
		})
		selColor := SelectionColor(c, theme)
		// Startup rows are named by their row in the replay counted from the
		// session's first line, including the rows the cap has dropped: the cap
		// slides the window down as output arrives, and a row key must keep
		// naming the same line while it is still shown.
		dropped := 0
		if frame.sc != nil {
			dropped = frame.sc.dropped
		}
		grid.Children(func() {
			for i, row := range rows {
				key := transcript.Key{Kind: transcript.Startup, Owner: dropped + i}
				var hl transcript.CellHighlight
				if hooks.Transcript != nil {
					hl = hooks.Transcript.Cells(key, selColor)
				}
				e := gridRow(c, row, cellFontSize, hl)
				if hooks.Transcript != nil {
					hooks.Transcript.AddCell(key, rowTextOf(row), e)
				}
			}
		})
	})
	return startup
}

// renderCommandPrompt draws the rows a finished command's prompt and echoed
// input occupied in the live grid, above its block. They are the captured
// screen rows (Hooks.PromptRows), painted by the live grid's own cell painter at
// the same cell size, so nothing moves when the command leaves the live screen:
// the prompt keeps its glyphs, colours, wrapping and columns. The rows sit on
// the terminal's background and are inset by the same livePad as the live grid,
// so they look exactly as they did in the terminal. Without a capture only the
// typed line is drawn as one cell row; this app never invents a prompt, which
// could not match the shell's own (starship, powerlevel10k, any PS1). It
// reports whether it drew any rows: without a band the block body carries the
// top inset instead.
// commandPromptRows returns the rows a finished command's prompt and echoed
// input occupy: the captured grid rows (Hooks.PromptRows), else the typed line
// split over newlines. It returns nil when the command reported neither.
func commandPromptRows(b *model.Block, hooks Hooks, fg ui.Color) [][]ui.Span {
	var rows [][]ui.Span
	if hooks.PromptRows != nil {
		rows = hooks.PromptRows(b.ID)
	}
	if len(rows) > 0 {
		return rows
	}
	typed := b.Cmd.Typed
	if typed == "" {
		typed = b.Cmd.Line
	}
	if typed == "" {
		return nil
	}
	// A multi-line paste is several rows even without a capture.
	for _, line := range strings.Split(typed, "\n") {
		rows = append(rows, []ui.Span{{Text: strings.TrimSuffix(line, "\r"), Color: fg}})
	}
	return rows
}

func renderCommandPrompt(c *ui.Context, b *model.Block, hooks Hooks, termFG, termBG, selColor ui.Color) bool {
	rows := commandPromptRows(b, hooks, termFG)
	if len(rows) == 0 {
		return false
	}
	// The live grid's rows start livePad inside the pane, above the first one
	// too: the band stands in for those rows, so it takes the same top inset.
	// Without it the prompt jumped up 6 DIP the moment a command ended.
	bandBG, bandDraw := wallpaper.Surface(c, termBG)
	band := ui.Column(c).Gap(0).FillWidth().Background(bandBG).Padding(livePad, livePad, 0, livePad)
	if bandDraw != nil {
		band.Draw(bandDraw)
	}
	ox, oy := band.LocalToWindow(0, 0)
	if hooks.Transcript != nil {
		band.HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 && hooks.Selection != nil {
				hooks.Selection.Clear()
			}
			if hooks.Transcript.Pointer(ev, ox+ev.X, oy+ev.Y) {
				c.Invalidate()
				return true
			}
			return false
		})
		if hooks.Menu != nil {
			acts := transcriptMenuActions(c, hooks)
			band.ContextMenu(func(m *ui.Menu) { hooks.Menu(m, acts) })
		}
	}
	band.Children(func() {
		for i, row := range rows {
			key := transcript.Key{Kind: transcript.Prompt, Owner: b.ID, Index: i}
			var hl transcript.CellHighlight
			if hooks.Transcript != nil {
				hl = hooks.Transcript.Cells(key, selColor)
			}
			e := gridRow(c, row, cellFontSize, hl)
			if hooks.Transcript != nil {
				hooks.Transcript.AddCell(key, rowTextOf(row), e)
			}
		}
	})
	return true
}

// Bell is one frame's bell: whether one rang this frame, and the cell the cursor was
// at when it did. The cell is taken from a snapshot captured inside the terminal's
// bell callback: sampling the next frame's snapshot can catch the shell's line editor
// mid-repaint, with the cursor already moved to column 0, which put the wave on the
// pane's left edge.
type Bell struct {
	Fired    bool
	Col, Row int
}

// CursorCell is where the cursor is in a terminal snapshot, and whether there is one.
func CursorCell(snapshot []byte, size Size) (col, row int, ok bool) {
	if len(snapshot) == 0 || size.Cols <= 0 || size.Rows <= 0 {
		return 0, 0, false
	}
	sc := parseScreen(snapshot, size.Cols, size.Rows, false)
	_, row, col = sc.Lines()
	return col, row, true
}

// CursorScreenCell is where the cursor is on the visible screen in a terminal
// snapshot: the absolute replay row of CursorCell, minus the rows above the
// screen. A snapshot writes the scrollback first, then the screen, so a screen
// pinned at the bottom by a clear that pushed rows up (ghostty's erase merges
// them into scrollback) replays with its cursor hundreds of rows down, where
// no cell of the visible screen is; an overlay anchored at that row floats
// beside the terminal. The replay locates the screen's start from the
// cursor's own position escape: the content written so far ends at the
// cursor's line, so the scrollback above the screen is one row per line fed,
// and screen row 0 is the row the cursor's line would land on if the grid had
// scrolled all the way.
func CursorScreenCell(snapshot []byte, size Size) (col, row int, ok bool) {
	if len(snapshot) == 0 || size.Cols <= 0 || size.Rows <= 0 {
		return 0, 0, false
	}
	sc := parseScreen(snapshot, size.Cols, size.Rows, false)
	row = max(sc.r-sc.top, 0)
	return sc.c, min(row, size.Rows-1), true
}

// CursorReplayRow is where the cursor is counted from the replay's first row,
// including the rows the replay cap dropped above the grid, and whether the
// snapshot is an alternate screen. Unlike CursorCell's row, this one keeps
// naming the same line while output pushes the capped window down: it is what
// the shell integration records at OSC 133;B, since the prompt sits still
// while the rows above it scroll out of the replay.
func CursorReplayRow(snapshot []byte, size Size) (row int, alt, ok bool) {
	if len(snapshot) == 0 || size.Cols <= 0 || size.Rows <= 0 {
		return 0, false, false
	}
	sc := parseScreen(snapshot, size.Cols, size.Rows, false)
	_, row, _ = sc.Lines()
	return row + sc.dropped, sc.alt, true
}

// ReduceMotion reports whether the desktop asks for less motion, which Terminal reads as
// prefers-reduced-motion to turn the ripple and its animation off. A variable so a
// test can stand in for the desktop.
var ReduceMotion = func(c *ui.Context) bool { return c.Preferences().ReduceMotion }

// blinkPeriod is one blink half: a terminal cursor is on for this long and then
// off for the same, as a terminal's own 500 ms blink.
const blinkPeriod = 500 * time.Millisecond

// cursorBlinkLit reports whether the blink's on phase is showing this frame. A
// cursor with blinking off, or with no start time (nil or zero), is steady: it
// never blinks out. The time comes from c.Now(), never the wall clock, so a
// headless test drives a deterministic phase.
func cursorBlinkLit(c *ui.Context, cursor Cursor) bool {
	if !cursor.Blink || cursor.BlinkStart == nil || cursor.BlinkStart.IsZero() {
		return true
	}
	return c.Now().Sub(*cursor.BlinkStart)/blinkPeriod%2 == 0
}

// paneWave builds the distortion a running ripple draws with. The wave covers the
// flow's whole scroll rather than the live grid, so the origin is given in the
// pane's coordinates. A variable, like ReduceMotion, so a test can stand in for
// the shader and read where the wave was applied.
var paneWave = func(r *effects.Ripple, now time.Time, origin ui.Point) ui.Effect {
	return r.Effect(now, origin)
}

// PaneWave is one frame's live grid as Live reports it: the grid's box, the
// ripple's centre in that box's coordinates, whether the distortion draws, how
// much of the bell's ring shows, and a mapping from a window point to the cell
// under it. The Pane draws the wave across its whole scroll — the wave starts at
// the cursor and runs over every block and the flow's padding — so the box is
// what the origin is moved out of.
type PaneWave struct {
	Box     ui.Rect   // the live grid's border box, in window coordinates
	Origin  ui.Point  // the wave's centre, in DIPs from Box's corner
	Running bool      // the distortion draws this frame
	Flash   float32   // the bell's ring, 1 down to 0
	Now     time.Time // the frame the ripple was read at
	// Cells maps a point in window coordinates to the live cell under it in
	// this frame's replay, after the frame's layout. A bare selection drag
	// uses it to keep its caret under a pointer held past the flow's edge;
	// nil when the live grid did not draw (the terminal's own view did).
	Cells func(x, y float32) (row, col int, ok bool)
}

// paneWaveOrigin moves a wave's origin from the live grid's box to the pane's:
// both are window boxes, and the origin is in DIPs from the live box's corner.
func paneWaveOrigin(live, pane ui.Rect, origin ui.Point) ui.Point {
	return ui.Point{X: live.X - pane.X + origin.X, Y: live.Y - pane.Y + origin.Y}
}

// liveMenuActions returns the selection commands a context menu opened over
// the live screen offers. The live grid and the flow's blank space share them,
// so Copy and Select All mean the same thing wherever a right-click lands
// inside the terminal. Copy and SelectAll are nil when there is nothing to act
// on, which shows the application's items disabled.
func liveMenuActions(c *ui.Context, frame Frame, hooks Hooks) MenuActions {
	acts := MenuActions{Live: true}
	// The transcript covers the live rows too, so its selection is the one the
	// Copy and Select All items act on; the live cells are the fallback for a
	// bare Pane.
	if tr := hooks.Transcript; tr != nil && tr.HasRows() {
		acts.HasSelection = !tr.Empty()
		if !tr.Empty() {
			acts.Copy = func() {
				if text := tr.Text(); text != "" {
					c.Services().WriteClipboard(text)
					c.Invalidate()
				}
			}
		}
		acts.SelectAll = func() {
			tr.SelectAll()
			c.Invalidate()
		}
		return acts
	}
	sel := hooks.Selection
	if sel == nil {
		return acts
	}
	acts.HasSelection = !sel.Empty()
	if !sel.Empty() {
		acts.Copy = func() {
			if text := frame.SelectionText(*sel); text != "" {
				// A menu item runs while the window builds; the clipboard is
				// reached through Services, which is safe in and out of a frame.
				c.Services().WriteClipboard(text)
				c.Invalidate()
			}
		}
	}
	if frame.sc != nil {
		acts.SelectAll = func() {
			sel.SelectAll(frame.sc)
			c.Invalidate()
		}
	}
	return acts
}

// nativeMenuActions returns the commands a context menu opened over a native
// Lens body offers when nothing is selected. Copy names the block's canonical
// raw output, the same bytes as the block's Copy button; a drag over the body's
// own text nodes has already made a transcript selection, whose menu replaces
// this one. The item stays disabled while the block has no output.
func nativeMenuActions(c *ui.Context, store *model.Store, b *model.Block) MenuActions {
	raw := store.RawText(b.ID)
	acts := MenuActions{Live: true, HasSelection: raw != ""}
	if raw != "" {
		acts.Copy = func() {
			c.Services().WriteClipboard(raw)
			c.Invalidate()
		}
	}
	return acts
}

// transcriptMenuActions returns the selection commands a context menu opened
// over a finished command's prompt or output offers. Copy reads the one
// transcript selection, the same bytes the Copy chord and the block's Copy
// button put on the clipboard.
func transcriptMenuActions(c *ui.Context, hooks Hooks) MenuActions {
	acts := MenuActions{Live: true}
	if hooks.Transcript == nil {
		return acts
	}
	acts.HasSelection = !hooks.Transcript.Empty()
	if acts.HasSelection {
		acts.Copy = func() {
			if text := hooks.Transcript.Text(); text != "" {
				c.Services().WriteClipboard(text)
				c.Invalidate()
			}
		}
	}
	acts.SelectAll = func() {
		hooks.Transcript.SelectAll()
		c.Invalidate()
	}
	return acts
}

// Live draws the terminal's screen as rows of the flow and takes the keyboard for
// it: typing is translated into bytes the program reads. follow is the flow's
// following state: a wheel towards the start detaches it, so the place the reader
// scrolled to stays put (see Follow). The caller replays the screen (frame) and
// decides the cursor blink once, before laying the flow out: whether a full-screen
// program placed a picture decides how much of the pane the live view takes, so
// the same replay has to be known before the layout is built.
//
// A bell's ripple is reported, not drawn: the wave covers the flow's whole scroll,
// so the caller applies the returned PaneWave there, moving its origin out of the
// live grid's box (see Pane).
func Live(c *ui.Context, frame Frame, showCursor bool, term *terminal.Terminal, size Size, images []lens.Image, follow *Follow, ripple *effects.Ripple, bell Bell, tail Tail, cursor Cursor, theme *terminal.Theme, viewportHeight float32, hasHistory bool, hooks Hooks) PaneWave {
	if term == nil {
		return PaneWave{}
	}
	measureCell(c)
	if len(images) > 0 {
		ui.Column(c).Gap(6).Padding(0, 0, 6, 0).Children(func() {
			for _, im := range images {
				lensview.RenderInto(c, im, "live-image", nil)
			}
		})
	}
	following := follow != nil && follow.Pinned()
	// The cursor blinks, as a terminal's does: half a second on, half off. Asking
	// for an animation frame keeps the frames coming while the view is idle.
	c.AnimationFrame()
	// A selection is a range of replay rows. Switching between the main and
	// alternate screens puts different text on those rows, so a selection made
	// on one screen must not survive into the other: copying it would take the
	// wrong characters.
	if sel := hooks.Selection; sel != nil {
		sel.SyncScreen(frame.AltScreen())
	}
	// A full-screen program owns the alternate screen and draws a screen of its
	// own. The cell grid below replays the terminal's text, and a terminal
	// snapshot carries no image placements, so pictures the program paints with
	// the graphics protocol would be invisible there (yazi's preview). A
	// program that placed one gets the plugin's own view, which draws the
	// screen with its pictures, its cursor and its scrolling as Terminal does;
	// every other full-screen program keeps the pane's replay.
	pictures := frame.AltScreen() && frame.sc != nil && hooks.Images
	if hooks.OwnView != nil {
		hooks.OwnView(pictures, frame.AltScreen())
	}
	if pictures {
		_, bg := TermColors(c, theme)
		key := hooks.Key
		if key == nil {
			key = term
		}
		// No rounded padding here: the terminal's own view paints the program's
		// background across the box it is given, and a full-screen program
		// expects that background to reach the pane's edges (yazi paints the
		// whole screen black; a ring of the flow's colour around it is wrong).
		hostBG, hostDraw := wallpaper.Surface(c, bg)
		outer := ui.Column(c.Key(key)).Gap(0).FillWidth().Grow(1).Background(hostBG)
		if hostDraw != nil {
			outer.Draw(hostDraw)
		}
		if !hasHistory {
			outer.MinHeight(viewportHeight)
		}
		if hooks.Drag != nil {
			hooks.Drag(FileDragOver(outer))
		}
		if dropped := DroppedFiles(outer); len(dropped) > 0 && hooks.Drop != nil {
			hooks.Drop(dropped)
		}
		outer.Children(func() {
			view := terminal.ViewOnGrid(c, term).Height(viewportHeight)
			// The same focus policy as the cell grid below: take the one
			// frame a caller asks for, and keep the keyboard while it is
			// already here. The view is a different element from the grid's
			// input box, so a switch between them loses focus; the caller
			// asks for it again on the frame that switches (OwnView).
			logicalFocus := view.FocusWithin()
			if hooks.Focus || (hooks.Refocus && !logicalFocus) ||
				(hooks.KeepFocus && logicalFocus) {
				// The view is as tall as the pane, and a focus that moves to a
				// box taller than the flow's viewport scrolls it to the box's
				// top, away from the live tail. The flow's own follow owns the
				// scroll; focus must never move it.
				view.Focus(ui.FocusOptions{PreventScroll: true})
			}
			if hooks.Focused != nil {
				hooks.Focused(view.FocusWithin())
			}
		})
		// A full-screen program's own view draws its screen; the flow's ring and
		// wave stay off it, as they did when the cell grid was the only surface.
		return PaneWave{}
	}
	from := liveStart(frame, tail)
	// Live rows are named by their row in the replay counted from the session's
	// first line, like the shell integration's prompt row (CursorReplayRow):
	// the cap can drop the rows above the visible screen while the user is
	// selecting, and the keys of the rows still shown must not shift with it.
	replayDropped := 0
	if frame.sc != nil {
		replayDropped = frame.sc.dropped
	}
	if frame.AltScreen() {
		bell.Col, bell.Row = -1, -1
	}
	lines, cursorRow := frame.Lines[from:], frame.CursorRow-from
	// A mirror/visible desync (a clear-screen, a replay) can put the cursor
	// outside the cropped rows; lastContentRow indexes lines and must not see
	// a negative row.
	if cursorRow < 0 {
		cursorRow = 0
	}
	if cursorRow >= len(lines) {
		cursorRow = len(lines) - 1
	}
	// The screen is always as tall as the grid, but the live area is only as tall as
	// what it shows: trailing blank rows would push the blocks above out of view
	// (Terminal's live line is the prompt, not 45 blank rows). A full-screen
	// program's alternate screen is the exception: it owns every row, and
	// trimming its blank tail would leave the flow's background where the
	// program's screen belongs.
	if !frame.AltScreen() {
		if tail.progressLog {
			// The fixed progress row is below the restored input cursor and
			// already has a representation in the block.
			lines = lines[:cursorRow+1]
		} else if last := lastContentRow(lines, cursorRow); last >= 0 && last+1 < len(lines) {
			lines = lines[:last+1]
		}
	}
	// Advance the cursor animation before the rows are rendered. A moving cursor
	// must not reverse its destination cell (the replay would paint a reversed
	// ghost there while the four corners travel), and the static box must stay
	// off until it settles. The time is the frame's own, never the wall clock,
	// so headless tests drive a deterministic phase.
	now := c.Now()
	// Terminal turns both the ripple and its animation off when the desktop asks for
	// less motion, and leaves the ring standing while the bell is on.
	reduced := ReduceMotion(c)
	cursor, paintCursor, animDraw, animOut := advanceCursorAnim(c, &frame, from, len(lines),
		showCursor, cursor, term, viewportHeight, size, theme, now, reduced, hooks)
	// The live cells' own selection is the bare Pane's fallback: with a
	// transcript the live rows are rows of that one document, and the
	// transcript paints the highlight itself.
	var cellSel *Selection
	if hooks.Transcript == nil {
		cellSel = hooks.Selection
	}
	lines = frame.gridLines(c, from, len(lines), cellSel, theme)
	_, bg := TermColors(c, theme)

	// A bell ripples out from the cursor, as Terminal's does: the program rang it, so
	// the wave starts where the cursor is and runs for its second.
	if bell.Fired && ripple != nil {
		col, row := bell.Col, bell.Row-from
		if col < 0 || row < 0 {
			col, row = frame.CursorCol, cursorRow
		}
		ripple.Start(effects.Bell, col, row, now)
	}
	var flash float32
	if ripple != nil && ripple.Running(now) {
		age := ripple.Age(now)
		flash = ripple.Flash(age)
		if reduced && flash > 0 {
			flash = 1
		}
		c.AnimationFrame()
	}

	// The padded background is an outer box, so the input coordinates of the rows
	// below are relative to the grid itself (mouse reporting and link clicks need
	// that).
	key := hooks.Key
	if key == nil {
		key = term
	}
	// Grow fills the space left after finished command rows. Keeping a fixed
	// viewport minimum when history blocks precede it makes the live grid consume
	// another full viewport; the unified scroll then pins to the live tail and
	// hides those blocks above the fold. An empty flow still gets the minimum so
	// clicking its blank area focuses the terminal, while a populated flow lets
	// the live child grow into the space that remains after its history.
	liveBG, liveDraw := wallpaper.Surface(c, bg)
	outer := ui.Column(c.Key(key)).Gap(0).FillWidth().Grow(1).Background(liveBG).Radius(4).Padding(livePad)
	if liveDraw != nil {
		outer.Draw(liveDraw)
	}
	if hooks.LiveAnchor != nil {
		// The box is the previous frame's: it exists only once the grid has
		// been laid out, and it moves as finished blocks are inserted above
		// and as the scroll container shifts. LocalToWindow maps it through
		// both, where LayoutBounds would stop at the layout's own coordinates
		// and leave the scroll's offset out. The cursor row is captured where
		// it is drawn below.
		if box := outer.LayoutBounds(); box.W > 0 {
			x, y := outer.LocalToWindow(0, 0)
			next := LiveAnchor{
				Grid:      ui.Rect{X: x, Y: y, W: box.W, H: box.H},
				CursorRow: hooks.LiveAnchor.CursorRow,
				HasCursor: hooks.LiveAnchor.HasCursor,
			}
			if next != *hooks.LiveAnchor {
				*hooks.LiveAnchor = next
				c.Invalidate()
			}
		}
	}
	if !hasHistory {
		outer.MinHeight(viewportHeight)
	}
	if hooks.Drag != nil {
		hooks.Drag(FileDragOver(outer))
	}
	dropped := DroppedFiles(outer)
	if len(dropped) > 0 && hooks.Drop != nil {
		hooks.Drop(dropped)
	}
	// The pointer names a grid cell: the rows are painted one measured cell
	// tall, so row and column arithmetic is exact whatever glyph the program
	// wrote in a cell. The size is the terminal's configured one, measured
	// above with the family, not the UI theme's: the rows are terminal text.
	rowSize := cellFontSize
	// linkUnder resolves the link at a cell of the live rows: an OSC 8
	// hyperlink, a URL printed as text, or, when the caller opens paths, a
	// printed file path. It returns the cells the link spans, x0 up to x1, so
	// the pane can underline exactly those and the caller can preview them.
	linkUnder := func(row, col int) (link string, path bool, x0, x1 int) {
		if row < 0 || row >= len(lines) {
			return "", false, 0, 0
		}
		return frame.linkInRow(lines[row], from+row, col, hooks.OpenLink != nil)
	}
	// setHover recomputes the link Command is held over from a point in the
	// grid's own coordinates, records it for the caller and the underline, and
	// returns what a press at that point would open. A program that takes the
	// mouse keeps Command for itself, and a drag that is selecting keeps the
	// press, so neither offers a link.
	setHover := func(mods ui.Modifiers, x, y float32) (string, bool) {
		next := Hover{}
		selecting := (hooks.Selection != nil && hooks.Selection.Dragging()) ||
			(hooks.Transcript != nil && hooks.Transcript.Dragging())
		if mods&ui.Cmd != 0 && !frame.Mouse.Enabled() && !selecting {
			if col, row, ok := pointerCell(lines, x, y, size.Cols); ok {
				if link, path, x0, x1 := linkUnder(row, col); link != "" {
					next = Hover{
						Link: link,
						Path: path,
						At: ui.Rect{
							// The live grid sits flowPadY inside the Pane and
							// livePad inside that box, which is the origin the
							// grid's input coordinates are relative to.
							X: flowPadY + livePad + float32(x0)*cellWidth,
							Y: flowPadY + livePad + float32(row)*cellHeight,
							W: float32(x1-x0) * cellWidth,
							H: cellHeight,
						},
					}
				}
			}
		}
		if hooks.Hover != nil && next != *hooks.Hover {
			*hooks.Hover = next
			c.Invalidate()
		}
		return next.Link, next.Path
	}
	// Command is read every frame, so pressing or releasing it with the
	// pointer still underlines or un-underlines the link, as Terminal does.
	if hooks.Hover != nil && !frame.AltScreen() {
		if x, y, over := outer.PointerPosition(); over {
			setHover(c.Modifiers(), x-livePad, y-livePad)
		} else if hooks.Hover.Link != "" {
			setHover(0, 0, 0)
		}
	}
	outer.Children(func() {
		// Not Selectable: MyGo paints and copies a paragraph selection only
		// while that paragraph holds the keyboard, and this box must hold it
		// for typing to reach the program. The live text is selected by the
		// Pane instead (see Selection), which keeps both. The caller requests
		// Focus for one frame when the terminal becomes the active target;
		// steady frames leave focus with the control the user chose, so
		// Compose, menus, and dialogs remain usable.
		//
		// No ScrollIntoView on this box: mygo scrolls the containers around an element
		// "as little as shows it", and called every frame it "would keep the user from
		// scrolling it away" (ui.ScrollIntoView's own doc). Because the live box is
		// taller than the viewport, it pinned the flow to the box's top (Y=22) and the
		// wheel could not move it at all. The cursor row below is what keeps the line
		// being typed visible, and Follow pins the end while the reader is there.
		// Keep printable text on the terminal's own input path: MyGo delivers it
		// as InputText and InputBytes forwards it to the program. Where the
		// window only interprets keys into text for an element that declares a
		// text input (AppKit), the keyboard would otherwise deliver key downs
		// and no text at all, so the Session supplies an input client there.
		// Windows and GTK send the layout's characters without one and keep
		// their ordinary path, which is why the client is platform-gated rather
		// than added on every platform as the native terminal view's TextCaret is.
		//
		// Keep the input node keyed inside the keyed live container. Finished Lens
		// blocks are inserted before this node; without its own key, that sibling
		// insertion changes the node identity and drops keyboard focus even though
		// the live container itself is stable.
		box := ui.Column(c.Key("terminal-input")).Gap(0).FillWidth().FillHeight().Focusable().Label("Terminal")
		// The box's place in the window from the last laid-out frame: pointer
		// events are in the box's coordinates, the transcript's rows in the
		// window's. An Element is only usable in the pass that built it, so
		// the origin is read here, as the other bands do.
		bx, by := box.LocalToWindow(0, 0)
		if client := hooks.TextInput; client != nil && takesPlatformTextInput {
			box = box.HandleTextInput(client)
		}
		if hooks.Menu != nil {
			// The live grid is where most right-clicks land, and it is the one
			// surface whose Copy and Select All act on the Pane's own cell
			// selection rather than MyGo's paragraph selection.
			acts := liveMenuActions(c, frame, hooks)
			box = box.ContextMenu(func(m *ui.Menu) { hooks.Menu(m, acts) })
		}
		logicalFocus := box.FocusWithin()
		if hooks.Focus || (hooks.Refocus && !logicalFocus) ||
			(hooks.KeepFocus && logicalFocus) {
			// PreventScroll, for the reason this box never calls
			// ScrollIntoView: the live box is taller than the flow's viewport,
			// so a reveal pins the flow to the box's top and drops the live
			// tail. The cursor row's reveal and Follow are the only scroll
			// owners here.
			box.Focus(ui.FocusOptions{PreventScroll: true})
		}
		if hooks.Focused != nil {
			hooks.Focused(box.FocusWithin())
		}

		box.HandleInput(func(ev ui.InputEvent) bool {
			// A platform may commit the characters a key types separately
			// from its key down. A key this package already encoded must not
			// send those characters too: the duplicate would land after
			// whatever the key did. Tell the text-input client which keys
			// carry their own text; the InputText path below and the
			// client's ReplaceText both drop the duplicate.
			if echo, ok := hooks.TextInput.(keyEcho); ok {
				switch ev.Kind {
				case ui.InputKeyDown:
					_, encoded := keyBytes(ev)
					echo.NoteKey(encoded)
				case ui.InputKeyUp:
					echo.NoteKeyUp()
				case ui.InputText:
					if echo.TakeEcho() {
						return true
					}
				}
			}
			if hooks.Input != nil && hooks.Input(ev) {
				return true
			}
			if CopyKey(ev) {
				// The transcript's selection is the scrollback's: it wins over
				// the live screen's cells, which a press elsewhere has already
				// replaced. A native Lens projection's paragraphs are rows of
				// it too, so a drag there copies the text it draws.
				text := ""
				if hooks.Transcript != nil {
					text = hooks.Transcript.Text()
				}
				if text == "" && hooks.Selection != nil {
					text = frame.SelectionText(*hooks.Selection)
				}
				if text != "" {
					c.Services().WriteClipboard(text)
					return true
				}
				// The terminal's copy chord must never send Ctrl+C to the shell.
				return false
			}
			// A pointer event names one cell, whatever the handler below does
			// with it; resolving it once keeps the five paths agreeing.
			var col, row int
			cellOK := false
			switch ev.Kind {
			case ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove, ui.InputScroll:
				col, row, cellOK = pointerCell(lines, ev.X, ev.Y, size.Cols)
			}
			// A wheel towards the start stops the flow following its end, as a
			// terminal's does: the place the reader scrolled to stays put. Reading
			// back at the end follows again (Follow.Update sees it there).
			if ev.Kind == ui.InputScroll && ev.DY < 0 && follow != nil {
				follow.Detach()
			}
			// Where the pointer is, for a drop's ripple: Terminal ripples where the files
			// land, not at the cursor.
			if ripple != nil && cellOK {
				ripple.PointerAt(col, row, ui.Point{X: livePad + ev.X, Y: livePad + ev.Y})
			}
			// The live rows are the document's last rows. A left press without
			// Shift starts a new selection there, so an earlier one ends first;
			// Shift extends the selection in hand, as it does in the scrollback.
			// A press that arrives while the button is still choosing the free
			// end leaves the drag alone.
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 &&
				ev.Mods&ui.Shift == 0 && hooks.Transcript != nil &&
				!hooks.Transcript.Dragging() {
				hooks.Transcript.Clear()
			}
			// Command over a link underlines it and a click opens it, before a
			// program that takes the mouse sees the press (setHover offers no
			// link while the program tracks the mouse, so the report below
			// keeps that press). A printed archive name goes to the caller's
			// OpenLink; a URL it does not take opens in the system browser,
			// and a file path it declines opens nothing, as Terminal does.
			if ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputPointerMove {
				link, path := setHover(ev.Mods, ev.X, ev.Y)
				if ev.Kind == ui.InputPointerDown && ev.Button == 0 && link != "" {
					if open := hooks.OpenLink; open == nil || !open(link, path) {
						if !path {
							c.OpenURL(link)
						}
					}
					return true
				}
			}
			// A program that asked for the mouse gets the pointer instead of the
			// flow scrolling under it. Shift is the terminal's own selection
			// gesture, as in Terminal and Ghostty: it skips the program, so text
			// can be copied out of vim or nano, which report the mouse.
			if frame.Mouse.Enabled() && !(ev.Mods&ui.Shift != 0 && ev.Kind != ui.InputScroll) && cellOK {
				// The program counts rows from its own screen, not from
				// the replay's first scrollback row: a main-screen program
				// with mouse reporting would otherwise receive a row
				// shifted by the scrollback above it.
				screenRow := row + from
				if frame.sc != nil {
					screenRow -= frame.sc.top
				}
				if seq := MouseSeq(frame.Mouse, ev, col, screenRow); len(seq) > 0 {
					term.Send(seq)
					c.Invalidate()
					return true
				}
			}
			// The live rows are the last rows of the one transcript: a drag
			// that starts here can end in the finished blocks above, and one
			// that starts above can end here. A program's mouse claim wins
			// unless Shift asks for the selection, as in the live grid's own
			// selection. A drag in progress keeps the pointer even when it
			// leaves the grid for the scrollback.
			canSelect := ev.Kind != ui.InputPointerDown || ev.Mods&ui.Shift != 0 || !frame.Mouse.Enabled()
			if hooks.Transcript != nil && canSelect && (cellOK || hooks.Transcript.Dragging()) {
				if hooks.Transcript.Pointer(ev, bx+ev.X, by+ev.Y) {
					c.Invalidate()
					return true
				}
			}
			// A bare Pane still selects the live cells with Selection; when the
			// Session gives the Pane the transcript, the block above already
			// took the pointer for the one document selection.
			if sel := hooks.Selection; sel != nil {
				if hooks.Transcript == nil {
					if sel.pointer(frame.sc, ev, from+row, col, cellOK && canSelect) {
						c.Invalidate()
						return true
					}
				}
				switch ev.Kind {
				case ui.InputKeyDown, ui.InputCommand:
					if SelectAllKey(ev) {
						// Select All takes the finished scrollback when there is
						// any: it is the same selection a drag over the flow makes.
						if hooks.Transcript != nil && hooks.Transcript.HasRows() {
							hooks.Transcript.SelectAll()
						} else {
							sel.SelectAll(frame.sc)
						}
						c.Invalidate()
						return true
					}
				}
			}
			if b := InputBytes(ev); len(b) > 0 {
				term.Send(b)
				c.Invalidate()
				return true
			}
			return false
		})

		box.Children(func() {
			// Every row is one measured cell tall and starts at its index times
			// that cell. A row holding a fallback glyph (an emoji, a Nerd Font
			// icon) no longer lays out taller than the others: the glyph is
			// centered in its cell, so the rows below, the pointer mapping and
			// the cursor stay on the grid.
			// The live rows are the transcript's last rows: registered here,
			// one selection crosses between the scrollback and the screen. The
			// owner names the screen, so a selection made on the main screen
			// cannot survive into a full-screen program's alternate one.
			selColor := SelectionColor(c, theme)
			liveOwner := 0
			if frame.AltScreen() {
				liveOwner = 1
			}
			cursorShown := paintCursor
			for i, spans := range lines {
				key := transcript.Key{Kind: transcript.Live, Owner: liveOwner, Index: replayDropped + from + i}
				var hl transcript.CellHighlight
				if hooks.Transcript != nil {
					hl = hooks.Transcript.Cells(key, selColor)
					// The grid lays every row at its index times the cell
					// height, so the transcript can address it from the first
					// frame, before the row's element has ever been laid out.
					hooks.Transcript.AddCells(key, rowTextOf(spans), size.Cols, ui.Rect{
						X: bx, Y: by + float32(i)*cellHeight,
						W: float32(size.Cols) * cellWidth, H: cellHeight,
					})
				}
				if i != cursorRow {
					gridRow(c, spans, rowSize, hl)
					continue
				}
				// The wrapper is the cursor overlay's containing block, so the
				// overlay uses the row's own top instead of index arithmetic.
				// Keep it free of padding and border: absolute insets resolve
				// against the padding-box edge. Build it even while the cursor
				// blinks off or the reader scrolled away, so the flow does not
				// jump when the overlay appears.
				rowBox := ui.Column(c).Gap(0).FillWidth().Height(cellHeight)
				if hooks.LiveAnchor != nil {
					// The cursor row is the popup's anchor: it is where the line
					// being typed is. Capture its box as the frame laid it out,
					// mapped into the window the way the grid's box is above.
					if rb := rowBox.LayoutBounds(); rb.W > 0 {
						x, y := rowBox.LocalToWindow(0, 0)
						row := ui.Rect{X: x, Y: y, W: rb.W, H: rb.H}
						if hooks.LiveAnchor.CursorRow != row || !hooks.LiveAnchor.HasCursor {
							hooks.LiveAnchor.CursorRow = row
							hooks.LiveAnchor.HasCursor = true
							c.Invalidate()
						}
					}
				}
				rowBox.Children(func() {
					gridRow(c, spans, rowSize, hl)
					// Keep the whole cursor cell visible while following.
					if following {
						rowBox.ScrollIntoView()
					}
					if cursorShown {
						renderCursor(c, cursor, frame.CursorCol, theme)
					}
				})
			}
			if hooks.Hover != nil && hooks.Hover.Link != "" && hooks.Hover.At.W > 0 {
				// The link Command is held over underlines, over exactly the
				// cells the pane resolved. The Hover rectangle is relative to
				// the Pane; this box sits flowPadY in from the Pane and livePad
				// inside the terminal's rounded background.
				at := hooks.Hover.At
				underline := ui.Color{}
				if uiTheme := c.Theme(); uiTheme != nil {
					underline = uiTheme.Accent
				}
				ui.Box(c).Absolute().
					Left(at.X - flowPadY - livePad).
					Top(at.Y - flowPadY - livePad + cellHeight - 2).
					Width(at.W).Height(2).
					Background(underline).PassThrough()
			}
			// While the cursor moves, or while its VFX live, a grid-level layer
			// draws the four corners and the effects above the rows. It is
			// absolute and pass-through so it takes no pointer and does not
			// affect scrolling. At rest the replay's own reversal and the static
			// box above are what show; this layer then draws only effects.
			if hooks.CursorAnim != nil && animDraw && (animOut.Moving || len(animOut.Effects) > 0) {
				drawCursorAnimation(c, animOut, animOut.Moving,
					float32(size.Cols)*cellWidth, float32(len(lines))*cellHeight,
					cursor.Style, cursor.Focused, cursorAnimDrawColor(c, cursor, theme))
			}
		})
	})
	// A file dropped on the pane ripples where the pointer was, as Terminal's drop
	// does. It starts once the rows are built, so the cell and the point come from
	// the grid rather than from a guess.
	if len(dropped) > 0 && ripple != nil && !reduced {
		// A drag from another app does not deliver pointer moves to the pane, so
		// the last cell the pointer named may be where it was before the drag.
		// A native drag updates the pointer position the element tracks, so the
		// drop reads it fresh; the file-only channel carries no point, and the
		// earlier move is all there is. The zero position is only the "never
		// tracked" default.
		if x, y, _ := outer.PointerPosition(); x > 0 || y > 0 {
			if col, row, ok := pointerCell(lines, x-livePad, y-livePad, size.Cols); ok {
				ripple.PointerAt(col, row, ui.Point{X: x, Y: y})
			}
		}
		if ripple.StartDrop(now) {
			c.AnimationFrame()
		}
	}
	// The wave is reported rather than drawn here: it bends the whole pane, and
	// this box is only the live part of the flow. The caller moves the origin
	// into the flow's coordinates and applies it there. It is read once the
	// rows are built: the bell's cell centre is the one they were laid out at,
	// and a drop may have started above, from the pointer's own point.
	wave := PaneWave{Flash: flash, Now: now}
	wave.Cells = func(x, y float32) (int, int, bool) {
		ox, oy := outer.LocalToWindow(0, 0)
		col, row, ok := pointerCell(lines, x-ox-livePad, y-oy-livePad, size.Cols)
		return from + row, col, ok
	}
	if ripple != nil && !reduced && ripple.Running(now) {
		origin, exact := ripple.Origin()
		if !exact {
			cellX, cellY := ripple.Cell()
			origin = cellOrigin(cellX, cellY, size.Cols)
		}
		wave.Running = true
		wave.Origin = origin
		wave.Box = outer.LayoutBounds()
	}
	return wave
}

// renderCursor draws the cursor as a child of the row that contains the cell,
// which is the context the caller builds it in. The row is the containing
// block, so its top is the row's own top and the cell is row 0; the column is
// the one the replay reported. cursorRect supplies the rectangle, the same
// function the animation aims at, so the static cursor and the moving one
// cannot disagree about the cell.
func renderCursor(c *ui.Context, cursor Cursor, col int, theme *terminal.Theme) {
	if cellWidth <= 0 || cellHeight <= 0 {
		return
	}
	rect := cursorRect(col, 0, cursor.Style, cursor.Wide)
	ui.Box(c).Absolute().Left(rect.X).Top(rect.Y).Width(rect.W).Height(rect.H).
		Background(cursorAnimDrawColor(c, cursor, theme)).PassThrough()
}

// advanceCursorAnim advances the cursor animation for this frame. It reads the
// cursor's cell and shape from the replay, feeds the destination rectangle to
// the shared core, restarts the blink when the cursor moved or changed shape,
// and tells Live whether the replay should reverse the cell (at rest) and
// whether anything of the cursor may draw at all (the blink may be off).
func advanceCursorAnim(c *ui.Context, frame *Frame, from, rows int, blinkLit bool, cursor Cursor, term *terminal.Terminal, viewportHeight float32, size Size, theme *terminal.Theme, now time.Time, reduced bool, hooks Hooks) (Cursor, bool, bool, cursoranim.Output) {
	cursor.Wide = frame.CursorWide()
	cursor.Style = frame.CursorStyle(cursor.Style)
	liveRow := frame.CursorRow - from
	// A hidden window has no pixels to animate for: the core snaps (dropping
	// VFX) and the cursor appears in place when the window returns, rather than
	// having run its move unseen.
	inView := term != nil && !c.WindowHidden() && frame.CursorVisible() &&
		frame.CursorCol >= 0 && frame.CursorCol < size.Cols &&
		liveRow >= 0 && liveRow < rows
	// While an input method is composing, the candidate window is what the
	// reader follows: neither the cursor nor its VFX draw, as the terminal's
	// own view hides them, but the animation still advances so the cursor is
	// where it belongs when the composition commits.
	composing := false
	if hooks.TextInput != nil {
		_, composing = hooks.TextInput.MarkedRange()
	}
	draw := inView && blinkLit && !composing
	paint := draw
	var out cursoranim.Output
	if hooks.CursorAnim != nil && term != nil {
		snap := false
		if hooks.CursorAnimSnap != nil {
			snap = *hooks.CursorAnimSnap
		}
		out = hooks.CursorAnim.Update(cursoranim.Input{
			Now:            now,
			Target:         cursorRect(frame.CursorCol, liveRow, cursor.Style, cursor.Wide),
			CellWidth:      cellWidth,
			CellHeight:     cellHeight,
			ViewportHeight: viewportHeight,
			CursorColor:    cursorAnimRGBA(cursorAnimDrawColor(c, cursor, theme)),
			Visible:        inView,
			Focused:        cursor.Focused,
			ReduceMotion:   reduced,
			Snap:           snap,
		})
		if (out.Moved || out.ShapeChanged) && cursor.BlinkStart != nil {
			*cursor.BlinkStart = now
		}
		// While the corners travel the static box and the replay's reversal stay
		// off; the four-corner layer below draws the moving cursor instead.
		paint = draw && !out.Moving
	}
	frame.setShowCursor(paint)
	return cursor, paint, draw, out
}

// cursorRect is the cursor's rectangle in grid DIP: a block is a whole cell
// (two for a wide character), a bar is 2 DIP wide and an underline is 2 DIP
// tall at the cell's bottom. The static box and the animation's moving target
// both read it, so the caret that settles and the caret that travels cannot
// disagree about where the cell is.
func cursorRect(col, row int, style terminal.CursorStyle, wide bool) cursoranim.Rect {
	x, y := float32(col)*cellWidth, float32(row)*cellHeight
	w, h := cellWidth, cellHeight
	switch style {
	case terminal.CursorBar:
		w = 2
	case terminal.CursorUnderline:
		y += cellHeight - 2
		h = 2
	default:
		if wide {
			w = cellWidth * 2
		}
	}
	return cursoranim.Rect{X: x, Y: y, W: w, H: h}
}

// drawCursorAnimation appends the grid-level layer that draws the moving
// cursor's four corners and the VFX above the rows. It is absolute at the grid
// origin and pass-through, so it neither takes the pointer nor scrolls. The
// layer clips to the grid before drawing; effects follow the quad in the core's
// order, later modes on top.
func drawCursorAnimation(c *ui.Context, out cursoranim.Output, moving bool, width, height float32, style terminal.CursorStyle, focused bool, color ui.Color) {
	if width <= 0 || height <= 0 {
		return
	}
	ui.Box(c).Absolute().Left(0).Top(0).Width(width).Height(height).PassThrough().
		Draw(func(p *ui.Painter, r ui.Rect) {
			// The core's coordinates are DIPs from the grid's corner; the
			// painter draws in window coordinates, so the box's own origin is
			// added. Clipping to r keeps the moving rectangle and its VFX in
			// the grid, however far a spring overshoots.
			p.Clip(r, 0, func() {
				if moving {
					drawCursorQuad(p, out.Quad, style, focused, color, r.X, r.Y)
				}
				drawCursorEffects(p, out.Effects, r.X, r.Y)
			})
		})
}

// drawCursorQuad fills the cursor's four animated corners, or strokes them for
// an unfocused block. ox/oy move the core's grid coordinates into the painter's
// window coordinates.
func drawCursorQuad(p *ui.Painter, q [4]cursoranim.Point, style terminal.CursorStyle, focused bool, color ui.Color, ox, oy float32) {
	var path ui.Path
	path.MoveTo(q[0].X+ox, q[0].Y+oy)
	path.LineTo(q[1].X+ox, q[1].Y+oy)
	path.LineTo(q[2].X+ox, q[2].Y+oy)
	path.LineTo(q[3].X+ox, q[3].Y+oy)
	path.Close()
	if style == terminal.CursorBlock && !focused {
		p.StrokePath(&path, 1/p.Scale(), color)
		return
	}
	p.FillPath(&path, color)
}

// drawCursorEffects draws the VFX primitives in the core's order. ox/oy move
// the core's grid coordinates into the painter's window coordinates.
func drawCursorEffects(p *ui.Painter, effects []cursoranim.Effect, ox, oy float32) {
	for _, e := range effects {
		color := cursorEffectColor(e.Color, e.Alpha)
		size := e.Size
		r := ui.Rect{
			X: e.Center.X + ox - size/2,
			Y: e.Center.Y + oy - size/2,
			W: size, H: size,
		}
		switch e.Kind {
		case cursoranim.EffectFillCircle:
			p.Fill(r, color, size/2)
		case cursoranim.EffectStrokeCircle:
			p.Stroke(r, color, size/2, e.Thickness)
		case cursoranim.EffectFillSquare:
			cursorEffectRotation(p, e, ox, oy, func() { p.Fill(r, color, 0) })
		case cursoranim.EffectStrokeSquare:
			cursorEffectRotation(p, e, ox, oy, func() { p.Stroke(r, color, 0, e.Thickness) })
		}
	}
}

// cursorEffectRotation draws fn turned by the effect's rotation, in radians,
// around its centre.
func cursorEffectRotation(p *ui.Painter, e cursoranim.Effect, ox, oy float32, fn func()) {
	if e.Rotation == 0 {
		fn()
		return
	}
	p.Transform(ui.Rotation(e.Rotation*180/math.Pi), e.Center.X+ox, e.Center.Y+oy, fn)
}

// cursorAnimDrawColor resolves the cursor's colour, falling back to the
// terminal's foreground when the preference names none.
func cursorAnimDrawColor(c *ui.Context, cursor Cursor, theme *terminal.Theme) ui.Color {
	if cursor.Color != (ui.Color{}) {
		return cursor.Color
	}
	fg, _ := TermColors(c, theme)
	return fg
}

// cursorAnimRGBA converts a UI colour to the animation core's DIP colour.
func cursorAnimRGBA(c ui.Color) cursoranim.RGBA {
	return cursoranim.RGBA{
		R: float32(c.R) / 255,
		G: float32(c.G) / 255,
		B: float32(c.B) / 255,
		A: 1,
	}
}

// cursorEffectColor converts an effect's DIP colour and alpha to a UI colour,
// the alpha applied last.
func cursorEffectColor(c cursoranim.RGBA, alpha float32) ui.Color {
	return ui.Color{R: cursorAnimChannel(c.R), G: cursorAnimChannel(c.G), B: cursorAnimChannel(c.B), A: 255}.Alpha(alpha)
}

// cursorAnimChannel turns a 0..1 colour channel into a byte.
func cursorAnimChannel(v float32) uint8 {
	return uint8(math.Round(float64(min(max(v, 0), 1)) * 255))
}

// lastContentRow is the last row that has text, or the cursor's row when it is
// below: the live area ends there, not at the bottom of the grid.
func lastContentRow(lines [][]ui.Span, cursorRow int) int {
	if len(lines) == 0 {
		return -1
	}
	if cursorRow < 0 {
		cursorRow = 0
	}
	last := cursorRow
	for i := len(lines) - 1; i > cursorRow; i-- {
		for _, sp := range lines[i] {
			if strings.TrimSpace(sp.Text) != "" {
				return i
			}
		}
	}
	return last
}

// Tail says which part of the terminal belongs to the live area: Terminal turns a
// finished command's rows into its block, so the pane must not draw them again.
// PromptRow is supplied by the shell integration; Running is the command whose
// output is still streaming ("" when nothing runs).
type Tail struct {
	Running string
	// PromptRow is where the shell's current prompt run starts, counted from
	// the replay's first row before the replay cap drops the oldest rows above
	// the grid (see CursorReplayRow). Live translates it into the frame's own
	// rows, so it keeps naming the prompt while output pushes the capped window
	// down. It comes from the shell integration's OSC 133;B boundary, so
	// arbitrary prompt text does not need to be inspected.
	PromptRow          int
	PromptRowKnown     bool
	PromptAfterCommand bool
	// ShowHistory says the flow, not the live screen, is the terminal's
	// record: finished blocks stay visible even when a width change has
	// forgotten PromptRow. Raw mode leaves it false, because the whole screen
	// is replayed there and a block would duplicate it.
	ShowHistory bool
	// HideScrollback keeps cleared Lens history out of the live area if a
	// resize invalidates the prompt row while the emulator still has saved rows.
	HideScrollback bool
	// PromptPending is true between a command's OSC 133;D and the next
	// OSC 133;B. The live replay still holds the finished command below the
	// block it has just entered, so the live area is cropped at the cursor
	// until the shell draws the next prompt.
	PromptPending bool
	// ScreenCleared is true when the running command cleared the main screen:
	// procps top does not take the alternate screen, it clears and repaints the
	// main one every refresh. PromptRow no longer names the prompt there (the
	// program overwrote it), so the live area must start at the screen's own
	// first row or it shows only the rows below the stale prompt row.
	ScreenCleared bool
	// RunningHasView says the running command's block already shows the lens
	// view in the flow. The command's own output rows are then cropped away
	// like a finished command's: the lens block is the one place that output
	// shows, so the same replies must not stream in the live grid underneath
	// it. A running command with no view yet keeps its rows, which is what a
	// lens that has not built anything (or a command no lens claimed) shows.
	RunningHasView bool
	progressLog    bool
	// Startup locates pre-prompt rows in the main-screen replay.
	Startup StartupBoundary
}

// tailFrom is the first screen row the live area shows: the prompt line when idle,
// the running command's own line while it streams, and the cursor row when neither
// can be found.
func tailFrom(lines [][]ui.Span, cursorRow int, tail Tail) int {
	at := func(i int) string {
		var b strings.Builder
		for _, sp := range lines[i] {
			b.WriteString(sp.Text)
		}
		return b.String()
	}
	if cursorRow >= len(lines) {
		cursorRow = len(lines) - 1
	}
	if cursorRow < 0 {
		return 0
	}
	// A running command whose block already shows its lens view owns every row
	// of its output: the flow above the live area draws them, and the prompt
	// band above that block carries the shell's prompt. Drawing the same bytes
	// again below would show each reply twice, and for a binary or very large
	// output it would flood the screen with the garbage the view replaced. The
	// live area keeps only the cursor's row, where typing lands.
	//
	// This comes before the boundary check: a width change clears the recorded
	// prompt row (the reflow renames every row), and falling through to the
	// whole-screen branch there put the running command's own replies back on
	// screen underneath the view that had replaced them, until the shell drew
	// a fresh prompt. No boundary is needed to crop here: the block is the
	// one place the output shows, so every row of it goes.
	if tail.Running != "" && tail.RunningHasView {
		return cursorRow
	}
	// Without an exact shell-integration boundary, the terminal is rendered as
	// one raw screen. Cropping it would require guessing from prompt text and
	// can hide real rows or duplicate Lens history.
	if !tail.PromptRowKnown {
		return 0
	}
	// While a command runs, the live area starts at the prompt run's own row,
	// which is where the finished block's captured prompt band starts: the
	// band then replaces rows that were already on screen, so the prompt and
	// the typed line stay put at OSC 133;D. The echoed command's row is only
	// the fallback for a boundary that does not name this replay (a stale row
	// above or below it). Cropping at the echoed row instead put the prompt
	// back on screen at D, one row per prompt line below where it had been.
	if tail.Running != "" {
		if row := tail.PromptRow; row >= 0 && row < len(lines) && row <= cursorRow {
			return row
		}
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.Contains(strings.TrimRight(at(i), " "), tail.Running) {
				return i
			}
		}
	}
	// A prompt run starts at or above the line being typed: the prompt is
	// printed, then the input follows it. A boundary below the cursor therefore
	// cannot name this run — the shell cleared and repainted the screen without
	// a fresh OSC 133;B, or the frame's replay rolled to a new origin — and
	// cropping there left the redrawn prompt and the input out of the layout,
	// with nothing to scroll to. Start at the cursor, which always shows the
	// line being typed.
	if row := tail.PromptRow; row >= 0 && row < len(lines) {
		if row > cursorRow {
			return cursorRow
		}
		return row
	}
	// The recorded boundary names a row this replay does not have: the prompt
	// scrolled above the replay cap's window, the screen was cleared to a new
	// origin, or a full-screen program's snapshot has no scrollback at all. The
	// replay is then the whole screen, and cropping it to the cursor row would
	// hide every row above the cursor, where the program's own UI is.
	return 0
}

// Screen replays the terminal's snapshot at the given size.
// Frame is one replay of the live screen: its rows, where the cursor is, and the
// pointer reporting the program asked for.
type Frame struct {
	Lines     [][]ui.Span
	CursorRow int
	CursorCol int
	Mouse     mouseMode

	sc *screen
}

// ScreenFrame replays the terminal's snapshot at the given size.
func ScreenFrame(term *terminal.Terminal, size Size, showCursor bool) Frame {
	return ScreenFrameWithCursor(term, size, showCursor, Cursor{})
}

// ScreenFrameWithCursor replays the terminal snapshot and applies the
// application's cursor color/style to the cursor cell.
func ScreenFrameWithCursor(term *terminal.Terminal, size Size, showCursor bool, cursor Cursor) Frame {
	return ScreenFrameWithCursorTheme(term, size, showCursor, cursor, nil)
}

// ScreenFrameWithCursorTheme replays the terminal snapshot using the supplied
// Natcatty terminal theme for default colors and ANSI palette.
func ScreenFrameWithCursorTheme(term *terminal.Terminal, size Size, showCursor bool, cursor Cursor, theme *terminal.Theme) Frame {
	if term == nil {
		return Frame{}
	}
	data, dropped, _, _ := term.SnapshotTail(maxGridRows)
	sc := parseScreenWithTheme(data, size.Cols, size.Rows, showCursor, cursor, theme)
	// The replay holds only the tail; rows above it keep the names they had
	// in the full replay.
	sc.dropped += dropped
	// A program's newline leaves the terminal's cursor on the next row's
	// first column before that line is drawn: a shell prompt or a redrawn
	// line supplies the real column a moment later. Until it does, place the
	// cursor at the column it had, so an Enter does not dash it to the left
	// edge and back.
	if col, held := term.CursorColumn(); held && col > 0 && col < size.Cols {
		sc.c = col
	}
	lines, row, col := sc.Lines()
	return Frame{Lines: lines, CursorRow: row, CursorCol: col, Mouse: sc.Mouse(), sc: sc}
}

// AltScreen reports whether the replay is a full-screen program's alternate
// screen. Such a screen has no scrollback: its first row is the program's first
// row, not the replay's first row of history.
func (f Frame) AltScreen() bool {
	return f.sc != nil && f.sc.alt
}

// CursorVisible reports whether the program shows the cursor (DECSET ?25).
// Programs hide it while they redraw, and the live cursor overlay must follow:
// a block left at the last position looks like a cursor the program removed.
func (f Frame) CursorVisible() bool {
	return f.sc != nil && f.sc.cursorOn
}

// CursorWide reports whether the cursor cell starts a wide character: the next
// cell is that rune's continuation, so a block cursor spans two cells. A
// replay with no screen reports false.
func (f Frame) CursorWide() bool {
	if f.sc == nil {
		return false
	}
	r, c := f.sc.r, f.sc.c
	if r < 0 || r >= len(f.sc.grid) || c < 0 || c+1 >= f.sc.cols {
		return false
	}
	return f.sc.grid[r][c+1].cont
}

// setShowCursor decides whether the replay reverses the cursor cell and
// re-renders the frame's rows. The Pane parses the screen without the cursor,
// advances the animation, and only then settles this: while the cursor moves,
// the destination cell must stay un-reversed so no ghost is left there.
func (f *Frame) setShowCursor(show bool) {
	if f.sc == nil || f.sc.showCursor == show {
		return
	}
	f.sc.showCursor = show
	f.Lines, f.CursorRow, f.CursorCol = f.sc.Lines()
}

// CursorStyle is the shape the program asked for with DECSCUSR, or fallback
// when it did not ask for one, as the application's cursor preference does.
func (f Frame) CursorStyle(fallback terminal.CursorStyle) terminal.CursorStyle {
	if f.sc != nil && f.sc.cursorShapeSet {
		return f.sc.cursorShape
	}
	return fallback
}

// LinkAt returns the hyperlink of a cell of the replayed screen.
func (f Frame) LinkAt(row, col int) (string, bool) {
	if f.sc == nil {
		return "", false
	}
	return f.sc.LinkAt(row, col)
}

func (f Frame) linkInRow(line []ui.Span, row, col int, paths bool) (string, bool, int, int) {
	if uri, ok := f.LinkAt(row, col); ok && uri != "" {
		from, to := col, col+1
		for from > 0 {
			if prev, _ := f.LinkAt(row, from-1); prev != uri {
				break
			}
			from--
		}
		for to < f.sc.cols {
			if next, _ := f.LinkAt(row, to); next != uri {
				break
			}
			to++
		}
		return uri, false, from, to
	}
	if uri, from, to, ok := urlAtRow(line, col); ok {
		return uri, false, from, to
	}
	if paths {
		if path, from, to, ok := pathAtRow(line, col); ok {
			return path, true, from, to
		}
	}
	return "", false, 0, 0
}

// Screen is ScreenFrame without the modes, for callers that only draw.
func Screen(term *terminal.Terminal, size Size, showCursor bool) (lines [][]ui.Span, cursorRow, cursorCol int) {
	f := ScreenFrame(term, size, showCursor)
	return f.Lines, f.CursorRow, f.CursorCol
}
