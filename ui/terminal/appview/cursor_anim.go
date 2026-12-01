package appview

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/terminal/cursoranim"
)

// CursorAnim owns one flow's cursor animation across frames. A Pane is rebuilt
// every frame, so the shell that hosts it keeps this value and passes State and
// a pointer to Snap through Hooks. The same type serves the desktop Surface and
// the phone's terminal screen, so the snap rules cannot drift between them.
//
// Prepare is called before the Pane builds a live frame; Hide when another view
// replaces the grid (the native terminal, the observer, pictures, a hidden
// window); Drop when the owner closes. Snap is a one-shot request the Pane
// consumes and the owner then clears.
type CursorAnim struct {
	State   *cursoranim.State
	Options cursoranim.Options
	Enabled bool
	Snap    bool

	// Started is set once the first live frame created the state; term is the
	// terminal that state belongs to. BlinkStart anchors the blink phase and
	// Focused is the focus the animation last snapped for.
	Started    bool
	Term       *terminal.Terminal
	TermSet    bool
	BlinkStart time.Time
	Focused    bool
	Reduce     bool
	CellW      float32
	CellH      float32
	Cols       int
	Rows       int

	// optsDirty marks options recorded by SetOptions that the state has not
	// taken yet: a state created later already gets them.
	optsDirty bool
}

// SetOptions records a new animation setting. It takes effect on the next
// Prepare so the state is rebuilt (or reconfigured) on the main thread; turning
// the animation on or off snaps once, so it neither flies in from a stale
// position nor keeps a half-finished move.
func (a *CursorAnim) SetOptions(opts cursoranim.Options, enabled bool) {
	if !terminal.SameCursorAnimationOptions(a.Options, opts) {
		a.Options = opts
		a.optsDirty = true
	}
	if a.Enabled != enabled {
		a.Enabled = enabled
		a.Snap = true
	}
}

// Prepare readies the animation for a live frame. It drops the state when the
// terminal was replaced, creates it lazily, applies a pending options change,
// and snaps when the grid geometry, the focus, or the motion preference changed.
// A nil terminal does nothing: no live grid will use the state this frame.
func (a *CursorAnim) Prepare(c *ui.Context, term *terminal.Terminal, cols, rows int, focused bool) {
	if term == nil {
		return
	}
	if !a.TermSet || a.Term != term {
		if a.TermSet {
			// The terminal was replaced (Resume, reattach): no animation
			// crosses it.
			a.State = nil
			a.Started = false
		}
		a.Term = term
		a.TermSet = true
		a.BlinkStart = c.Now()
		a.Snap = true
	}
	if a.State == nil {
		a.State = new(cursoranim.State)
		a.State.SetOptions(a.Options)
		a.optsDirty = false
		a.Started = false
	}
	if !a.Started {
		a.Started = true
		a.Snap = true
	}
	if a.optsDirty {
		a.State.SetOptions(a.Options)
		a.optsDirty = false
	}
	cellW, cellH := MeasureCell(c)
	if cellW != a.CellW || cellH != a.CellH || cols != a.Cols || rows != a.Rows {
		a.Snap = true
	}
	a.CellW, a.CellH, a.Cols, a.Rows = cellW, cellH, cols, rows
	if focused != a.Focused {
		a.Snap = true
		a.Focused = focused
	}
	if reduce := ReduceMotion(c); reduce != a.Reduce {
		a.Reduce = reduce
		a.Snap = true
	}
}

// Hide snapshots the animation with no visible cursor and drops the state: the
// corners land on the last target, the VFX go, and the next Prepare starts a
// fresh state that snaps. The alternate screen, the program's own view, the
// observer, the browser panel, and a hibernated terminal all use it, so a move
// cannot resume in the background and particles cannot reappear later.
func (a *CursorAnim) Hide(c *ui.Context) {
	if a.State != nil {
		a.State.Update(cursoranim.Input{Now: c.Now(), Visible: false})
	}
	a.Drop()
}

// Drop releases the animation state without a frame to snapshot it, for a
// Surface that is closing. A later live frame starts a fresh state and snaps.
func (a *CursorAnim) Drop() {
	a.State = nil
	a.Started = false
	a.Term = nil
	a.TermSet = false
	a.Snap = true
}
