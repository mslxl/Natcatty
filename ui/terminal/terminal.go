// Package terminal is a terminal for MyGo's native UI: a view over a
// remote shell, with the terminal emulator of Ghostty, libghostty-vt, and
// draws it with package ui.
//
//	term, err := terminal.New(terminal.Options{Conn: conn})
//	...
//	mygo.NewWindow(mygo.WindowOptions{Title: "Terminal", Content: ui.View(func(c ui.Frame) {
//		terminal.View(c, term).Fill()
//	})})
//
// It does what terminals do: colors, styles and Unicode (wide characters,
// emoji, grapheme clusters), the scrollback with reflow on resize, the
// alternate screen of full-screen programs, the keyboard as legacy
// sequences or the Kitty keyboard protocol, mouse reporting, bracketed
// paste, focus reports, synchronized output, hyperlinks (OSC 8), titles,
// the working directory (OSC 7) and the clipboard (OSC 52, OSC 5522),
// which programs write through by default and read as Options.ClipboardRead
// allows. A terminal shown by a Pane draws its grid there and owns the
// selection (see ui/terminal/appview): a drag selects cells, a double click
// words and a triple click lines. This package's own View paints a bare
// terminal and leaves selection to its caller.
//
// libghostty-vt is a native library loaded at run time, with no cgo. On
// desktop, `mygo build` and `mygo dev` put the build this package binds
// into the app, and programs run without them, as with `go run` and `go
// test`, download it once into the user's cache. Phones have no loader
// yet: Load reports an error there until the static backend lands. See
// LibraryPath.
package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/terminal/internal/vt"
)

// Padding is the room around a terminal's grid, in DIPs (Options.Padding).
type Padding struct{ X, Y float32 }

// PaddingColor is what the padding around a terminal's grid shows
// (Options.PaddingColor), as Ghostty's window-padding-color.
type PaddingColor int

const (
	// PaddingBackground shows the terminal's background, or nothing when
	// it is Transparent.
	PaddingBackground PaddingColor = iota
	// PaddingExtend extends the backgrounds of the cells nearest to the
	// padding into it: a row's beside it, the top and the bottom rows'
	// above and below the grid, as Ghostty's extend: those of rows whose
	// every cell has a background of its own, as a full-screen program
	// painting its own background has, so that a shell's highlights, a
	// program's tabs or the box it draws keep to their cells. A lone
	// character in inverse video, as a program draws its own cursor,
	// keeps its background in its cell.
	PaddingExtend
	// PaddingExtendAlways extends the backgrounds of every row's cells
	// nearest to the padding, as Ghostty's extend-always, but for a lone
	// character in inverse video's.
	PaddingExtendAlways
)

// Options configure a terminal.
type Options struct {
	// ShellIntegration marks the prompt so resizing can clear its old
	// layout before the shell redraws it, including right and multiline
	// prompts. The source must supply OSC 133 prompt markers and redraw
	// its prompt on resize.
	ShellIntegration bool
	// Conn connects the terminal to something other than a program, such
	// as a remote shell: what the terminal reads from it shows, and what
	// is typed is written to it. It is required; natcatty has no local
	// program path. A
	// Conn with a method Resize(cols, rows int) error is told the size;
	// one with ResizePixels(cols, rows, cellWidth, cellHeight int) error
	// is told it with the size of a cell in pixels instead, which the
	// other end needs to answer a program's size queries and to read
	// pointer reports in pixels (mode 1016) as this terminal sends them.
	// A Conn with UseTheme(theme *Theme) error is told the colors the view
	// shows, for the other end to answer a program's questions about them
	// (Terminal.UseTheme).
	Conn io.ReadWriteCloser
	// ResizeByConn leaves the size of the screen to whoever reads Conn:
	// the view tells Conn the size it fits, with its Resize, and the
	// screen takes a size only as Terminal.Resize sets it. A client of a
	// server that keeps the session's terminal, as a multiplexer's, calls
	// Resize where the server's output says the server resized, so that
	// its screen lays out each byte at the size the server's did. Resized
	// at once, as the view resizes it otherwise, the screen would lay out
	// at the new size the output the program wrote for the one before,
	// which the server laid out at that one: a line would wrap here and
	// not there, and the program's next redraw, which moves the cursor
	// from where it thinks it is, would land elsewhere, as the server's
	// screen would show to the next client attaching.
	ResizeByConn bool
	// NoExitMessage leaves out the dim line the terminal writes on its
	// screen when the program ends, "[Process exited]" ("[Disconnected]"
	// with Conn), for an app that says so itself or closes the view.
	// OnExit, Done and ExitCode are the same either way.
	NoExitMessage bool

	// Font is the font of the text: the system's monospaced font at 13
	// DIPs when zero.
	Font Font
	// Theme sets the colors, and DarkTheme those in dark windows when set,
	// as Ghostty's theme = light:…,dark:… does (GhosttyTheme returns
	// Ghostty's themes). Without either, the terminal follows the window's
	// light or dark appearance, with LightTheme and DarkTheme. Until a
	// view shows the terminal, or UseTheme gives it other colors, programs
	// asking its colors get Theme's.
	Theme, DarkTheme *Theme
	// Cursor is the shape of the cursor, which programs may change, and
	// NoBlink keeps it from blinking unless a program asks it to.
	Cursor  CursorStyle
	NoBlink bool
	// CursorAnimation animates the cursor's movement, as Neovide does. Its
	// zero value disables animation, so terminals nobody sees, as a
	// mirror's or a diagnostic one, draw a still cursor; an app gives the
	// terminals it shows DefaultCursorAnimation or the user's settings.
	// SetCursorAnimation changes it.
	CursorAnimation CursorAnimation
	// Scrollback is about how many bytes of output the terminal keeps above
	// the screen: 10 MB when zero, none when negative.
	Scrollback int
	// ScrollMultiplier scales how far the wheel and the touchpad scroll, as
	// Ghostty's mouse-scroll-multiplier. SetScrollMultiplier changes it.
	ScrollMultiplier ScrollMultiplier
	// OptionAsAlt makes Option on macOS the Alt key of programs (Meta),
	// rather than the key that types accented letters and symbols.
	OptionAsAlt bool
	// CopyOnSelect copies what the pointer selects as the selection
	// ends, and what Select All selects: CopyOnSelectClipboard to the
	// clipboard, as Ghostty's copy-on-select = clipboard. Ghostty's
	// primary, the selection clipboard of Linux, is not there: ui has
	// none. SetCopyOnSelect changes it.
	CopyOnSelect CopyOnSelect
	// Keybinds bind keys to actions over DefaultKeybinds, as Ghostty's
	// keybind option: a binding replaces the defaults of its key and
	// modifiers, and one to ActionNone unbinds them, so that the program
	// gets the key. NoDefaultKeybinds starts from none, as Ghostty's
	// keybind = clear. OnKey sees keys first; see View.
	Keybinds          []Keybind
	NoDefaultKeybinds bool
	// RightClick is what a secondary click does, as Ghostty's
	// right-click-action: show the context menu when zero. A program that
	// takes the mouse gets the click instead, unless Shift is held.
	RightClick RightClickAction
	// NoClipboardWrite keeps programs from writing to the clipboard (OSC
	// 52, OSC 5522), as Ghostty's clipboard-write = deny. Writes go
	// through unless it is set; reads are governed by ClipboardRead.
	NoClipboardWrite bool
	// ClipboardRead is what programs get when they read the clipboard
	// (OSC 52 with "?", OSC 5522): ClipboardDeny by default, so reads
	// stay refused — refused with EPERM for OSC 5522 — until an app opts
	// in, where Ghostty asks by default: a terminal that can ask needs a
	// view, and one nobody shows leaves reads pending. What a paste
	// offered a program is answered whatever the policy (see PasteData).
	ClipboardRead ClipboardAccess
	// Transparent leaves the terminal's background undrawn, so that what
	// is under the view shows through, as the window's material or an
	// element's translucent background, as Ghostty's background-opacity
	// does: cells with a background color of their own still draw it, and
	// so does the terminal a background a program set (OSC 11).
	// Give the theme the background the view shows on, which the text
	// under a block cursor takes.
	Transparent bool
	// Padding is the room around the grid, in DIPs, across (X) and down
	// (Y), as Ghostty's window-padding-x and window-padding-y: 6 across
	// and 4 down when zero; a negative value leaves none.
	Padding Padding
	// PaddingColor is what the padding shows, as Ghostty's
	// window-padding-color: the background (PaddingBackground, the zero
	// value), or the backgrounds of the cells nearest to it
	// (PaddingExtend, PaddingExtendAlways), so that a full-screen
	// program's colors reach the edges of the view.
	PaddingColor PaddingColor
	// MinimumContrast is the least contrast text has with its background,
	// as Ghostty's minimum-contrast: a WCAG ratio from 1 (none, as when
	// zero) to 21 (black on white). Text with less, as a program's light
	// gray on a light theme, darkens or lightens as little as reaches it,
	// keeping its hue. SetMinimumContrast changes it.
	MinimumContrast float32
	// ImageLimit is the most bytes the images programs show take (the
	// Kitty graphics protocol), as Ghostty's image-storage-limit: 320 MB
	// when zero; a negative limit refuses images, for programs to show
	// something else.
	ImageLimit int64

	// OnTitle, OnExit, OnBell and OnNotify run on a goroutine of the
	// terminal when a program sets the title, when the program (or Conn)
	// ends, when it rings the bell, and when it asks for a desktop
	// notification (OSC 9, OSC 777). Calls to the terminal are safe in
	// them.
	OnTitle  func(title string)
	OnExit   func(code int)
	OnBell   func()
	OnNotify func(title, body string)
	// OnPasteStatus tells how a paste goes that a program reads itself
	// (mode 5522, see PasteData), on a goroutine of the terminal: offered,
	// then sending as the program reads, then sent; or not taken when the
	// program has not read it 5 seconds after the offer was written, as a
	// program that does not read pastes, or one far away over a slow link.
	// A paste of no text to a program that reads neither the clipboard nor
	// bracketed pastes, which pastes nothing, tells PasteNoText. An app
	// shows a large image's progress, or why nothing pasted, this way.
	OnPasteStatus func(p PasteProgress)
	// OnClipboardRequest asks the app before a program reads the
	// clipboard, when ClipboardRead is ClipboardAsk; without it the
	// terminal draws its own prompt in the view. It runs on the main
	// thread, with what the program asked for; Allow or Deny answers the
	// request, in the hook or later and from any goroutine, and the first
	// of them wins. A request the hook leaves unanswered stays pending,
	// as does a read of a terminal no view shows.
	OnClipboardRequest func(req ClipboardRequest)
	// OnCopy runs on the main thread after the terminal writes text to the
	// clipboard: the user's copy (ActionCopy's keys, the context menu, a
	// secondary click), a selection Options.CopyOnSelect copied, or a
	// program's (OSC 52), as by tells. An app may say so, as Ghostty's
	// app-notifications = clipboard-copy does with a toast.
	OnCopy func(text string, by CopySource)
	// OnSearch runs on the main thread as the status of the search
	// changes (Terminal.Search): as matches are found and selected, and
	// once the search ends, with a zero status. A find bar shows its
	// "1 of 3" this way.
	OnSearch func(s SearchStatus)

	// OpenLink takes what a Command+click (Control+click elsewhere)
	// opens: a hyperlink (OSC 8), a URL printed as text, or, only with
	// OpenLink set, a file path printed as text (absolute, ~/, ./ or ../,
	// one with a slash, or a file name with an extension), as printed, a
	// :line:col suffix included; a relative one is the program's, as of
	// Dir. It runs on the main thread and reports whether it opened the
	// link; a hyperlink or a URL it leaves, or every one when it is nil,
	// opens with the system (Context.OpenURL), and a path it leaves does
	// nothing.
	OpenLink func(link string) bool
	// OnPaste sees a paste of the clipboard (ActionPaste's keys, a Paste
	// menu item, a secondary click with RightClickPaste) before the
	// program gets it, on the main thread, with every format the
	// clipboard holds, read as the paste starts. It reports whether it
	// took the paste; a paste taken sends nothing, as when an app uploads
	// the clipboard's files or image (d.Files, transfer.PNG) for a remote
	// program, then pastes their paths with Paste.
	OnPaste func(d transfer.Data) bool
	// OnDrop sees the paths of files dropped on the terminal before it
	// pastes them, escaped for a shell, on the main thread, and reports
	// whether it took the drop; a drop taken sends nothing, as when an app
	// uploads the files for a remote program, then pastes their paths
	// there with Paste.
	OnDrop func(paths []string) bool
	// OnKey sees a key press before Keybinds and before the terminal
	// encodes it, on the main thread, and reports whether it took the key;
	// a key taken sends nothing, neither the text it types nor its
	// release. Unlike a shortcut of an element around the view, which runs
	// with the next frame, it keeps its place among the keys typed after
	// it, as does what it sends with Send. A key that only types text may
	// come as its text alone, as on Linux, which OnKey does not see.
	OnKey func(mods ui.Modifiers, key ui.Key) bool
	// OnScroll sees the wheel scroll the view by whole rows, negative up
	// (a mouse wheel's notch is three, or on Windows as many as its "lines
	// to scroll" setting asks), before the terminal scrolls its
	// scrollback, on the main thread, and reports whether it took the
	// scroll; a scroll taken moves nothing. It
	// is not asked while a program takes the wheel: as the mouse, unless
	// Shift is held, or, on a full-screen program's screen, as arrow keys
	// (alternate scroll, which "\x1b[?1007l" turns off). It suits a Conn
	// whose history lives at the other end, as a remote multiplexer
	// streaming only its screen.
	OnScroll func(rows int) bool
	// OnZoom sees a zoom, on the main thread: the wheel with Control held
	// (Command on macOS), before OnScroll and a program that takes the
	// mouse, or a key bound to a font size action. It reports whether it
	// took the zoom, as an app that sizes all its text at once does; a
	// zoom it leaves, or every one without it, changes the terminal's font
	// size, a DIP a step, as Ghostty's increase_font_size:1 does, and back
	// to Font's size on a reset. Returning true from every zoom turns
	// zooming off.
	OnZoom func(z Zoom) bool
	// OnClear sees the user's clear on the main thread, before the
	// terminal clears: ClearScreen for ActionClearScreen's keys and the
	// context menu's Clear. It reports
	// whether it took the clear; a clear taken clears nothing here. A
	// terminal that shows a server's (see Mirror) takes it, for the
	// server's terminal to clear (Terminal.ClearScreen), which the next
	// frame shows: cleared here
	// alone, the server's frames, drawn from a screen still full, would
	// bring rows back wrong. It is not asked on a full-screen program's
	// screen, which ActionClearScreen leaves alone.
	OnClear func(c Clear) bool
}

// Clear is what the user clears (Options.OnClear).
type Clear int

const (
	// ClearScreen clears the scrollback and the screen above the cursor's
	// line (ActionClearScreen and the context menu's Clear,
	// Terminal.ClearScreen).
	ClearScreen Clear = iota
	// ClearScrollback clears the scrollback (Terminal.ClearScrollback).
	//
	// Deprecated: the context menu's Clear, which asked it as Clear
	// Scrollback, clears as ActionClearScreen does: OnClear is asked
	// ClearScreen.
	ClearScrollback
)

// CopySource is what copied text to the clipboard (Options.OnCopy).
type CopySource int

const (
	// CopyUser is the user's copy: ActionCopy's keys, the context menu's
	// Copy, or a secondary click that copies (RightClickCopy,
	// RightClickCopyOrPaste).
	CopyUser CopySource = iota
	// CopySelect is a selection Options.CopyOnSelect copied as it ended,
	// or as Select All made it.
	CopySelect
	// CopyProgram is a program's write to the clipboard (OSC 52).
	CopyProgram
)

// ClipboardAccess is what programs get when they read the clipboard
// (Options.ClipboardRead).
type ClipboardAccess int

const (
	// ClipboardDeny refuses a read: an empty clipboard for OSC 52, an
	// EPERM status for the Kitty protocol's OSC 5522. It is the zero
	// value, so reads stay refused until an app opts in.
	ClipboardDeny ClipboardAccess = iota
	// ClipboardAllow answers a read with what the clipboard holds.
	ClipboardAllow
	// ClipboardAsk asks the app first: Options.OnClipboardRequest when
	// set, else the terminal's own prompt in the view.
	ClipboardAsk
	// ClipboardForward leaves OSC 52 reads to the terminals that show
	// this one's Mirror frames, which pass them on: the terminal answering
	// is theirs, with their clipboard and their policy. This one answers
	// nothing, and refuses the Kitty protocol's reads (OSC 5522).
	ClipboardForward
)

// CursorStyle is the shape of the cursor.
type CursorStyle int

const (
	CursorBlock CursorStyle = iota
	CursorBar
	CursorUnderline
)

// CursorAnimation configures the view's cursor animation: how the cursor
// glides from cell to cell and which effects trail it or burst where it
// lands. Its zero value disables animation.
type CursorAnimation struct {
	// Enabled turns movement animation and VFX on.
	Enabled bool
	// Length is how long a full move takes; zero means 150 ms.
	Length time.Duration
	// TrailSize is 0..1: how much the cursor stretches along its path, 1
	// the most (leading corners arrive first), 0 never.
	TrailSize float32
	// VfxModes names the effects to draw, in drawing order: railgun,
	// torpedo, pixiedust, sonicboom, ripple and wireframe. Empty means
	// none; unknown names are ignored.
	VfxModes []string
	// ParticleLimit caps live particles per trail mode; zero means 64.
	// Phones pass 24.
	ParticleLimit int
}

// DefaultCursorAnimation returns the desktop defaults: animation on, 150 ms
// moves, maximum trail, no VFX and a 64-particle limit.
func DefaultCursorAnimation() CursorAnimation {
	return CursorAnimation{
		Enabled:       true,
		Length:        150 * time.Millisecond,
		TrailSize:     1.0,
		ParticleLimit: 64,
	}
}

// cursorSequence is the DECSCUSR sequence for a cursor shape and blink
// preference. Odd shapes blink and even ones are steady, as xterm's.
func cursorSequence(style CursorStyle, blink bool) string {
	shape := 1
	switch style {
	case CursorBar:
		shape = 5
	case CursorUnderline:
		shape = 3
	}
	if !blink {
		shape++
	}
	return "\x1b[" + strconv.Itoa(shape) + " q"
}

// ScrollMultiplier scales scrolling (Options.ScrollMultiplier), as
// Ghostty's mouse-scroll-multiplier = precision:…,discrete:….
type ScrollMultiplier struct {
	// Precision scales a touchpad's scrolling, and other scrolling by
	// distance: 1 when zero.
	Precision float32
	// Discrete is how many rows a notch of a mouse wheel scrolls: 3 when
	// zero. On Windows, which sends notches as lines of its "lines to
	// scroll" setting, it scales those as 3 would be the setting's.
	Discrete float32
}

// rows turns the DIPs a scroll event moved into the rows it scrolls, with
// cells ch DIPs high, on goos.
func (m ScrollMultiplier) rows(dy, ch float32, precise bool, goos string) float32 {
	if precise {
		if m.Precision > 0 {
			dy *= m.Precision
		}
		return dy / ch
	}
	rows := wheelRows(dy, goos)
	if m.Discrete > 0 {
		rows *= m.Discrete / 3
	}
	return rows
}

// CopyOnSelect is where a selection is copied as it ends
// (Options.CopyOnSelect).
type CopyOnSelect int

const (
	// CopyOnSelectNone copies nothing, as Ghostty's none.
	CopyOnSelectNone CopyOnSelect = iota
	// CopyOnSelectClipboard copies to the clipboard, as Ghostty's
	// clipboard.
	CopyOnSelectClipboard
)

// RightClickAction is what a secondary click does (Options.RightClick), as
// Ghostty's right-click-action.
type RightClickAction int

const (
	// RightClickContextMenu shows the context menu: Copy, Paste, Select
	// All and Clear.
	RightClickContextMenu RightClickAction = iota
	// RightClickPaste lets go of the selection and pastes.
	RightClickPaste
	// RightClickCopy copies the selection and lets go of it.
	RightClickCopy
	// RightClickCopyOrPaste copies the selection and lets go of it, or
	// pastes when there is none, as Windows Terminal's secondary click.
	RightClickCopyOrPaste
	// RightClickIgnore does nothing.
	RightClickIgnore
)

// Zoom is a change of the font's size the user asks for (Options.OnZoom).
type Zoom struct {
	// Steps is how many steps, larger positive: a notch of the wheel
	// rolled up, or a press of a key bound to ActionIncreaseFontSize, is
	// 1. A trackpad's moves add up to notches.
	Steps int
	// Reset asks for the size of Font back (ActionResetFontSize).
	Reset bool
}

// PasteStatus is how a paste a program reads itself goes (OnPasteStatus).
type PasteStatus int

const (
	// PasteOffered: the program was told what the paste holds.
	PasteOffered PasteStatus = iota
	// PasteSending: the program reads it, and Sent of Total went so far.
	PasteSending
	// PasteSent: all of it went.
	PasteSent
	// PasteNotTaken: the program has not read it 5 seconds after it was
	// offered. It may still, as long as no other paste comes.
	PasteNotTaken
	// PasteNoText: the paste had no text, as only an image, and the
	// program reads neither the clipboard nor bracketed pastes (mode
	// 2004), so nothing was pasted. A program that takes bracketed
	// pastes gets an empty one.
	PasteNoText
)

// PasteProgress is how a paste a program reads itself goes
// (OnPasteStatus).
type PasteProgress struct {
	Status PasteStatus
	// Sent and Total count the bytes of the reply written to the program,
	// encoded as the protocol sends them (base64 and its packets), for
	// PasteSending and PasteSent: Total is known once the program reads.
	Sent, Total int64
}

// ClipboardRequest is a program's read of the clipboard that the app is
// asked about (Options.OnClipboardRequest).
type ClipboardRequest struct {
	// Mimes are the MIME types the program asked for, in order of
	// preference; empty when it asked only for what is available.
	Mimes []string
	// List tells that it asked for the types available (the Kitty
	// protocol's targets listing), which is answered without asking.
	List bool
	// Primary is the selection clipboard of X11 (OSC 52's "s"/"p").
	Primary bool
	// Text is what the clipboard held as text when the request was seen,
	// for a prompt about it.
	Text string

	req *clipboardRequest
}

// Allow answers the request with what the clipboard holds.
func (r *ClipboardRequest) Allow() { r.answer(1) }

// Deny refuses the request.
func (r *ClipboardRequest) Deny() { r.answer(2) }

// answer records the first of Allow and Deny, from any goroutine, and
// asks for the frame that answers the request.
func (r *ClipboardRequest) answer(a int8) {
	if r == nil || r.req == nil {
		return
	}
	t := r.req.t
	t.mu.Lock()
	first := r.req.answer == 0
	if first {
		r.req.answer = a
	}
	t.mu.Unlock()
	if first {
		t.redraw()
	}
}

// Terminal is a terminal emulator and the program it runs. Its methods are
// safe from any goroutine.
type Terminal struct {
	opts Options
	in   inputQueue

	// quoting is how dropped files' paths are quoted, for the program's
	// shell.
	quoting quoting

	// mu guards the emulator, which the reader changes and frames read.
	// Lock order: callers outside this package may hold their own lock while
	// reading the screen through SubmittedLine — the capture tap does, on the
	// input path — so nothing under mu may call back into the conn, the input
	// queue's consumer, or any session-level code synchronously. Replies and
	// writes only push to the async queue; callbacks fire after unlocking.
	mu      sync.Mutex
	term    *vt.Terminal
	size    gridSize
	asked   gridSize // what the view last asked Conn for, with ResizeByConn
	events  events
	closed  bool
	clipOut []string // what programs copied, for the view to write
	// prompt is guarded by mu too.
	prompt promptTracker

	// lineStartHeld says the cursor sits on a row's first column because a
	// write ended in a line feed or a carriage return and the line that
	// follows (a prompt, a gutter) has not been drawn yet; lineStartCol is
	// the last column that was the terminal's, which frames draw instead.
	// syncHoldCol is the column a program's synchronized update (mode 2026)
	// started from, or -1. Frames read all three without t.mu, so they are
	// atomic.
	lineStartHeld atomic.Bool
	lineStartCol  atomic.Int64
	syncHoldCol   atomic.Int64

	// clipForward are reads of the clipboard for a Mirror to pass on, with
	// ClipboardForward: whether each is of the primary selection. The
	// first Mirror to frame takes them, as one terminal answers a read.
	clipForward []bool
	// mirrors are the terminal's Mirrors, each of which passes on what
	// programs copy.
	mirrors []*Mirror
	// clipReads are reads of the clipboard waiting for the main thread to
	// answer them: a frame takes them, reads the clipboard and writes the
	// reply (see view.answerReads).
	clipReads []*clipboardRequest
	// offer is what the last paste offered a program that reads the
	// clipboard itself (mode 5522), until it reads it; replying tells
	// that what WritePTY gets next is the reply to its read, which it
	// sends in pieces that report their progress. The answers of reads
	// the main thread writes hold t.mu too (view.finishRead).
	offer    *pasteOffer
	replying bool
	// binds are the keys bound to actions; fontSize is the size zooms
	// set, 0 for the font's.
	binds    []Keybind
	fontSize float32
	// src is the Conn the terminal is connected to; set in New.
	src io.ReadWriteCloser

	srcOnce sync.Once
	srcErr  error
	// connMu guards the size and the theme Conn is told, from a goroutine
	// at a time, and those it was told.
	connMu               sync.Mutex
	connSize, connSent   gridSize
	connTheme, themeSent *Theme
	connBusy             bool

	// rmu guards what frames draw from: the render state, which a
	// program's synchronized update (mode 2026) holds.
	rmu       sync.Mutex
	rs        *vt.RenderState
	held      bool
	heldSince time.Time

	draw     atomic.Pointer[func()] // asks for a frame of the view
	done     chan struct{}
	doneOnce sync.Once
	code     atomic.Int64

	// find is the search, while one goes (Search).
	find search

	// rev counts changes to the emulator's visible state (output, resize,
	// reset). SnapshotTail caches its replay by rev.
	rev uint64
	// tail is the cached replay of the screen and the newest scrollback rows,
	// for a view that only needs the tail. Guarded by mu.
	tail tailSnapshot

	// curTheme is the view's theme, for the program's questions; t.mu
	// guards it. v is the view's state, on the main thread.
	curTheme *Theme
	v        *view

	// keyEnc encodes keys for the accessory bar (SendKey), with the modes
	// in effect at the time; t.mu guards it.
	keyEnc *vt.KeyEncoder
}

// gridSize is the size of the screen in cells and of a cell in pixels.
type gridSize struct{ cols, rows, cellW, cellH int }

// events are what a program did while the reader wrote its output, for
// the callbacks, which run once the lock is released.
type events struct {
	title  bool
	bells  int
	notify [][2]string
}

// New makes a terminal connected to opts.Conn, which is required: it
// carries what the remote shell writes and what the terminal sends it.
func New(opts Options) (*Terminal, error) {
	if err := Load(); err != nil {
		return nil, err
	}
	opts.Font.Features = append([]string(nil), opts.Font.Features...)
	t := &Terminal{opts: opts, done: make(chan struct{})}
	t.syncHoldCol.Store(-1)
	t.binds = keybinds(&opts)
	t.size = gridSize{80, 24, 8, 16}
	var err error
	t.term, err = vt.NewTerminal(80, 24, vt.Effects{
		WritePTY: func(p []byte) {
			if !t.replying {
				t.in.push(append([]byte(nil), p...))
				return
			}
			t.replying = false
			t.sendReply(p)
		},
		Bell:         func() { t.events.bells++ },
		TitleChanged: func() { t.events.title = true },
		RenderHold:   t.renderHold,
		Clipboard: func(text string, primary bool) bool {
			if primary || t.opts.NoClipboardWrite {
				return false
			}
			t.clipOut = queue(t.clipOut, text)
			for _, m := range t.mirrors {
				m.clipOut = queue(m.clipOut, text)
			}
			t.redraw()
			return true
		},
		ClipboardRead: t.clipboardRead,
		Size:          func() (int, int, int, int) { return t.size.cols, t.size.rows, t.size.cellW, t.size.cellH },
		Dark:          func() bool { return t.curTheme == nil || t.curTheme.dark() },
		Notify: func(title, body string) {
			t.events.notify = append(t.events.notify, [2]string{title, body})
		},
	})
	if err != nil {
		return nil, err
	}
	t.term.SetTerminfoName("xterm-256color")
	switch {
	case opts.ImageLimit == 0:
		t.term.SetImageLimit(320 << 20)
	case opts.ImageLimit > 0:
		t.term.SetImageLimit(uint64(opts.ImageLimit))
	}
	// Grapheme clusters take the cells of their width, as in Ghostty:
	// emoji with modifiers and joined emoji take two.
	t.term.SetModeDefault(vt.ModeGraphemes, true)
	switch {
	case opts.Scrollback < 0:
		t.term.SetScrollback(0)
	case opts.Scrollback > 0:
		t.term.SetScrollback(opts.Scrollback)
	default:
		t.term.SetScrollback(10 << 20)
	}
	t.term.SetDefaultCursor(vtCursor(opts.Cursor), !opts.NoBlink)
	if t.rs, err = vt.NewRenderState(); err != nil {
		t.term.Free()
		return nil, err
	}
	// Programs asking the colors before a view shows the terminal, or in
	// one no view shows, get the theme asked for.
	t.UseTheme(opts.Theme)
	if opts.Conn == nil {
		t.rs.Free()
		t.term.Free()
		return nil, errors.New("terminal: Options.Conn is required")
	}
	t.src = opts.Conn
	t.quoting = quotingFor(runtime.GOOS, "")
	if opts.ShellIntegration {
		t.term.Write([]byte(promptRedraw))
	}
	t.run()
	return t, nil
}

// run reads the output and writes the input of the program, or Conn.
func (t *Terminal) run() {
	go t.read()
	go t.in.run(t.src)
}

// read processes the program's output until it ends.
func (t *Terminal) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := t.src.Read(buf)
		if n > 0 {
			t.write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	t.ended()
}

// write processes output, then runs the callbacks of what it did.
func (t *Terminal) write(p []byte) {
	t.mu.Lock()
	var ev events
	var title string
	if t.term != nil {
		// The tracker runs whether or not ShellIntegration is on: its
		// commandRunning bit tells the cursor whether a newline is a shell
		// prompt being redrawn or a running program's own output. The
		// option itself still decides whether the prompt is cleared on a
		// resize. A write with no escape byte cannot start an OSC mark, so
		// bulk output skips the scan; a mark split across writes keeps the
		// tracker mid-sequence and is fed regardless.
		if t.prompt.state != 0 || bytes.IndexByte(p, 0x1b) >= 0 {
			t.prompt.feed(p)
		}
		t.term.Write(p)
		t.rev++
		t.noteCursorColumn(p)
		ev, t.events = t.events, events{}
		if ev.title {
			title = t.term.Title()
		}
	}
	t.mu.Unlock()
	t.fire(ev, title)
	t.redraw()
}

// noteCursorColumn records where a write left the cursor. A write that ends
// in a line feed or a carriage return leaves it on a row's first column
// before that line is drawn: the column to show stays the one the cursor had,
// and the emulator is not asked for the cell it just left. A later write that
// only resets modes or colours leaves the cursor on that same first column
// and draws nothing on the line, so the hold survives it; the first write
// that moves the cursor elsewhere takes the column over. t.mu is held.
func (t *Terminal) noteCursorColumn(p []byte) {
	if len(p) > 0 && (p[len(p)-1] == '\n' || p[len(p)-1] == '\r') {
		t.lineStartHeld.Store(true)
		return
	}
	x, _ := t.term.Cursor()
	if t.lineStartHeld.Load() && x == 0 {
		return
	}
	t.lineStartCol.Store(int64(x))
	t.lineStartHeld.Store(false)
}

// CursorColumn reports the column the live cursor should be drawn at while
// the terminal holds its own back, and whether it is holding one.
//
// A program's synchronized update (mode 2026) draws the screen as it was when
// the update started, so the cursor stays on the column that frame showed. A
// bare line feed leaves the cursor on a row's first column before the line
// that follows is drawn, and the column from before it is the one to show;
// that hold only applies while no command runs, so a program writing plain
// output keeps its own column and its cursor never oscillates.
func (t *Terminal) CursorColumn() (col int, held bool) {
	if v := t.syncHoldCol.Load(); v >= 0 {
		return int(v), true
	}
	if t.lineStartHeld.Load() && !t.prompt.commandRunning.Load() {
		return int(t.lineStartCol.Load()), true
	}
	return int(t.lineStartCol.Load()), false
}

func (t *Terminal) fire(ev events, title string) {
	o := &t.opts
	if ev.title && o.OnTitle != nil {
		o.OnTitle(title)
	}
	for range ev.bells {
		if o.OnBell != nil {
			o.OnBell()
		}
	}
	for _, n := range ev.notify {
		if o.OnNotify != nil {
			o.OnNotify(n[0], n[1])
		}
	}
}

// ended marks the connection ended, once its output did.
func (t *Terminal) ended() {
	t.closeSrc()
	t.mu.Lock()
	if t.term != nil && !t.closed && !t.opts.NoExitMessage {
		msg := "[Disconnected]"
		if x, _ := t.term.Cursor(); x > 0 {
			msg = "\r\n" + msg
		}
		t.term.Write([]byte("\x1b[0;2m" + msg + "\x1b[0m"))
	}
	t.mu.Unlock()
	t.finish()
}

// finish closes Done and calls OnExit, once.
func (t *Terminal) finish() {
	t.doneOnce.Do(func() {
		close(t.done)
		t.in.close()
		if t.opts.OnExit != nil {
			t.opts.OnExit(int(t.code.Load()))
		}
		t.redraw()
	})
}

// Done is closed once the program exited (or Conn ended).
func (t *Terminal) Done() <-chan struct{} { return t.done }

// ExitCode returns the exit code of the program once it exited: 128 plus
// the signal's number for a program a signal killed, -1 for one that
// could not start.
func (t *Terminal) ExitCode() int { return int(t.code.Load()) }

// Title returns the title the program set (OSC 0, OSC 2).
func (t *Terminal) Title() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ""
	}
	return t.term.Title()
}

// Dir returns the working directory the shell reported (OSC 7, which the
// shells of macOS report), or "".
func (t *Terminal) Dir() string {
	t.mu.Lock()
	pwd := ""
	if t.term != nil {
		pwd = t.term.Pwd()
	}
	t.mu.Unlock()
	return fileURLPath(pwd)
}

// SetFont changes the font, as Options.Font, and the size a reset zooms
// back to; the font takes its size, as zooming did not happen.
func (t *Terminal) SetFont(f Font) {
	f.Features = append([]string(nil), f.Features...)
	t.mu.Lock()
	t.opts.Font, t.fontSize = f, 0
	t.mu.Unlock()
	t.redraw()
}

// font returns the font, at the size zooms set; t.mu is held.
func (t *Terminal) font() Font {
	f := t.opts.Font
	if t.fontSize > 0 {
		f.Size = t.fontSize
	}
	return f
}

// Font returns the font the terminal draws text with, as Options.Font or
// SetFont set it.
func (t *Terminal) Font() Font {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.font()
}

// Theme returns the colors the view shows, as Options.Theme or SetTheme set
// them.
func (t *Terminal) Theme() *Theme {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.opts.Theme
}

// Cursor returns the default cursor shape and whether it blinks, as
// Options.Cursor and Options.NoBlink set them, or SetCursor last changed them.
// A program that asks for its own cursor overrides them until it resets.
func (t *Terminal) Cursor() (CursorStyle, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.opts.Cursor, !t.opts.NoBlink
}

// SetCursor changes the default cursor shape and blink preference of a live
// terminal, as Options.Cursor and Options.NoBlink do at creation. MyGo reads
// the options only when a terminal is built, so the running terminal receives
// the DECSCUSR sequence a program would send; a program that sets its own
// cursor later still wins.
func (t *Terminal) SetCursor(style CursorStyle, blink bool) {
	t.mu.Lock()
	t.opts.Cursor, t.opts.NoBlink = style, !blink
	t.mu.Unlock()
	t.Feed([]byte(cursorSequence(style, blink)))
}

// CursorAnimation returns the cursor animation the terminal draws with, as
// Options.CursorAnimation set it, or SetCursorAnimation last changed it.
func (t *Terminal) CursorAnimation() CursorAnimation {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.opts.CursorAnimation
}

// SetCursorAnimation changes the cursor animation of a live terminal, as
// Options.CursorAnimation does at creation, as when the user changes a
// setting. It leaves the cursor's shape and blink preference alone and
// sends the program nothing.
func (t *Terminal) SetCursorAnimation(a CursorAnimation) {
	t.mu.Lock()
	t.opts.CursorAnimation = a
	t.mu.Unlock()
	t.redraw()
}

// zoom changes the font's size as z asks, a DIP a step, from 1 DIP, as
// Ghostty does.
func (t *Terminal) zoom(z Zoom) {
	t.mu.Lock()
	switch {
	case z.Reset:
		t.fontSize = 0
	case z.Steps != 0:
		f := t.font()
		size := f.key(1).size
		t.fontSize = max(size+float32(z.Steps), 1)
	}
	t.mu.Unlock()
	t.redraw()
}

// SetCopyOnSelect changes where a selection is copied as it ends, as
// Options.CopyOnSelect, as when the user changes a setting.
func (t *Terminal) SetCopyOnSelect(c CopyOnSelect) {
	t.mu.Lock()
	t.opts.CopyOnSelect = c
	t.mu.Unlock()
}

// SetScrollMultiplier changes how far the wheel and the touchpad scroll,
// as Options.ScrollMultiplier.
func (t *Terminal) SetScrollMultiplier(m ScrollMultiplier) {
	t.mu.Lock()
	t.opts.ScrollMultiplier = m
	t.mu.Unlock()
}

// SetMinimumContrast changes the least contrast of text with its
// background, as Options.MinimumContrast.
func (t *Terminal) SetMinimumContrast(ratio float32) {
	t.mu.Lock()
	t.opts.MinimumContrast = ratio
	t.mu.Unlock()
	t.redraw()
}

// UseTheme gives a terminal no view shows the colors of one that does, as
// a server's for the window showing its session: programs asking the
// colors (OSC 4, 10, 11, 12), or whether they are dark (CSI ? 996 n), get
// them. A view's own theme takes over in a terminal it shows.
func (t *Terminal) UseTheme(theme *Theme) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if theme == nil || t.term == nil {
		return
	}
	theme.apply(t.term)
	t.schemeChanged(t.curTheme, theme)
	t.curTheme = theme
}

// schemeChanged tells a program that asked to be told (mode 2031) that the
// colors went from light to dark or back, from old to theme, as Ghostty
// does; t.mu is held.
func (t *Terminal) schemeChanged(old, theme *Theme) {
	if old == nil || old == theme || old.dark() == theme.dark() || !t.term.Mode(vt.ModeColorScheme) {
		return
	}
	n := 2
	if theme.dark() {
		n = 1
	}
	t.in.push([]byte(fmt.Sprintf("\x1b[?997;%dn", n)))
}

// SetTheme changes the colors, as Options.Theme and DarkTheme.
func (t *Terminal) SetTheme(theme, dark *Theme) {
	t.mu.Lock()
	t.opts.Theme, t.opts.DarkTheme = theme, dark
	t.mu.Unlock()
	t.redraw()
}

// Size returns the size of the screen in cells.
func (t *Terminal) Size() (cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.size.cols, t.size.rows
}

// Text returns the text of the screen and its scrollback, with the lines a
// program's long output wrapped joined.
func (t *Terminal) Text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return ""
	}
	return t.term.Text()
}

// Resize sets the size of the screen in cells, for a terminal no view
// shows, as one a server keeps for a session while no window does: a view
// sets the size of the terminal it shows.
func (t *Terminal) Resize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resize(gridSize{max(cols, 1), max(rows, 1), t.size.cellW, t.size.cellH})
}

// ResizePixels is Resize with the size of a cell in pixels, for a terminal
// no view shows that stands for one that does, as a server's for the
// window showing its session: programs asking the size in pixels get it,
// and it is what pointer reports in pixels (mode 1016) count in. A zero
// cell size keeps the one before.
func (t *Terminal) ResizePixels(cols, rows, cellWidth, cellHeight int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cellWidth <= 0 || cellHeight <= 0 {
		cellWidth, cellHeight = t.size.cellW, t.size.cellH
	}
	t.resize(gridSize{max(cols, 1), max(rows, 1), cellWidth, cellHeight})
}

// Revision counts changes to what the emulator shows: output, resize and
// reset. A view that caches a replay reads it to know when the replay is
// stale.
func (t *Terminal) Revision() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rev
}

// Snapshot returns what the terminal shows as escape sequences: its
// scrollback and screen with their styles, the cursor and the modes
// programs set. Fed to a new terminal of the same size, it shows the same,
// as a terminal attaching again to a session a server keeps.
func (t *Terminal) Snapshot() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil
	}
	return t.term.VT()
}

// tailSnapshot is the cached replay of the screen and its newest scrollback
// rows. rev and maxRows identify the terminal state it was built from.
type tailSnapshot struct {
	rev     uint64
	maxRows int
	data    []byte
	from    int
	alt     bool
	ok      bool
}

// SnapshotTail returns the terminal's screen and at most maxRows rows of its
// scrollback above it, as escape sequences, without serializing the whole
// scrollback. from is how many rows were left out above the first returned
// row, so a caller that names rows in the full replay can keep those names.
// alt reports that the snapshot is a full-screen program's alternate screen
// (which has no scrollback). rev identifies the terminal state; a cached
// replay is returned while rev and maxRows match.
//
// The terminal's own viewport is restored after the read, so a caller showing
// a scrolled-back screen does not move it.
func (t *Terminal) SnapshotTail(maxRows int) (data []byte, from int, alt bool, rev uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return nil, 0, false, 0
	}
	if maxRows < 1 {
		maxRows = 1
	}
	if t.tail.ok && t.tail.rev == t.rev && t.tail.maxRows == maxRows {
		return t.tail.data, t.tail.from, t.tail.alt, t.rev
	}
	data, from, alt = t.snapshotTail(maxRows)
	t.tail = tailSnapshot{rev: t.rev, maxRows: maxRows, data: data, from: from, alt: alt, ok: true}
	return data, from, alt, t.rev
}

// snapshotTail builds SnapshotTail's replay. t.mu is held.
func (t *Terminal) snapshotTail(maxRows int) (data []byte, from int, alt bool) {
	term := t.term
	cols, rows := term.Size()
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	// The alternate screen has no scrollback and its own modes; its full
	// snapshot is already small.
	if term.AltScreen() {
		return term.VT(), 0, true
	}
	if maxRows < rows {
		maxRows = rows
	}
	scrollback := term.ScrollbackRows()
	total := scrollback + rows
	from = max(0, total-maxRows)
	atBottom := term.AtBottom()
	offset := int(term.Scrollbar().Offset)

	var tail []line
	if from < scrollback {
		// readLines leaves the viewport at the bottom; the screen rows
		// below are read there.
		tail = readLines(term, from, scrollback)
	} else {
		term.ScrollToBottom()
	}
	tail = append(tail, readScreenRows(term, rows)...)
	if atBottom {
		term.ScrollToBottom()
	} else {
		term.ScrollToRow(offset)
	}

	var b bytes.Buffer
	b.Grow(cols*len(tail) + 64)
	writeTailModes(&b, term)
	for i, l := range tail {
		b.Write(l.vt)
		if i == len(tail)-1 {
			break
		}
		if l.wrap {
			// A soft-wrapped row's glyphs must fill the width so the
			// parser wraps at the same cell the terminal did.
			if pad := cols - l.end; pad > 0 {
				b.WriteString(strings.Repeat(" ", pad))
			}
			continue
		}
		b.WriteString("\r\n")
	}
	x, y := term.Cursor()
	x = max(0, min(x, cols-1))
	y = max(0, min(y, rows-1))
	fmt.Fprintf(&b, "\x1b[%d;%dH", y+1, x+1)
	return b.Bytes(), from, false
}

// writeTailModes writes the modes a replay needs: cursor visibility and the
// mouse reporting the program asked for. The alternate screen is not here:
// snapshotTail returns the terminal's full snapshot for it.
func writeTailModes(b *bytes.Buffer, term *vt.Terminal) {
	if !term.Mode(vt.ModeCursorVisible) {
		b.WriteString("\x1b[?25l")
	}
	for _, m := range []vt.Mode{9, 1000, 1002, 1003, 1006} {
		if term.Mode(m) {
			fmt.Fprintf(b, "\x1b[?%dh", m)
		}
	}
}

// readScreenRows reads the visible screen's rows through a render state.
func readScreenRows(term *vt.Terminal, rows int) []line {
	rs, err := vt.NewRenderState()
	if err != nil {
		return nil
	}
	defer rs.Free()
	if err := rs.Update(term); err != nil {
		return nil
	}
	out := make([]line, 0, rows)
	rs.Rows()
	for y := 0; y < rows && rs.NextRow(); y++ {
		out = append(out, readLine(term, rs, y))
	}
	return out
}

// Send sends data to the program as if typed.
func (t *Terminal) Send(data []byte) {
	if len(data) > 0 {
		t.in.push(append([]byte(nil), data...))
	}
}

// SendKey sends one key press to the program, encoded as a hardware key
// would be, so the modes a program set apply: application cursor keys,
// xterm's modifyOtherKeys and the Kitty keyboard protocol. Phones use it
// for the accessory bar, where the system sends no key event. Text keys
// carry their US-layout character, so Shift+Backslash is |; Control and
// Alt apply as modifiers (Ctrl+C is 0x03). An unknown key, or one the
// encoder sends nothing for, sends nothing.
func (t *Terminal) SendKey(key ui.Key, mods ui.Modifiers) {
	k, unshifted := vtKey(key)
	if k == vt.KeyUnidentified {
		return
	}
	ev := vt.KeyEvent{Action: vt.KeyPress, Key: k, Mods: vtMods(mods), Unshifted: unshifted}
	if typesText(key) && mods&(ui.Ctrl|ui.Alt) == 0 {
		ev.Text = string(unshifted)
		if mods&ui.Shift != 0 {
			ev.Text = shiftedText(key, unshifted)
			ev.Consumed = vtMods(mods & (ui.Shift | ui.Alt))
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.term == nil {
		return
	}
	if t.keyEnc == nil {
		e, err := vt.NewKeyEncoder()
		if err != nil {
			return
		}
		t.keyEnc = e
	}
	t.keyEnc.Sync(t.term, t.opts.OptionAsAlt)
	b := t.keyEnc.Encode(ev)
	if len(b) == 0 {
		b = controlKey(ev)
	}
	if len(b) == 0 {
		return
	}
	t.in.push(append([]byte(nil), b...))
	t.term.ScrollToBottom()
}

// Feed shows data as if the program wrote it: text and escape sequences.
func (t *Terminal) Feed(data []byte) { t.write(data) }

// ClearScreen clears the scrollback and the screen above the cursor's line,
// which moves to the top, as ActionClearScreen does and Kitty's
// clear_terminal to_cursor: the prompt the shell shows stays, and the
// shell, which moves its cursor from where it is, goes on drawing there. A
// full-screen program's screen, which this would break, is left alone, as
// in Ghostty; it reports whether it cleared. A server calls it for a
// window that shows its terminal (Options.OnClear).
func (t *Terminal) ClearScreen() bool {
	t.mu.Lock()
	if t.term == nil || t.term.AltScreen() {
		t.mu.Unlock()
		return false
	}
	t.term.ScrollToBottom()
	x, y := t.term.Cursor()
	seq := "\x1b[3J"
	if y > 0 {
		// Delete the rows above the cursor's from the top, then put the
		// cursor back on its line, now the first.
		seq += "\x1b[H\x1b[" + strconv.Itoa(y) + "M\x1b[1;" + strconv.Itoa(x+1) + "H"
	}
	// Under the lock, so that no output comes between the cursor read and
	// the rows deleted.
	t.term.Write([]byte(seq))
	t.mu.Unlock()
	t.redraw()
	return true
}

// ScrolledBack reports whether the viewport shows the scrollback rather than
// the live screen: what a control that leaves the scrollback shows.
func (t *Terminal) ScrolledBack() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.term != nil && !t.term.AtBottom()
}

// ToggleScrollback moves the viewport one screen up into the scrollback when
// it follows the live screen, and back to the live screen when it does not.
// It is the phone's scrollback control: scrolled one screen at a time, the
// button neither takes the finger drag the grid selects with nor asks a
// MyGo scroll container to duplicate the terminal's grid and reflow.
func (t *Terminal) ToggleScrollback() {
	t.mu.Lock()
	if t.term != nil {
		if t.term.AtBottom() {
			t.term.ScrollBy(-max(t.size.rows-1, 1))
		} else {
			t.term.ScrollToBottom()
		}
	}
	t.mu.Unlock()
	t.redraw()
}

// ClearScrollback clears the scrollback, leaving the screen as it is.
func (t *Terminal) ClearScrollback() { t.write([]byte("\x1b[3J")) }

// Close closes the terminal: Conn is closed, and the terminal frees its
// memory. A view of it then shows nothing.
func (t *Terminal) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	t.offer = nil
	t.clipReads = nil
	src := t.src
	t.mu.Unlock()
	var err error
	if src != nil {
		err = t.closeSrc()
	}
	t.in.close()
	// The reader may be writing to the emulator, and a frame drawing it:
	// free it under the locks.
	t.mu.Lock()
	t.rmu.Lock()
	t.endSearch()
	if t.keyEnc != nil {
		t.keyEnc.Free()
		t.keyEnc = nil
	}
	t.term.Free()
	t.term = nil
	t.rs.Free()
	t.rs = nil
	t.rmu.Unlock()
	t.mu.Unlock()
	t.redraw()
	return err
}

// closeSrc closes Conn once.
func (t *Terminal) closeSrc() error {
	t.srcOnce.Do(func() { t.srcErr = t.src.Close() })
	return t.srcErr
}

// sizedConn reports whether Conn is told the size (Options.Conn).
func sizedConn(c any) bool {
	switch c.(type) {
	case interface{ Resize(cols, rows int) error }, interface {
		ResizePixels(cols, rows, cellWidth, cellHeight int) error
	}:
		return true
	}
	return false
}

// resizeConn tells Conn the size of the screen, from a goroutine, the
// latest size only once it told the one before.
func (t *Terminal) resizeConn(c any, s gridSize) {
	t.connMu.Lock()
	t.connSize = s
	t.connMu.Unlock()
	t.tellConn(c)
}

// themeConn tells Conn the view's theme as resizeConn the size, when
// Conn has UseTheme.
func (t *Terminal) themeConn(theme *Theme) {
	if _, ok := t.src.(interface{ UseTheme(*Theme) error }); !ok {
		return
	}
	t.connMu.Lock()
	t.connTheme = theme
	t.connMu.Unlock()
	t.tellConn(t.src)
}

// tellConn tells Conn the latest size and theme it was not told, from a
// goroutine.
func (t *Terminal) tellConn(c any) {
	t.connMu.Lock()
	defer t.connMu.Unlock()
	if t.connBusy {
		return
	}
	t.connBusy = true
	go func() {
		for {
			t.connMu.Lock()
			s, theme := t.connSize, t.connTheme
			resize, rethemed := s != t.connSent, theme != t.themeSent
			if !resize && !rethemed {
				t.connBusy = false
				t.connMu.Unlock()
				return
			}
			t.connSent, t.themeSent = s, theme
			t.connMu.Unlock()
			if rethemed {
				if c, ok := c.(interface{ UseTheme(*Theme) error }); ok {
					c.UseTheme(theme)
				}
			}
			if !resize {
				continue
			}
			switch c := c.(type) {
			case interface {
				ResizePixels(cols, rows, cellWidth, cellHeight int) error
			}:
				c.ResizePixels(s.cols, s.rows, s.cellW, s.cellH)
			case interface{ Resize(cols, rows int) error }:
				c.Resize(s.cols, s.rows)
			}
		}
	}()
}

// resize sets the size of the screen, from the view; t.mu is held.
func (t *Terminal) resize(s gridSize) {
	if t.term == nil {
		return
	}
	if s == t.size {
		return
	}
	// The source redraws its prompt on a resize. Clear it at the old width
	// first: reflowing right-prompt padding would otherwise create extra
	// prompt rows that the source's cursor movements cannot erase. Command
	// output still reflows. Ghostty clears it on a resize, which to the same
	// size does nothing: the rows change first, or grow by one when they stay.
	if t.opts.ShellIntegration && t.prompt.atPrompt && !t.term.AltScreen() && s.cols != t.size.cols {
		rows := s.rows
		if rows == t.size.rows {
			rows++
		}
		t.term.Resize(t.size.cols, rows, s.cellW, s.cellH)
	}
	t.size = s
	t.term.Resize(s.cols, s.rows, s.cellW, s.cellH)
	t.rev++
	if src := t.src; !t.opts.ResizeByConn && sizedConn(src) { // else the size came from the Conn's reader
		t.resizeConn(src, s)
	}
}

// viewResize gives the screen the size the view fits, s, or with
// Options.ResizeByConn asks Conn for it, the screen keeping its size and
// taking the cells' new metrics only; t.mu is held.
func (t *Terminal) viewResize(s gridSize) {
	if !t.opts.ResizeByConn || !sizedConn(t.src) {
		t.resize(s)
		return
	}
	if t.term == nil {
		return
	}
	if s.cellW != t.size.cellW || s.cellH != t.size.cellH {
		t.size.cellW, t.size.cellH = s.cellW, s.cellH
		t.term.Resize(t.size.cols, t.size.rows, s.cellW, s.cellH)
	}
	// New metrics are asked for too: the other end needs the cells' size
	// in pixels.
	if s != t.asked {
		t.asked = s
		t.resizeConn(t.src, s)
	}
}

// renderHold starts or ends a program's synchronized update, during which
// frames show the screen as it was when it started; t.mu is held.
func (t *Terminal) renderHold(held bool) {
	t.rmu.Lock()
	if held {
		if t.rs != nil {
			t.rs.Update(t.term)
		}
		t.heldSince = time.Now()
		// The frame the update started on showed the last committed column;
		// keep it until the update closes, even when no native view paints.
		t.syncHoldCol.Store(t.lineStartCol.Load())
	} else {
		t.syncHoldCol.Store(-1)
	}
	t.held = held
	t.rmu.Unlock()
}

// redraw asks the view for a frame.
func (t *Terminal) redraw() {
	if f := t.draw.Load(); f != nil {
		(*f)()
	}
}

// fileURLPath returns the path of a file URL, as shells report their
// directory (file://host/path), or s when it is not one.
func fileURLPath(s string) string {
	rest, ok := strings.CutPrefix(s, "file://")
	if !ok {
		return s
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[i:]
	}
	return unescapePath(rest)
}

func unescapePath(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if v, ok := unhex(s[i+1]); ok {
				if w, ok := unhex(s[i+2]); ok {
					b.WriteByte(v<<4 | w)
					i += 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// inputQueue writes what is typed to the program in order, from a
// goroutine of its own: a program that does not read its input must not
// block the reader, which answers its queries.
type inputQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	queue  []queued
	closed bool
}

// queued is input to write, and what to run once it is written.
type queued struct {
	p    []byte
	done func()
}

func (q *inputQueue) init() {
	if q.cond == nil {
		q.cond = sync.NewCond(&q.mu)
	}
}

func (q *inputQueue) push(p []byte) { q.pushDone(p, nil) }

// pushDone queues p, and done to run once it is written, on the queue's
// goroutine.
func (q *inputQueue) pushDone(p []byte, done func()) {
	q.mu.Lock()
	q.init()
	if !q.closed {
		q.queue = append(q.queue, queued{p, done})
		q.cond.Signal()
	}
	q.mu.Unlock()
}

func (q *inputQueue) close() {
	q.mu.Lock()
	q.init()
	q.closed = true
	q.queue = nil
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *inputQueue) run(w io.Writer) {
	for {
		q.mu.Lock()
		q.init()
		for len(q.queue) == 0 && !q.closed {
			q.cond.Wait()
		}
		if q.closed {
			q.mu.Unlock()
			return
		}
		item := q.queue[0]
		q.queue = q.queue[1:]
		q.mu.Unlock()
		if len(item.p) == 0 {
			// Only something to run, in its place among the writes.
		} else if _, err := w.Write(item.p); err != nil {
			q.close()
			return
		}
		if item.done != nil {
			item.done()
		}
	}
}

func vtCursor(s CursorStyle) vt.CursorStyle {
	switch s {
	case CursorBar:
		return vt.CursorBar
	case CursorUnderline:
		return vt.CursorUnderline
	}
	return vt.CursorBlock
}
