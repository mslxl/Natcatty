// Package blockview draws Terminal's command blocks: one card per command a lens
// claimed, with a hover toolbar and the lens view or the raw output as its body.
// A command no lens claimed is not a block: it prints cells, with its output as
// plain terminal text. The prompt and echoed input above either are screen rows
// the Pane paints from its capture, not part of the card: Terminal's .sf-block
// has only the bar, the body and the foot.
//
// The mapping mirrors findings/mygo-ui-mapping.md: MyGo has no CSS :hover, so
// the toolbar is built only while the block's card is hovered or holds the
// keyboard focus (root.Hovered() || root.FocusWithin()); the [Native][Raw]
// toggle is a ui.Segmented writing a local *int that is written back to the
// store with SetMode; Copy copies the raw output through the caller's onCopy
// (main wires it to mygo.Clipboard.WriteText).
package blockview

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/lensview"
	"github.com/mslxl/natcatty/ui/terminal/seltext"
	"github.com/mslxl/natcatty/ui/terminal/surface"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// Selection is the text selection a block's body reports to. The raw and cell
// views are rows of the Pane's one transcript selection, and so are the text
// nodes a native lens view draws and the canonical lines it draws itself (a
// code line, an ANSI row, a rich Markdown block): Menu is the terminal menu
// the selection opens, carrying Copy and Select All for the rows the drag
// made. With no selection, a native body opens NativeMenu instead, whose Copy
// reads the block's canonical raw output rather than the rendered view.
type Selection struct {
	Transcript *transcript.Selection
	Menu       func(*ui.Menu)
	Color      ui.Color
	// NativeMenu builds the menu a native lens body opens. It receives the
	// block so Copy can name that block's canonical output; nil falls back to
	// Menu.
	NativeMenu func(b *model.Block) func(*ui.Menu)
	// Begin runs on a left press on a transcript row, before the selection
	// starts: the Pane drops the live screen's selection, which the press
	// replaces.
	Begin func()
	// Press reports a left pointer press that starts on a transcript row. A
	// body with a handler of its own is nearest in the hit chain, so the
	// flow's own handler is never asked; this carries the same report (the
	// terminal takes the keyboard back) through the body.
	Press func()
}

// Render draws every finished block in the store, in order. The prompt and
// echoed input above each block are screen rows the Pane paints from its
// capture (see appview.Hooks.PromptRows), not part of the card. viewport is the
// visible part of the flow in window coordinates (the zero Rect when the caller
// has none); a block's toolbar uses it to stay inside the visible range.
func Render(c *ui.Context, store *model.Store, engine *lens.Engine, viewport ui.Rect, onCopy func(string), menu func(*ui.Menu)) {
	blocks := store.Snapshot()
	col := ui.Column(c).Gap(10).FillWidth()
	col.Children(func() {
		for i := range blocks {
			// A running command is still represented by the live terminal
			// below this flow. Terminal swaps its rows into a finished block only
			// after OSC 133;D, so rendering it here would duplicate output.
			//
			// A running command whose lens already built a view is the exception:
			// Terminal draws that block while the command runs (the bar takes the
			// running colour, `data-state='running'`), and the caller crops the
			// same command's rows out of the live area so the view is its only
			// copy of the output.
			if blocks[i].Evicted || !blocks[i].Exited && blocks[i].Native == nil {
				continue
			}
			RenderCommand(c, store, engine, &blocks[i], viewport, onCopy, menu)
		}
	})
}

// RenderCommand draws one finished command the way Terminal's flow has it:
// either the lens block or, for a command that has no lens view to show, plain
// cells. The command's prompt and echoed input are not drawn here: they are
// screen rows, and the Pane paints them above this element with the live grid's
// own cell painter, from the rows the shell actually drew (see
// appview.Hooks.PromptRows). Terminal builds .sf-block only for a command a lens
// actually renders: its bar always carries the Native/Raw switch, so a block
// without a native view — no lens claimed it, or the lens claimed it but built
// no view (files.ls on a plain `ls`) — is left as terminal output.
func RenderCommand(c *ui.Context, store *model.Store, engine *lens.Engine, b *model.Block, viewport ui.Rect, onCopy func(string), menu func(*ui.Menu)) {
	RenderCommandWithSelection(c, store, engine, b, viewport, onCopy, menu, nil)
}

func RenderCommandWithSelection(c *ui.Context, store *model.Store, engine *lens.Engine, b *model.Block, viewport ui.Rect, onCopy func(string), menu func(*ui.Menu), selection *Selection) {
	if _, hasNative := b.Native.(lens.Node); b.LensID == "" || !hasNative {
		renderCell(c, store, b, viewport, menu, selection)
		renderImages(c, b)
		return
	}
	renderBlock(c, store, engine, b, viewport, onCopy, menu, selection)
}

// RenderBlock draws one block's card, without the prompt rows above it: the
// chrome, the lens view or the raw output, and the foot. A caller that shows a
// block on its own gets only the block; the Pane draws the shell's own prompt
// rows above it.
func RenderBlock(c *ui.Context, store *model.Store, engine *lens.Engine, b *model.Block, onCopy func(string), menu func(*ui.Menu)) {
	renderBlock(c, store, engine, b, ui.Rect{}, onCopy, menu, nil)
}

func renderBlock(c *ui.Context, store *model.Store, engine *lens.Engine, b *model.Block, viewport ui.Rect, onCopy func(string), menu func(*ui.Menu), selection *Selection) {
	t := c.Theme()
	// Native holds a lens.Node for blocks a lens claimed.
	native, hasNative := b.Native.(lens.Node)
	_ = engine // events are wired by the lensview widgets later; see gaps.

	// Terminal's block is flat: no card background, corner or border. What marks it is a
	// two-pixel bar down its left edge (`.sf-block::before`), which brightens on hover
	// and takes the state's colour while running or failed, plus a foot with badges.
	//
	// `.sf-block`'s 10 px left padding is the rail's gutter, not a body indent: in
	// Terminal the prompt, the body and the live row share one left edge and only the rail
	// steps 10 px out. The card is pulled that far left so its own padding puts the
	// body back on the prompt's edge (the prompt is drawn outside the card).
	card := ui.Column(c).Padding(1, 0, 1, 10).Margin(0, 0, 0, -10).Gap(lensview.InnerGap(c)).FillWidth()
	// Keep the card tall enough to contain the absolutely-positioned hover bar:
	// an empty or 1-line Raw view would otherwise collapse smaller than the
	// toolbar so moving the pointer onto [Native | Raw] drops card.Hovered()
	// and locks the user out of switching back to Native.
	if hasNative {
		card = card.MinHeight(actionBarTop + actionBarHeight + actionBarGap + 2)
	}
	// A right-click on the card's chrome opens the terminal menu too. The body
	// has its own menu (the transcript's selection, or the raw output of a
	// native projection), which is nearer in the hit chain and wins; this one
	// covers the bar, rail and padding.
	if menu != nil {
		card = card.ContextMenu(func(m *ui.Menu) { menu(m) })
	}

	// The toolbar shows while the pointer is over the card or keyboard focus
	// is inside it: MyGo has no CSS :hover, so this is a per-frame query.
	hovered := card.Hovered() || card.FocusWithin()
	// Terminal's block chrome colours: the two hairlines, the chip surface, and the
	// state colours a running or failed command's bar takes (--live #a86af4 at 40%,
	// --bad at 50%).
	bc := lensview.BlockColorsFor(c)
	bar := bc.L1
	if hovered {
		bar = bc.L3
	}
	if !b.Exited {
		bar = withAlpha(bc.Live, 0.4)
	} else if b.Status != 0 {
		bar = withAlpha(bc.Bad, 0.5)
	}

	// A raw view is the program's output as it came out, with no block chrome:
	// no rail and no foot badges (exit status, how long it took, progress), as a
	// command that no lens claimed has none. The hover bar stays, faded out until
	// the pointer is over the block: it is the way back to Native.
	rawView := store.EffectiveView(b) == model.ViewRaw
	card.Children(func() {
		if !rawView {
			ui.Box(c).Absolute().Left(0).Top(2).Bottom(2).Width(2).Radius(1).Background(bar)
		}
		// Terminal's .sf-block-bar: always mounted, faded in on hover; it is absolutely
		// positioned, so it never takes room in the flow and a block never moves
		// under the pointer.
		renderActions(c, store, b, card, viewport, hasNative, onCopy, hovered)
		renderBody(c, store, b, native, hasNative, engine, viewport, menu, selection)
		renderImages(c, b)
		if !rawView {
			renderFoot(c, b)
		}
		// Terminal keeps a question a program is waiting on visible on the block
		// ("they show … any prompt waiting on you, such as `[y/N]`"). A running
		// block has no Raw yet, so read its partial output. Binary streams are
		// skipped so random bytes ending in `?` never trigger a prompt badge.
		if !b.Exited && !b.Binary {
			raw := b.Raw
			if partial := store.PartialRaw(b.ID); partial != "" {
				raw = partial
			}
			if p := promptTail(raw, true); p != "" {
				family, size, features := terminalTextFont(c)
				ui.Row(c).Gap(8).Children(func() {
					ui.Text(c, p).Font(family).FontSize(size).FontFeatures(features).
						TextColor(t.Accent).SingleLine()
					ui.Badge(c, "waiting for input").Background(t.Surface).TextColor(t.TextMuted)
				})
			}
		}
	})
}

// promptTail reports the last line when the program looks like it is waiting for
// an answer, and "" otherwise.
func promptTail(raw string, running bool) string {
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	if len(lines) == 0 {
		return ""
	}
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" || len(last) > 160 {
		return ""
	}
	low := strings.ToLower(last)
	for _, pat := range []string{"[y/n]", "[y/n]?", "(y/n)", "[yes/no]", "(yes/no)", "[y/n/q]"} {
		if strings.Contains(low, pat) {
			return last
		}
	}
	// A running block is waiting when its last line is a question or offers a
	// bracketed choice. A trailing ":" is NOT enough: progress lines like
	// "Linking target now:" or "done [ok]" would be mistaken for a prompt.
	if running && strings.HasSuffix(last, "?") && len([]rune(last)) <= 200 {
		return last
	}
	if running && strings.HasSuffix(last, "]") {
		// Only a bracketed y/n-style choice counts, as in Terminal's "[y/N]".
		for _, pat := range []string{"[y/n", "[yes", "[no/", "[n/y"} {
			if strings.Contains(low, pat) {
				return last
			}
		}
	}
	for _, w := range []string{"press any key", "hit enter", "press enter"} {
		if strings.Contains(low, w) {
			return last
		}
	}
	for _, w := range []string{"password", "passphrase", "continue", "proceed", "are you sure",
		"overwrite", "confirm", "enter passphrase", "do you want"} {
		if strings.Contains(low, w) &&
			(strings.HasSuffix(last, "?") || strings.HasSuffix(last, ":") || strings.HasSuffix(last, "]")) {
			return last
		}
	}
	return ""
}

// progressTip describes an OSC 9;4 value for the tooltip.
func progressTip(v float64) string {
	if v < 0 {
		return "the program is working (progress unknown)"
	}
	return itoa(int(v*100)) + "%"
}

// renderFoot is the block's foot (Terminal's `.sf-block-foot`): the program's status
// and progress, how the command ended and how long it took, as badges under the
// body. Terminal's block has no head row, so the metadata that used to sit beside the
// command lives here.
func renderFoot(c *ui.Context, b *model.Block) {
	bc := lensview.BlockColorsFor(c)
	t := c.Theme()
	ui.Row(c).Gap(8).Height(bc.LH).Margin(2, 0, 0, 0).Children(func() {
		// Terminal's sf-block-lens shows which lens claimed the command; the hover bar
		// carries its name, and a lens that failed keeps its error on the foot.
		if b.LensErr != "" {
			ui.Badge(c, "lens error").Background(t.Danger).TextColor(t.Background).
				Tooltip(b.LensErr)
		}

		// OSC 9;4 progress and OSC 7501 status, as Terminal shows on the block.
		if _, hasProgressLog := b.Native.(lens.ProgressLog); b.Progress != nil && !hasProgressLog {
			v := *b.Progress
			pct := v
			if v < 0 {
				pct = -1 // indeterminate
			}
			ui.Box(c).Width(90).Children(func() {
				ui.Progress(c, pct).Tooltip(progressTip(v))
			})
			if v >= 0 {
				ui.Text(c, itoa(int(v*100))+"%").TextColor(t.TextMuted).FontFeatures("tnum")
			}
		}
		if b.StateText != "" {
			ui.Badge(c, b.StateText).Background(t.Surface).TextColor(t.TextMuted)
		}

		if !b.Exited {
			return // a running block's state is its live bar (Terminal's data-state)
		}
		// Terminal's foot badges: the tone's text on a 10% tone fill inside a 22% ring.
		tone := bc.Ok
		if b.Status != 0 {
			tone = bc.Bad
		}
		// .sf-block-foot > .sf-badge: 16 DIP tall, 6 DIP of side padding, 10.5px.
		ui.Badge(c, "exit "+itoa(b.Status)).TextColor(tone).Background(withAlpha(tone, 0.10)).
			InsetShadow(0, 0, 1, 0, withAlpha(tone, 0.22)).
			Height(16).Padding(0, 6).FontSize(10.5)
		el := b.Elapsed()
		if el > 0 {
			ui.Text(c, "took "+el.Round(time.Millisecond).String()).
				TextColor(bc.T4).FontFeatures("tnum").FontSize(11).Font(monoFamily())
		}
	})
}

// withAlpha returns c at the given opacity.
func withAlpha(c ui.Color, a float32) ui.Color {
	if c.A == 0 {
		c.A = 255
	}
	return ui.RGBA(c.R, c.G, c.B, a*(float32(c.A)/255))
}

// renderActions is Terminal's .sf-block-bar: a pill at the block's top-right holding the
// lens's icon and name, the Native/Raw segmented control and the copy button. It
// lives on an absolute row, so showing it never moves the block.
// The action bar's metrics, and where it sits inside its card.
const (
	actionBarHeight = float32(24)
	actionBarTop    = float32(4) // from the card's padding box, below its border
	actionBarGap    = float32(4) // breathing room below the bar at the card's end
)

// actionBarOffset returns the Top the bar needs inside its card so that its
// window top is the visible top of the block: the bar sticks to the top-right
// of the block's visible range instead of scrolling away with the body.
// Terminal's bar is absolutely positioned against the block, and MyGo has no
// sticky inset, so the offset is recomputed each frame from the card's placed
// box (the previous frame's, from LayoutBounds: Top is a layout-space inset, so
// the border box is the right reference) and the viewport the flow drew into.
// While the block's own top is still visible the bar stays there; once it
// scrolls above the viewport the bar follows it; and it stops before the
// block's end so it never leaves the lens.
func actionBarOffset(viewport, card ui.Rect) float32 {
	if viewport.H <= 0 || card.H <= 0 {
		return actionBarTop
	}
	// The card's top padding is 1: Top is measured from the padding box,
	// which starts one DIP below the border box. While the card's own top is
	// still on screen the bar sits on the card; once that top is above the
	// viewport it sits on the viewport instead.
	anchor := max(card.Y+1, viewport.Y)
	top := anchor + actionBarTop - (card.Y + 1)
	// The padding box is two DIPs shorter than the border box (1 top,
	// 1 bottom); the bar may travel no further than its end.
	if limit := max(actionBarTop, card.H-2-actionBarHeight-actionBarGap); top > limit {
		top = limit
	}
	return top
}

func renderActions(c *ui.Context, store *model.Store, b *model.Block, card ui.Element, viewport ui.Rect, hasNative bool, onCopy func(string), hovered bool) {
	bc := lensview.BlockColorsFor(c)
	// --pop-bg: the surface Terminal's bar sits on, then the fade Terminal animates (0 -> 1
	// over 150ms) and pointer-events off while it is hidden.
	pop := ui.RGBA(255, 255, 255, 0.82)
	if c.Theme().Dark {
		pop = ui.RGBA(0x23, 0x23, 0x27, 0.98)
	}
	target := float32(0)
	if hovered {
		target = 1
	}
	bar := ui.Row(c).Absolute().Right(0).Height(24).Padding(0, 2, 0, 8).Gap(4).
		Radius(8).Background(pop).InsetShadow(0, 0, 0, 1, bc.L2)
	op := bar.AnimateWith("blockbar:"+rawKey(store, b), target, 150*time.Millisecond, ui.EaseOut)
	// Terminal hides the bar with translateY(-2px) and lifts it into place on hover, so
	// it rides down as it fades in. IgnoreInput — not Disabled — keeps the bar in the
	// hit chain while it is hidden: a Disabled element is skipped by hit-testing, so
	// card.Hovered() would drop as the pointer lands on the bar and the control
	// flickers between enabled and disabled instead of staying up.
	bar.Top(actionBarOffset(viewport, card.LayoutBounds()) + 2*op).Opacity(op).IgnoreInput(!hovered)
	bar.Children(func() {
		// .sf-block-lens: an icon and the name in 11px mono, the muted step, cut at
		// 220 DIP.
		// .sf-block-ic: a 14 DIP box holding the lens's 12 DIP drawing, in --t3; a
		// lens whose icon is unknown keeps the generic mark.
		ui.Row(c).Width(14).Height(14).Center().Children(func() {
			if name := surface.IconForLens(b.LensID); name != "" {
				if svg, ok := surface.Icon(name); ok {
					ui.Icon(c, svg).Width(12).Height(12).TextColor(bc.T3)
					return
				}
			}
			ui.Text(c, "▤").TextColor(bc.T3).FontSize(12)
		})
		name := b.LensID
		if name == "" {
			name = "raw"
		}
		ui.Text(c, name).Font(monoFamily()).TextColor(bc.T3).FontSize(11).
			MaxWidth(220).SingleLine()

		// The switch exists only where a native view can actually be shown: a
		// lens may claim a command yet return no view (files.ls does for a plain
		// `ls`), leaving LensID set and Native nil. RenderCommand draws such a
		// block as plain cells, so this gate matters only for a caller that
		// renders the card on its own; without it the bar offered a Native
		// option that could never be selected — SetMode(ViewNative) still read
		// EffectiveView back as Raw.
		if hasNative {
			renderSegmented(c, store, b, hasNative, bc)
		}

		// .sf-block-copy: a 22x20 icon button, the muted step. It is pointer
		// and assistive-technology only: no keyboard focus, because it edits no
		// text, and the terminal keeps the keys.
		cp := ui.Row(c).Width(22).Height(20).Radius(5).Center().
			Label("Copy the raw output").Role(ui.RoleButton)
		cp.Tooltip("Copy the raw output")
		cp.OnClick(func() {
			// One canonical text for every copy path: the block's raw text at
			// its capture width, without the prompt's break or trailing blank
			// lines. The raw view's selection and the transcript use the same.
			if onCopy != nil {
				onCopy(store.RawText(b.ID))
			}
			c.Announce("Copied output")
		})
		if cp.Pressed() {
			cp.Scale(0.97, 0.97) // .sf-block-copy:active
		}
		glyph := bc.T3
		if cp.Hovered() {
			// .sf-block-copy:hover { background: var(--l1); color: var(--t1) }
			cp.Background(bc.L1)
			glyph = bc.T1
		}
		// The icon belongs inside the button's children: as a sibling of cp it was
		// laid out after cp's 22 DIP box, painting over the bar's padding with no
		// hit region of its own — the icon looked offset and a click on it missed.
		cp.Children(func() {
			ui.Icon(c, surface.CopyIcon()).Width(13).Height(13).TextColor(glyph)
		})
	})
}

// renderSegmented is .sf-block-seg: a 20 DIP pill on the first hairline holding two
// 18 DIP options, the chosen one on the card colour with a hairline ring.
func renderSegmented(c *ui.Context, store *model.Store, b *model.Block, hasNative bool, bc lensview.BlockColors) {
	raw := store.EffectiveView(b) == model.ViewRaw
	seg := ui.Row(c).Height(20).Radius(6).Padding(1).Gap(1).Background(bc.L1)
	seg.Children(func() {
		opt := func(label string, on bool, set func()) {
			// An option is pointer and assistive-technology only: it takes no
			// keyboard focus, because it edits no text, and the terminal keeps
			// the keys. The radio role and the checked state tell a screen
			// reader which view the block shows.
			e := ui.Row(c).Height(18).Padding(0, 7).Radius(5).Center().
				Label(label).Role(ui.RoleRadio).AccessSelected(on)
			col := bc.T3
			if e.Hovered() || on {
				col = bc.T1 // .sf-block-opt:hover { color: var(--t1) }
			}
			e.Children(func() { ui.Text(c, label).FontSize(11.5).TextColor(col) })
			if on {
				e.Background(bc.Chip).InsetShadow(0, 0, 0, 1, bc.L2)
			}
			if e.Pressed() {
				e.Scale(0.97, 0.97) // .sf-block-opt:active
			}
			e.OnClick(func() {
				set()
				c.Invalidate()
			})
		}
		opt("Native", !raw && hasNative, func() { store.SetMode(b.ID, model.ViewNative) })
		// Raw goes through RequestRaw: a picture's raw view is the image's bytes,
		// which is why the switch is confirmed before the picture is replaced.
		// Every other block switches at once.
		opt("Raw", raw, func() { store.RequestRaw(b.ID) })
	})
}

func renderBody(c *ui.Context, store *model.Store, b *model.Block, native lens.Node, hasNative bool, engine *lens.Engine, viewport ui.Rect, menu func(*ui.Menu), selection *Selection) {
	if store.EffectiveView(b) == model.ViewNative && hasNative && native != nil {
		if progress, ok := native.(lens.ProgressLog); ok {
			renderRaw(c, store, b, viewport, menu, selection)
			lensview.RenderInto(c, lens.Progress{
				Known: true,
				Value: float64(progress.Percent) / 100,
				Label: []lens.Span{{Text: itoa(progress.Percent) + "%"}},
			}, lensScope(store, b), nil)
			return
		}
		renderNative(c, store, b, native, engine, menu, selection)
		return
	}
	renderRaw(c, store, b, viewport, menu, selection)
}

// renderNative draws a lens's own view of a block. The view's text nodes and
// the canonical lines it draws itself (a code line, an ANSI row, a rich
// Markdown block) are rows of the Pane's one transcript selection, registered
// while the view builds, so a drag can start here and end in another command.
// The view's own controls still take their presses; a press the view leaves
// alone feeds the transcript (nativePointer).
func renderNative(c *ui.Context, store *model.Store, b *model.Block, native lens.Node, engine *lens.Engine, menu func(*ui.Menu), selection *Selection) {
	family, size, features := terminalTextFont(c)
	font, dir := ui.Font{Family: family, Size: size, Features: features}, c.Direction()
	lines := linesWithoutBinary(store, b)
	blanks := leadingBlankRows(lines)
	var tr *transcript.Selection
	if selection != nil {
		tr = selection.Transcript
	}
	body := ui.Column(c.Key("native:" + rawKey(store, b))).FillWidth()
	if tr != nil {
		body = nativePointer(c, body, selection)
	}
	// The view registers its own text nodes — a Markdown paragraph, a card's
	// body — as rows of the same selection, so they select by rune.
	var rows *lensview.TextRows
	if tr != nil && selection != nil {
		rows = &lensview.TextRows{
			Selection: tr, Owner: b.ID, Color: selection.Color,
			// A code line or an ANSI row copies the canonical line at its band,
			// even when the view filtered, reordered or rewrote it.
			Lines: lines, Blanks: blanks,
		}
	}
	body.Children(func() {
		// Empty lines the program printed first stay rows: the live grid showed
		// them, so without them the body jumps up when the command ends. The raw
		// text carries empty lines itself; a native view starts at its first row,
		// so the rows are drawn here.
		for i := 0; i < blanks; i++ {
			// A terminal row, not a surface gap: the line was a grid row while
			// it lived, so the first real row must stay where it was.
			e := ui.Text(c, " ").Font(family).FontSize(size).SingleLine()
			if CellRowHeight > 0 {
				e = e.FixedLineHeight(CellRowHeight)
			}
			if tr != nil {
				// The blank rows are output too: a selection that crosses this
				// block reads them from the transcript, whichever view shows.
				tr.AddText(transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: i},
					"", font, dir, e)
			}
		}
		// The view is nested so its committed box says where the projection
		// starts and how tall it is.
		ui.Column(c).FillWidth().Children(func() {
			// The scope keeps a section's collapse state across frames; the lens
			// rebuilds its tree every frame, so a bare bool would be forgotten. A
			// click a row reports goes back to the lens, which decides what it
			// selects and rebuilds its view.
			//
			// The menu follows the selection: a drag over the view's text rows
			// opens the transcript's Copy and Select All; with no selection the
			// body keeps its own menu, whose Copy is the block's raw output.
			lensMenu := menu
			if selection != nil && selection.NativeMenu != nil {
				nativeMenu := selection.NativeMenu(b)
				transcriptMenu := selection.Menu
				lensMenu = func(m *ui.Menu) {
					if tr != nil && !tr.Empty() && transcriptMenu != nil {
						transcriptMenu(m)
						return
					}
					if nativeMenu != nil {
						nativeMenu(m)
					} else if menu != nil {
						menu(m)
					}
				}
			}
			lensview.RenderIntoMenuText(c, native, lensScope(store, b), func(ev lens.Event) {
				if engine != nil {
					engine.Event(b.ID, ev)
				}
				c.Invalidate()
			}, lensMenu, rows)
		})
	})
}

// nativePointer gives a native view the transcript's pointer handling. The
// view is a projection, so a press is not its own rows' to take: it starts the
// transcript's selection, reports the press to the Pane, and is then left
// alone, so a click on one of the view's controls (a row, a disclosure, a
// field) still does what the lens says. Moves that reach the handler while no
// element takes the press extend the selection; the Pane follows the pointer
// itself for presses a control took.
func nativePointer(c *ui.Context, body ui.Element, selection *Selection) ui.Element {
	tr := selection.Transcript
	ox, oy := body.LocalToWindow(0, 0)
	return body.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button == 0 && selection.Press != nil {
				selection.Press()
			}
			if ev.Button != 0 {
				return false
			}
			if selection.Begin != nil {
				selection.Begin()
			}
			if tr.Pointer(ev, ox+ev.X, oy+ev.Y) {
				c.Invalidate()
			}
			return false
		case ui.InputPointerMove:
			// A pointer far above the block is not a drag over it: the window
			// clamps such a point onto the nearest row, which would snap the
			// selection to text the user never pointed at. The Pane follows a
			// drag of its own every frame, so staying quiet here loses nothing.
			if ev.Y < -20 {
				return false
			}
			return tr.Pointer(ev, ox+ev.X, oy+ev.Y)
		case ui.InputPointerUp:
			return tr.Pointer(ev, ox+ev.X, oy+ev.Y)
		}
		return false
	})
}

// linesWithoutBinary returns the block's canonical output lines, or nil for a
// binary block: its raw text renders the bytes for a raw view, which is not
// something a transcript selection should take. The picture's Copy button still
// copies them.
func linesWithoutBinary(store *model.Store, b *model.Block) []string {
	if b.Binary {
		return nil
	}
	return rawLines(store, b)
}

// leadingBlankRows is how many empty output rows the stream begins with. The stream
// starts with the line break that ended the prompt row, and the tap captures it: a
// command whose output starts directly under its prompt has "\nrow1", not "row1".
// That first break is not a row — only the breaks after it are, so `ping` (which
// prints an empty line first: "\n\nPinging") gets one row and `echo` none. Counting
// the first break as a row made every native view and every plain cell start one row
// too low in the app, while the headless fixtures (which had no leading break) did
// not show it.
func leadingBlankRows(lines []string) int {
	n := 0
	for _, line := range lines {
		if line != "" {
			break
		}
		n++
	}
	return n
}

func renderRaw(c *ui.Context, store *model.Store, b *model.Block, viewport ui.Rect, menu func(*ui.Menu), selection *Selection) {
	t := c.Theme()
	lines := rawLines(store, b)
	if lines == nil {
		if !b.Exited {
			ui.Text(c, "(waiting for output)").TextColor(t.TextMuted)
		}
		return
	}
	// The raw text is flow text, as tall as its lines, and its rows join the
	// Pane's one transcript selection, so a drag can start here and end in
	// another command. A very long output folds its middle instead of drawing
	// every row at once; the fold is stated and can be lifted, and Copy still
	// reads the complete output.
	col := ui.Column(c.Key("raw:" + rawKey(store, b))).FillWidth()
	col = transcriptColumn(col, selection)
	box := bodyBox(col)
	col.Children(func() { outputBody(c, store, b, lines, viewport, box, selection) })
}

// renderCell is a command no lens claimed: Terminal leaves it as terminal cells, so
// the flow draws the shared prompt row and the raw output without block chrome
// (no rail, hover bar, Native/Raw switch, copy button or foot).
func renderCell(c *ui.Context, store *model.Store, b *model.Block, viewport ui.Rect, menu func(*ui.Menu), selection *Selection) {
	lines := rawLines(store, b)
	if lines == nil {
		return
	}
	// Cells are flow text too, whatever their count: a long output grows the
	// flow, and the flow's scroll reaches its end.
	col := ui.Column(c.Key("cell:" + rawKey(store, b)))
	col = transcriptColumn(col, selection)
	box := bodyBox(col)
	col.Children(func() { outputBody(c, store, b, lines, viewport, box, selection) })
}

// transcriptColumn gives a body of output rows the terminal's context menu and
// the pointer handling that feeds the transcript selection. The rows join the
// selection the Pane built for the whole scrollback; a press here replaces
// whatever selection was made elsewhere.
func transcriptColumn(col ui.Element, selection *Selection) ui.Element {
	if selection == nil || selection.Transcript == nil {
		return col
	}
	if selection.Menu != nil {
		col = col.ContextMenu(selection.Menu)
	}
	ox, oy := col.LocalToWindow(0, 0)
	col.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			if selection.Press != nil {
				selection.Press()
			}
			if selection.Begin != nil {
				selection.Begin()
			}
		}
		if ev.Kind == ui.InputPointerMove && ev.Y < -20 {
			return false
		}
		return selection.Transcript.Pointer(ev, ox+ev.X, oy+ev.Y)
	})
	return col
}

// renderImages draws the inline pictures a command printed, in the block they
// belong to. They are part of the block rather than a strip above the live
// screen, so they sit in the command's output where the program put them and
// scroll away with it instead of lingering.
func renderImages(c *ui.Context, b *model.Block) {
	if len(b.Images) == 0 {
		return
	}
	scope := "block-image:" + strconv.Itoa(b.ID)
	ui.Column(c).Gap(6).Padding(0, 0, 4, 0).FillWidth().Children(func() {
		for _, img := range b.Images {
			lensview.RenderInto(c, lens.Image{Data: img.Data, Path: img.Path, Alt: img.Alt}, scope, nil)
		}
	})
}

// CellRowHeight is one row of the terminal's grid, in DIPs. The flow that draws the
// live grid sets it (the height it measured for a cell); a plain cell's rows were
// grid rows, so they take that exact height even though the theme's wrapped text is
// shorter. Zero leaves the text its natural height.
var CellRowHeight float32

// monoFamily is the terminal's configured family list, which the block
// chrome's monospace bits (the run time, the foot's command name) use too.
// The resolved --mono stack is the fallback when no terminal font was reported.
func monoFamily() string {
	if family, _ := surface.TerminalFont(); family != "" {
		return family
	}
	return surface.MonoFamily()
}

// terminalTextFont is the font the terminal draws with, for the rows this
// package renders as terminal output (a plain cell, a block's raw text). They
// were grid rows a moment ago, so they must use the configured terminal family
// and size rather than the UI theme's: otherwise every glyph changes width and
// the text shifts when a command moves into a block. The fallbacks match
// appview's cell measurement.
func terminalTextFont(c *ui.Context) (family string, size float32, features string) {
	family, size = surface.TerminalFont()
	features = surface.TerminalFontFeatures()
	if family == "" {
		family = "monospace" // the terminal plugin's own default
	}
	if size <= 0 {
		size = 13
		if t := c.Theme(); t != nil && t.FontSize > 0 {
			size = t.FontSize
		}
	}
	return family, size, features
}

// rawFoldAbove is the line count past which a raw body folds its middle. Every
// line is a text node and a transcript row, so a block of tens of thousands of
// lines cost its full length to draw on every frame, whether or not it was on
// screen. The fold keeps the first output and the newest output visible and
// states how much it hid; Copy and RawText still see every line.
const (
	rawFoldAbove = 1000
	rawFoldHead  = 500
	rawFoldTail  = 500
)

// rawFold remembers which long outputs the user expanded. The map is keyed by
// the block's run (rawKey), so a new run does not inherit an old fold state.
var (
	rawFoldMu   sync.Mutex
	rawExpanded = map[string]bool{}
)

func rawFoldGet(key string) bool {
	rawFoldMu.Lock()
	defer rawFoldMu.Unlock()
	return rawExpanded[key]
}

func rawFoldSet(key string, on bool) {
	rawFoldMu.Lock()
	defer rawFoldMu.Unlock()
	if on {
		if len(rawExpanded) > 256 {
			rawExpanded = map[string]bool{}
		}
		rawExpanded[key] = true
		return
	}
	delete(rawExpanded, key)
}

// outputBody draws a raw or cell body's rows. A finished body with a cell
// size and width builds only the rows in view (see outputVirtualBody); else a
// short output is drawn as it is, and a folded long one draws its head, a
// notice naming the hidden lines, and its tail. The fold hides drawing work
// only: the canonical lines stay complete for Copy.
func outputBody(c *ui.Context, store *model.Store, b *model.Block, lines []string, viewport, box ui.Rect, selection *Selection) {
	total := len(lines)
	key := rawKey(store, b)
	expanded := rawFoldGet(key)
	// A finished raw/cell body builds only the rows in view whenever the grid
	// gives it a cell size and width; a visible block holding a thousand lines
	// would otherwise build all of them every frame.
	virtual := b.Exited && CellRowHeight > 0 && CellWidth > 0
	if total <= rawFoldAbove {
		if virtual {
			outputVirtualBody(c, store, b, lines, viewport, box, selection)
		} else {
			outputRows(c, b, lines, 0, selection)
		}
		return
	}
	if expanded {
		if virtual {
			outputVirtualBody(c, store, b, lines, viewport, box, selection)
		} else {
			outputRows(c, b, lines, 0, selection)
		}
		rawFoldToggle(c, key, total, false)
		return
	}
	outputRows(c, b, lines[:rawFoldHead], 0, selection)
	rawFoldToggle(c, key, total, true)
	outputRows(c, b, lines[total-rawFoldTail:], total-rawFoldTail, selection)
}

// rawFoldToggle draws the fold's control: how many lines are hidden, or the
// way back to the folded view.
func rawFoldToggle(c *ui.Context, key string, total int, folded bool) {
	label := "Show fewer lines"
	if folded {
		hidden := total - rawFoldHead - rawFoldTail
		unit := "lines"
		if hidden == 1 {
			unit = "line"
		}
		label = fmt.Sprintf("%d more %s · Show all lines", hidden, unit)
	}
	notice := ui.Text(c, label).
		TextColor(c.Theme().TextMuted).
		FontSize(c.Theme().FontSize - 1)
	notice.OnClick(func() {
		rawFoldSet(key, folded)
		c.Invalidate()
	})
	// The body column's transcript handler takes the press before a clickable
	// child sees it, and its selection hit falls back to the nearest row (this
	// label sits between rows), swallowing the click. A handler of its own
	// that declines every event lets the press fall through to the button.
	notice.HandleInput(func(ui.InputEvent) bool { return false })
}

// outputRows uses the grid's row pitch so a command ending does not move the
// output or the prompt below it. Each line is one transcript row drawn as a
// native text node, so the selection is a span background behind the glyphs:
// the drag's selection picks it up, and the Copy chord reads the canonical line
// rather than the drawn one (a blank line is a space so the flow keeps its
// height). first is the canonical index of lines[0], so a folded body's tail
// keeps the transcript row numbers it has in the full output.
func outputRows(c *ui.Context, b *model.Block, lines []string, first int, selection *Selection) {
	family, size, features := terminalTextFont(c)
	font := ui.Font{Family: family, Size: size, Features: features}
	dir := c.Direction()
	var tr *transcript.Selection
	if selection != nil {
		tr = selection.Transcript
	}
	for i, line := range lines {
		txt := " "
		if line != "" {
			txt = line
		}
		key := transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: b.EvictedLines + first + i}
		// A line's source is the canonical line without the blank cells past
		// its text, as the cell rows trim them; an inner blank line stays an
		// empty line.
		m := seltext.Plain(strings.TrimRight(line, " "))
		spans := []ui.Span{{Text: txt}}
		if tr != nil {
			if from, to, ok := tr.NativeRange(key); ok {
				spans = seltext.Paint(spans, from, to+1, selection.Color)
			} else if len(m.Runes) == 0 {
				// A blank line draws one space but has no rune to name; the
				// space is the whole row, so it takes the background when the
				// selection covers the row.
				if _, _, ok := tr.Cover(key); ok {
					spans = seltext.Paint(spans, 0, 1, selection.Color)
				}
			}
		}
		e := ui.RichText(c, spans...).Font(family).FontSize(size)
		if CellRowHeight > 0 {
			e = e.FixedLineHeight(CellRowHeight)
		}
		if tr == nil {
			continue
		}
		tr.AddNative(key, transcript.NativeText{Model: m, Spans: spans, Font: font, Dir: dir}, e)
		// The row's box in the frame it paints is where the next pointer
		// event hits it, not where it sat before a scroll.
		e.Draw(func(_ *ui.Painter, r ui.Rect) { tr.SetNativeRect(key, r) })
	}
}

// rawLines is the complete text both a raw block and a plain cell draw: the
// streamed output while a command runs, and the full finished output after,
// without any line truncation.
func rawLines(store *model.Store, b *model.Block) []string {
	// The store owns the canonical form: the prompt's own break and trailing
	// blank lines are not output, and inner blank lines stay empty. A running
	// block's partial stream and a finished binary block are handled there.
	return store.RawLines(b.ID)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// lensScope keys the lens view's interactive state by the block's run, so a new
// run (after Clear, or in another store) does not inherit a collapsed section.
func lensScope(store *model.Store, b *model.Block) string {
	return "block-" + rawKey(store, b)
}

// rawKey identifies one block run: the store resets its ids on Clear, so the
// block's start time keeps a new run from inheriting an old state.
func rawKey(store *model.Store, b *model.Block) string {
	return strconv.FormatUint(store.UID(), 10) + ":" + itoa(b.ID) + "@" +
		strconv.FormatInt(b.Started.UnixNano(), 10)
}
