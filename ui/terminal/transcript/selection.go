// Package transcript keeps one text selection across the terminal's whole
// document: the startup rows, every finished command's prompt band and
// captured output, and the live screen's rows, in the order they appear. The
// Pane, blockview and lens views register the rows they draw, so a drag that
// starts in one command's output can end in another's or on the live prompt,
// and the Copy chord reads the same rows the pointer crossed.
//
// A row is a terminal line, counted in cells: a wide rune owns two columns and
// a combining mark none. Copy therefore takes whole runes even when a selection
// starts or ends inside one, leaves out blank cells past a line's text, and
// puts one line break after each row, as Tern's ansi selection does.
//
// Rows are named by their place in the document, not by their place in a
// buffer: a Live or Startup row's Index is the replay row counted from the
// session's first row, including rows the replay cap has since dropped (see
// appview.CursorReplayRow), and a block's rows are named by its id. Output can
// push the capped window down without renaming a row the user selected, which
// is what lets a selection outlive the frame it was made in (Commit keeps it
// and Text falls back to the text it last resolved).
package transcript

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens/parse"
	"github.com/mslxl/natcatty/ui/terminal/seltext"
)

// Kind names the band of scrollback a row belongs to.
type Kind uint8

const (
	Startup Kind = iota // a replay row above the first finished block
	Prompt              // a captured prompt row of a finished command
	Output              // a canonical output line of a command
	Native              // a text node of a native lens view
	Live                // a row of the live screen
)

// Key names one row across frames. Owner is the block id for Prompt, Output
// and Native rows, the absolute replay row for Startup rows, and the screen
// (0 main, 1 alternate) for Live rows. Index is the row's place inside that
// owner: the canonical line or prompt row for a block, a text node's order in
// a native view for Native rows, and the absolute replay row for Live rows
// (see CursorReplayRow in appview; it counts from the session's first row,
// including the rows the replay cap has dropped). The screen in a Live owner
// keeps a selection made on one screen from naming the other's rows when a
// full-screen program switches.
type Key struct {
	Kind  Kind
	Owner int
	Index int
}

// Point is a cell in a row: Col counts terminal cells from the row's start,
// or, in a Native row, runes into the text node the row draws.
type Point struct {
	Key Key
	Col int
}

type row struct {
	key   Key
	text  string
	cells int // the row's length in cells, or in runes when native
	font  ui.Font
	dir   ui.Direction
	rect  ui.Rect // the row's window box in the last committed frame
	// textRow marks a row drawn as terminal text with a font of its own.
	textRow bool
	// whole marks a row a projecting surface draws itself. The surface's layout
	// does not line its glyphs up with the canonical line's cells, so the row
	// is selected as a unit: any hit names it, and a covered row copies its
	// whole line.
	whole bool
	// exact marks a region the surface placed from its own layout (see
	// AddRegionExact), rather than a fallback split of its box. A fallback band
	// can cross a row the view does draw (a line the projection folds away has
	// no place of its own, so the split divides the view evenly), and a hit
	// prefers an exact band: a press on a drawn row must name the line that row
	// shows.
	exact bool
	// native is the text node a projecting surface draws as this row, when it
	// draws one (see AddNative). Col is then a rune offset in the node's model,
	// and a hit is placed through the node's own shaping.
	native *NativeText
}

// NativeText is a projection's text node registered as a row: its rendered
// runes and where each came from (see seltext.Model), the spans it is drawn
// with, and the font and direction those spans are laid out in. Spans carry
// the selection as their backgrounds, so the node paints it behind its own
// glyphs.
type NativeText struct {
	Model *seltext.Model
	Spans []ui.Span
	Font  ui.Font
	Dir   ui.Direction
}

// nativeLayout is a row's shaped spans, kept so a drag over a paragraph does
// not shape it again on every pointer event.
type nativeLayout struct {
	model  *seltext.Model
	width  float32
	layout *ui.TextLayout
}

// Selection is one drag over the transcript. The Pane is rebuilt every frame,
// so the Surface owns the value and passes it through Hooks.Transcript.
type Selection struct {
	anchor, caret Point
	has           bool
	dragging      bool
	// moved records that the pointer moved after the press that started the
	// selection. A whole row selects as a unit, so its anchor and caret are the
	// same point however far the drag went: without this a drag inside one
	// native line would read as a bare click and copy nothing.
	moved bool
	// fixed records that the press in hand was a multi-click: its word or row
	// is the whole gesture, so the pointer moves of that same press — the Pane
	// follows the pointer every frame while the button is down and repeats the
	// move just before the release — must not move the caret back onto the
	// clicked cell. A new press clears it.
	fixed bool
	// cellWidth, rows and index are the last committed frame: the transcript
	// the user is looking at when a pointer event or a menu action reads it.
	// nextCellWidth, nextRows and nextIndex collect the frame being built, so
	// a reader in the middle of a build (a context menu's action runs while the
	// Pane builds) never sees half a frame. Commit swaps them in.
	cellWidth, nextCellWidth float32
	rows, nextRows           []row
	index, nextIndex         map[Key]int
	// snap is the selection's text the last time both of its endpoints named
	// rows, and snapOK says it holds one. A row can leave the frame under a
	// selection without the document losing it (the replay cap drops a row the
	// user is still selecting, or a running command's live rows become its
	// block's): Copy then reads the text the user saw instead of nothing.
	snap   string
	snapOK bool
	// nativeLayouts caches the shaped text of the native rows, keyed by the row
	// and the width it painted at.
	nativeLayouts map[Key]nativeLayout
	// fallbacks and nextFallbacks are the boxes the view drew itself in the
	// committed and the building frame: a table cell it could not draw as
	// native text, whose row keeps its canonical band.
	fallbacks, nextFallbacks []ui.Rect
	// covered and nextCovered are the boxes the view draws that a canonical
	// fallback band must not name, in the committed and the building frame: a
	// code block's own chrome, whose code a native row names and whose fence
	// lines paint no glyphs.
	covered, nextCovered []ui.Rect
}

// Reset begins a frame: the rows registered after it are the transcript as it
// is drawn now, and Commit makes them the ones hit tests and copies read. The
// selection itself survives, so it can be painted while the flow keeps
// rebuilding.
func (s *Selection) Reset(cellWidth float32) {
	if s == nil {
		return
	}
	s.nextCellWidth = cellWidth
	s.nextRows = s.nextRows[:0]
	s.nextFallbacks = s.nextFallbacks[:0]
	s.nextCovered = s.nextCovered[:0]
	if s.nextIndex == nil {
		s.nextIndex = make(map[Key]int)
	}
	clear(s.nextIndex)
}

// AddCell registers a row painted as terminal cells, as the startup and prompt
// bands are. e is the element that paints it; its committed box is where a
// pointer hits the row.
func (s *Selection) AddCell(key Key, text string, e ui.Element) {
	s.add(key, text, ui.Font{}, ui.LeftToRight, e, false)
}

// AddText registers a row drawn as one paragraph of terminal text, as a
// command's captured output lines are. font and dir are the ones the paragraph
// is drawn with, so a hit test lands on the rune under the pointer.
func (s *Selection) AddText(key Key, text string, font ui.Font, dir ui.Direction, e ui.Element) {
	s.add(key, text, font, dir, e, true)
}

// AddCells registers a cell-painted row whose place in the window the caller
// already knows, as the live grid's rows are: it lays every row at its index
// times the cell height, so the row is addressable in the frame it first
// appears rather than only once an element has been laid out. width is the
// row's width on screen: the blank cells past its text are part of the row, so
// a selection that covers it paints them, though Copy leaves them out.
func (s *Selection) AddCells(key Key, text string, width int, rect ui.Rect) {
	if s == nil {
		return
	}
	s.put(row{key: key, text: text, cells: max(cellWidthOf(text), width), rect: rect})
}

// AddRegion registers a row drawn by a surface that paints itself, as a lens's
// native view does. There is no paragraph element to ask for the row's box, so
// rect is its place in the window from the last committed frame, and the
// caller paints the selection over it. text is still the canonical line the row
// copies, and its cells are counted as terminal cells. The surface's own layout
// does not put a glyph on each of those cells, so the row is selected whole:
// a hit names the line, and a selected line is copied entire.
func (s *Selection) AddRegion(key Key, text string, rect ui.Rect) {
	s.addRegion(key, text, rect, false)
}

// AddRegionExact registers a region whose rect the surface placed from its own
// layout: a node that names its source lines, or a line-based widget's own line
// boxes. It is AddRegion in every way but a hit: when bands overlap, an exact
// one wins, so a press on a row the view draws names the line that row shows
// instead of a fallback band of a line the view folded away.
func (s *Selection) AddRegionExact(key Key, text string, rect ui.Rect) {
	s.addRegion(key, text, rect, true)
}

func (s *Selection) addRegion(key Key, text string, rect ui.Rect, exact bool) {
	if s == nil {
		return
	}
	s.put(row{key: key, text: text, cells: cellWidthOf(text), rect: rect, whole: true, exact: exact})
}

// AddNative registers a row drawn as a text node of a projecting surface, as a
// native Markdown paragraph is. Col is a rune offset in text.Model, so a
// selection copies the model's source between the two offsets rather than the
// canonical line: the markers an emphasis or a code span paints no glyphs for
// are part of the slice. e is the element that paints it; its committed box is
// where a pointer hits it, and the node refines that box with SetNativeRect as
// it paints.
func (s *Selection) AddNative(key Key, text NativeText, e ui.Element) {
	if s == nil || text.Model == nil {
		return
	}
	n := len(text.Model.Runes)
	s.put(row{key: key, text: string(text.Model.Runes), cells: n, font: text.Font, dir: text.Dir, rect: windowBox(e), native: &text})
}

// SetNativeRect records where a native row painted in the frame being drawn.
// The element calls it from Draw, after the frame's rows were committed: the
// box it paints is the box the next pointer event hits, so a row whose layout
// changed since the last frame is hit where the user sees it.
func (s *Selection) SetNativeRect(key Key, rect ui.Rect) {
	if s == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	i, ok := s.index[key]
	if !ok {
		return
	}
	if r := &s.rows[i]; r.native != nil {
		r.rect = rect
	}
}

// NativeBoxes returns the painted boxes of the native text rows in the
// committed frame, in row order. A surface's fallback band is dropped where
// these boxes cross it and no fallback box does: the text nodes are what the
// pointer sees there, and they select by rune rather than by the canonical
// line the fallback split names.
func (s *Selection) NativeBoxes() []ui.Rect {
	if s == nil {
		return nil
	}
	var boxes []ui.Rect
	for i := range s.rows {
		r := &s.rows[i]
		if r.native != nil && r.rect.W > 0 && r.rect.H > 0 {
			boxes = append(boxes, r.rect)
		}
	}
	return boxes
}

// AddFallback registers where a surface drew a block itself, as a table cell
// it could not draw as native text: the cell's own element. The canonical band
// of the row the cell belongs to is kept where it crosses one, because the
// view draws part of that row and a press there must name the line, not a
// native cell on it.
func (s *Selection) AddFallback(e ui.Element) {
	if s == nil {
		return
	}
	if rect := windowBox(e); rect.W > 0 && rect.H > 0 {
		s.nextFallbacks = append(s.nextFallbacks, rect)
	}
}

// FallbackBoxes returns the boxes the surface drew itself in the committed
// frame, in registration order.
func (s *Selection) FallbackBoxes() []ui.Rect {
	if s == nil {
		return nil
	}
	return s.fallbacks
}

// AddCovered registers where a surface drew content a canonical fallback band
// must not name, as a code block's chrome: the block's code is a native row of
// its own, and the fence lines around it paint no glyphs. A fallback band that
// crosses the box is dropped, while an exact band stays: the surface placed
// that one from its own layout.
func (s *Selection) AddCovered(e ui.Element) {
	if s == nil {
		return
	}
	if rect := windowBox(e); rect.W > 0 && rect.H > 0 {
		s.nextCovered = append(s.nextCovered, rect)
	}
}

// CoveredBoxes returns the boxes the surface covered in the committed frame,
// in registration order.
func (s *Selection) CoveredBoxes() []ui.Rect {
	if s == nil {
		return nil
	}
	return s.covered
}

// RowCount reports how many rows the frame being built has registered.
func (s *Selection) RowCount() int {
	if s == nil {
		return 0
	}
	return len(s.nextRows)
}

// OrderRows orders the rows registered since start by where they were drawn:
// top to bottom, then left to right. A view registers the text nodes it draws
// while it builds, and the canonical bands of the lines it does not draw after
// it, so registration order is not document order. The rows keep their
// registration order while any of them has no box yet: before a view's first
// layout there is no geometry to order by.
func (s *Selection) OrderRows(start int) {
	if s == nil {
		return
	}
	if start < 0 {
		start = 0
	}
	if start >= len(s.nextRows) {
		return
	}
	tail := s.nextRows[start:]
	for i := range tail {
		r := &tail[i]
		if r.rect.W <= 0 || r.rect.H <= 0 {
			return
		}
	}
	sort.SliceStable(tail, func(i, j int) bool {
		a, b := &tail[i], &tail[j]
		if a.rect.Y != b.rect.Y {
			return a.rect.Y < b.rect.Y
		}
		return a.rect.X < b.rect.X
	})
	for i := range tail {
		s.nextIndex[tail[i].key] = start + i
	}
}

// NativeRange returns the runes of a native row the selection covers, for the
// row's element to highlight, and whether it covers any. The end is inclusive:
// the rune under the pointer is selected.
func (s *Selection) NativeRange(key Key) (from, to int, ok bool) {
	if s == nil || s.Empty() {
		return 0, 0, false
	}
	lo, hi, fromCol, toCol, ok := s.bounds()
	if !ok {
		return 0, 0, false
	}
	i, ok := s.index[key]
	if !ok || i < lo || i > hi {
		return 0, 0, false
	}
	r := &s.rows[i]
	if r.native == nil || len(r.native.Model.Runes) == 0 {
		return 0, 0, false
	}
	n := len(r.native.Model.Runes)
	from, to = 0, n-1
	if i == lo {
		from = fromCol
	}
	if i == hi {
		to = toCol
	}
	from = max(0, min(from, n-1))
	to = max(0, min(to, n-1))
	if from > to {
		from = to
	}
	return from, to, true
}

func (s *Selection) add(key Key, text string, font ui.Font, dir ui.Direction, e ui.Element, textRow bool) {
	if s == nil {
		return
	}
	r := row{key: key, text: text, cells: cellWidthOf(text), font: font, dir: dir, textRow: textRow}
	r.rect = windowBox(e)
	s.put(r)
}

// put adds a row to the frame being built.
func (s *Selection) put(r row) {
	s.nextIndex[r.key] = len(s.nextRows)
	s.nextRows = append(s.nextRows, r)
}

// CellWidth is the width of one terminal cell in the committed frame. A
// surface painting a cell-counted selection over rows it draws itself uses it
// to place the highlight.
func (s *Selection) CellWidth() float32 {
	if s == nil {
		return 0
	}
	return s.cellWidth
}

// windowBox is the element's box in window coordinates from the committed
// frame: the geometry the user is looking at when the next pointer event
// arrives. A row built for the first time has none until the next frame.
func windowBox(e ui.Element) ui.Rect {
	b := e.LayoutBounds()
	if b.W <= 0 || b.H <= 0 {
		return ui.Rect{}
	}
	x, y := e.LocalToWindow(0, 0)
	return ui.Rect{X: x, Y: y, W: b.W, H: b.H}
}

// Commit ends a frame: the rows registered since Reset become the transcript
// that hit tests and copies read. A selection whose endpoints no longer name
// rows keeps its text while the document still owns them: a live row that the
// replay cap dropped, or one that a finishing command's block has not
// registered this frame, is the same row of the document, not a different
// line that took its place. When the owner itself is gone (the block
// disappeared, the buffer was cleared) the selection is dropped, because
// there is no document left to hold it.
func (s *Selection) Commit() {
	if s == nil {
		return
	}
	if s.has {
		_, a := s.nextIndex[s.anchor.Key]
		_, c := s.nextIndex[s.caret.Key]
		if !a || !c {
			// The endpoints are leaving the frame. Remember the text while the
			// committed rows still hold them: this is the last frame in which
			// the selection was whole.
			if _, a := s.index[s.anchor.Key]; a {
				if _, c := s.index[s.caret.Key]; c {
					s.snap, s.snapOK = s.textNow(), true
				}
			}
			if !s.ownerPresent(s.anchor.Key) || !s.ownerPresent(s.caret.Key) {
				s.Clear()
			}
		}
	}
	s.rows, s.nextRows = s.nextRows, s.rows[:0]
	s.index, s.nextIndex = s.nextIndex, s.index
	s.fallbacks, s.nextFallbacks = s.nextFallbacks, s.fallbacks[:0]
	s.covered, s.nextCovered = s.nextCovered, s.covered[:0]
	s.cellWidth = s.nextCellWidth
	if s.has {
		if _, a := s.index[s.anchor.Key]; a {
			if _, c := s.index[s.caret.Key]; c {
				// Keep the text the user is looking at: the next frame may move
				// the rows out from under the selection (see snap).
				s.snap, s.snapOK = s.textNow(), true
			}
		}
	}
}

// ownerPresent reports whether the frame being built still has any row of k's
// owner: the block, the replay band, or the screen.
func (s *Selection) ownerPresent(k Key) bool {
	for i := range s.nextRows {
		r := &s.nextRows[i]
		if r.key.Kind == k.Kind && r.key.Owner == k.Owner {
			return true
		}
	}
	return false
}

// CarryLive re-homes a selection made on the live screen to the block that
// now draws those rows. While a command runs, its prompt and output are live
// rows; when it ends, the block draws the same rows from its capture. A key
// names one row of the document either way, so the selection follows it:
// promptRow is the absolute replay row where the run's prompt starts, prompt
// is the captured prompt band the block draws (its rows occupy the live rows
// at the same offsets), lines yields the block's canonical output (all rows,
// including leading blanks; it is only called when an endpoint really names a
// live output row, so a frame with nothing to carry does not reformat the
// block), and blockID owns them now. The live text must equal the captured
// row's text: a program that repainted, or output that the live grid wrapped
// into more rows than the canonical line, is not the same row, and the
// selection keeps its place and its snap text instead of naming a line it
// never covered.
//
// Called while a frame is being built, before Commit: the rows it reads are
// the last committed frame's, the rows the user was looking at.
func (s *Selection) CarryLive(screen, promptRow int, prompt [][]ui.Span, lines func() []string, blockID int) {
	if s == nil || !s.has || promptRow < 0 || len(prompt) == 0 {
		return
	}
	var raw []string
	var rawOK bool
	rawLines := func() []string {
		if !rawOK {
			raw, rawOK = lines(), true
		}
		return raw
	}
	mapKey := func(k Key) (Key, bool) {
		if k.Kind != Live || k.Owner != screen || k.Index < promptRow {
			return k, false
		}
		off := k.Index - promptRow
		if off < len(prompt) {
			if !s.liveTextIs(k, spansText(prompt[off])) {
				return k, false
			}
			return Key{Kind: Prompt, Owner: blockID, Index: off}, true
		}
		i := off - len(prompt)
		rows := rawLines()
		if i >= len(rows) || !s.liveTextIs(k, rows[i]) {
			return k, false
		}
		return Key{Kind: Output, Owner: blockID, Index: i}, true
	}
	if k, ok := mapKey(s.anchor.Key); ok {
		s.anchor.Key = k
	}
	if k, ok := mapKey(s.caret.Key); ok {
		s.caret.Key = k
	}
}

// liveTextIs reports whether the committed row k draws text (ignoring the
// blank cells past a line's text, which no row owns).
func (s *Selection) liveTextIs(k Key, text string) bool {
	r := s.rowAt(k)
	if r == nil {
		return false
	}
	return strings.TrimRight(r.text, " ") == strings.TrimRight(text, " ")
}

// Clear forgets the selection.
func (s *Selection) Clear() {
	if s == nil {
		return
	}
	s.anchor, s.caret = Point{}, Point{}
	s.has, s.dragging, s.moved, s.fixed = false, false, false, false
	s.snap, s.snapOK = "", false
	s.nativeLayouts = nil
}

// Dragging reports whether the pointer is still choosing the free end.
func (s *Selection) Dragging() bool { return s != nil && s.dragging }

// Empty reports whether the selection holds nothing: no selection, or a press
// that never moved.
func (s *Selection) Empty() bool {
	return s == nil || !s.has || (s.anchor == s.caret && !s.moved)
}

// HasRows reports whether the transcript has any finished row.
func (s *Selection) HasRows() bool { return s != nil && len(s.rows) > 0 }

// SelectAll selects every finished row the transcript drew.
func (s *Selection) SelectAll() {
	if s == nil || len(s.rows) == 0 {
		return
	}
	first, last := s.rows[0], s.rows[len(s.rows)-1]
	s.anchor = Point{Key: first.key}
	s.caret = Point{Key: last.key, Col: max(last.cells-1, 0)}
	s.has, s.dragging, s.moved = true, false, true
}

// Pointer handles a pointer event at the window point (x, y). It reports
// whether the transcript took the event; a right click and a press that names
// no row are left for the caller.
func (s *Selection) Pointer(ev ui.InputEvent, x, y float32) bool {
	if s == nil {
		return false
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		p, ok := s.hit(x, y)
		if !ok {
			return false
		}
		s.moved, s.fixed = false, false
		switch {
		case ev.Clicks >= 3:
			s.selectRow(p)
			s.fixed = true
		case ev.Clicks == 2:
			s.selectWord(p)
			s.fixed = true
		case ev.Mods&ui.Shift != 0 && s.has:
			s.caret = p
		default:
			s.anchor, s.caret, s.has = p, p, true
		}
		s.dragging = true
		return true
	case ui.InputPointerMove:
		if !s.dragging {
			return false
		}
		// A multi-click's word or row is final for this press: moves while its
		// button is down, including the release's own move, leave it alone.
		if s.fixed {
			return true
		}
		if p, ok := s.hit(x, y); ok {
			prev := s.caret
			s.caret = p
			// A move within one cell selects nothing, as a click there does.
			// A whole row is one unit, so any move inside it selects it.
			if s.caret != prev || s.wholeRow(s.caret.Key) {
				s.moved = true
			}
		}
		return true
	case ui.InputPointerUp:
		if !s.dragging {
			return false
		}
		s.dragging, s.fixed = false, false
		return true
	}
	return false
}

// hit finds the row under the window point, or the nearest one when the point
// is in a gap between bands, and names the cell under it. A row the point lies
// in across is preferred to one that only shares its line, and rows that share
// a line — the cells of one table row — are told apart by their horizontal
// distance to the point, so a press lands in the cell it is over.
func (s *Selection) hit(x, y float32) (Point, bool) {
	best := -1
	nearest := float32(0)
	// contained says a band already holds the point. From then on a band the
	// surface placed more precisely can replace it — a text node the view
	// draws itself is the most precise — but a band that only shares the point's
	// line is never preferred to one the point lies in across. The nearest-band
	// fallback only applies while no band holds the point.
	contained, bestRank, bestInX := false, -1, false
	bestDist := float32(0)
	for i := range s.rows {
		r := &s.rows[i]
		if r.rect.W <= 0 || r.rect.H <= 0 {
			continue
		}
		if y >= r.rect.Y && y < r.rect.Y+r.rect.H {
			rank := rowRank(r)
			dist := distanceX(r.rect, x)
			inX := dist == 0
			// A row the point lies in across owns it, whatever its rank: a
			// fallback band of a table row spans the row, while a native cell
			// only spans its own column, so a press beside the cell must name
			// the band and not the cell on the same line.
			better := inX && !bestInX ||
				inX == bestInX && (rank > bestRank || rank == bestRank && dist < bestDist)
			if !contained || better {
				best, bestRank, bestInX, bestDist = i, rank, inX, dist
			}
			contained = true
			continue
		}
		if contained {
			continue
		}
		d := float32(0)
		switch {
		case y < r.rect.Y:
			d = r.rect.Y - y
		default:
			d = y - (r.rect.Y + r.rect.H)
		}
		if best < 0 || d < nearest {
			best, nearest = i, d
		}
	}
	if best < 0 {
		return Point{}, false
	}
	r := &s.rows[best]
	if r.native != nil {
		// The rune under the pointer, in the node's own shaping.
		col := s.nativeRuneAt(r, x, y)
		col = max(0, min(col, len(r.native.Model.Runes)-1))
		return Point{Key: r.key, Col: col}, true
	}
	col := 0
	if r.whole {
		// The surface's layout has no cell under the pointer: the line is the unit.
	} else if r.textRow {
		col = s.textCellAt(r, x, y)
	} else if s.cellWidth > 0 {
		col = int((x - r.rect.X) / s.cellWidth)
	}
	col = max(0, min(col, r.cells-1))
	col = clusterStart(r.text, col)
	return Point{Key: r.key, Col: col}, true
}

// distanceX is how far x is from a row's horizontal span, zero inside it.
func distanceX(r ui.Rect, x float32) float32 {
	switch {
	case x < r.X:
		return r.X - x
	case x >= r.X+r.W:
		return x - (r.X + r.W)
	}
	return 0
}

// rowRank orders the rows a point can fall in: a native text node is the one
// the user sees drawn there, over an exact band and a fallback split.
func rowRank(r *row) int {
	switch {
	case r.native != nil:
		return 2
	case r.exact:
		return 1
	}
	return 0
}

// nativeRuneAt maps a point inside a native row to the rune under it. The
// layout is the row's own spans, shaped at the width it painted, so the answer
// follows the wrapping and fonts the user sees.
func (s *Selection) nativeRuneAt(r *row, x, y float32) int {
	runes := r.native.Model.Runes
	if len(runes) == 0 {
		return 0
	}
	layout := s.nativeTextLayout(r)
	at := layout.PositionAt(ui.Point{X: x - r.rect.X, Y: y - r.rect.Y}).Index
	// at is the caret nearest the point. The rune is the one the point lies
	// on: the rune starting at the caret when the point is at or past it, else
	// the rune ending there.
	k, units := 0, 0
	for k < len(runes) {
		w := utf16.RuneLen(runes[k])
		if units+w > at {
			break
		}
		units += w
		k++
	}
	if k > 0 && x-r.rect.X < layout.Caret(at).X {
		k--
	}
	return min(k, len(runes)-1)
}

// nativeTextLayout shapes a native row's spans at its painted width, keeping
// the layout for the pointer events of the frame.
func (s *Selection) nativeTextLayout(r *row) *ui.TextLayout {
	c, ok := s.nativeLayouts[r.key]
	if ok && c.model == r.native.Model && c.width == r.rect.W {
		return c.layout
	}
	if s.nativeLayouts == nil {
		s.nativeLayouts = make(map[Key]nativeLayout)
	}
	layout := ui.ShapeRichTextWith(r.native.Spans, r.native.Font, ui.TextShape{Width: r.rect.W, Direction: r.native.Dir})
	s.nativeLayouts[r.key] = nativeLayout{model: r.native.Model, width: r.rect.W, layout: layout}
	return layout
}

// textCellAt maps a point inside a text row to the cell column of the rune
// under it, using the same shaping the paragraph is drawn with.
func (s *Selection) textCellAt(r *row, x, y float32) int {
	width := r.rect.W
	if width <= 0 {
		return 0
	}
	layout := ui.ShapeRichTextWith([]ui.Span{{Text: r.text}}, r.font, ui.TextShape{Width: width, Direction: r.dir})
	at := layout.PositionAt(ui.Point{X: x - r.rect.X, Y: y - r.rect.Y}).Index
	runes := []rune(r.text)
	units, n := 0, 0
	for _, ru := range runes {
		units += utf16.RuneLen(ru)
		if units > at {
			break
		}
		n++
	}
	col := 0
	for _, ru := range runes[:min(n, len(runes))] {
		col += runeCells(ru)
	}
	return col
}

// selectWord takes the run of word runes around p, as a double click does. A
// double click on blank space stays a click.
func (s *Selection) selectWord(p Point) {
	r := s.rowAt(p.Key)
	if r == nil || r.whole {
		s.selectRow(p)
		return
	}
	if r.native != nil {
		from, to := nativeWordAt(r.native.Model.Runes, p.Col)
		s.anchor = Point{Key: p.Key, Col: from}
		s.caret = Point{Key: p.Key, Col: to}
		s.has = true
		// A one-rune word has the click's own anchor and caret: without moved
		// it would read as a bare click and copy nothing.
		s.moved = nativeWordSelected(r.native.Model.Runes, p.Col)
		return
	}
	from, to := wordAt(r.text, p.Col)
	s.anchor = Point{Key: p.Key, Col: from}
	s.caret = Point{Key: p.Key, Col: to}
	s.has = true
	// Likewise a one-cell word ("b" in "a/b/c"): the selected rune makes it a
	// selection, while blank space stays a click.
	s.moved = wordSelected(r.text, p.Col)
}

// wordSelected reports whether a double click at cell col lands on a rune, so
// a one-cell selection is still a selection and not a click. Blank space, and
// the cells past a line's text, stay a click.
func wordSelected(text string, col int) bool {
	return strings.TrimSpace(sliceCells(text, col, col)) != ""
}

// nativeWordSelected is wordSelected for a native row's runes.
func nativeWordSelected(runes []rune, at int) bool {
	if len(runes) == 0 {
		return false
	}
	at = max(0, min(at, len(runes)-1))
	return !unicode.IsSpace(runes[at])
}

// selectRow takes the whole row, as a triple click does. A native row takes
// its node's source line.
func (s *Selection) selectRow(p Point) {
	r := s.rowAt(p.Key)
	if r == nil {
		s.anchor, s.caret, s.has, s.moved = p, p, true, true
		return
	}
	if r.native != nil {
		from, to := nativeSourceLine(r.native.Model, p.Col)
		s.anchor = Point{Key: p.Key, Col: from}
		s.caret = Point{Key: p.Key, Col: to}
		s.has, s.moved = true, true
		return
	}
	s.anchor = Point{Key: p.Key}
	s.caret = Point{Key: p.Key, Col: max(r.cells-1, 0)}
	s.has, s.moved = true, true
}

func (s *Selection) rowAt(key Key) *row {
	i, ok := s.index[key]
	if !ok {
		return nil
	}
	return &s.rows[i]
}

// wholeRow reports whether key names a row a projecting surface draws as a
// unit.
func (s *Selection) wholeRow(key Key) bool {
	r := s.rowAt(key)
	return r != nil && r.whole
}

// WholeRow reports whether key names a row a projecting surface draws as a
// unit. Its highlight spans the surface's width, not the canonical line's
// cells, which the surface's layout does not line up with.
func (s *Selection) WholeRow(key Key) bool { return s != nil && s.wholeRow(key) }

// RowRect is where row key was drawn in the committed frame, in window
// coordinates: the band a surface reported for it. It is the geometry a
// pointer hit test reads, and what an overlay drawn at a row starts from.
func (s *Selection) RowRect(key Key) (ui.Rect, bool) {
	r := s.rowAt(key)
	if r == nil || r.rect.W <= 0 || r.rect.H <= 0 {
		return ui.Rect{}, false
	}
	return r.rect, true
}

// Text is the clipboard text of the selection: the selected cells of each row
// in reading order, one line break between rows, blank cells past a line's
// text and trailing blank rows left out. A native row is the source between
// its endpoints instead, so the markers its view does not paint are included.
// A selection whose endpoints are not
// in this frame's rows copies the text it last resolved to (see snap): the
// document still owns those rows even when the frame does not draw them.
func (s *Selection) Text() string {
	if s == nil || s.Empty() {
		return ""
	}
	if _, _, _, _, ok := s.bounds(); !ok {
		if s.snapOK {
			return s.snap
		}
		return ""
	}
	text := s.textNow()
	s.snap, s.snapOK = text, true
	return text
}

// textNow builds the selection's text from the committed rows, which must hold
// both endpoints.
func (s *Selection) textNow() string {
	lo, hi, fromCol, toCol, ok := s.bounds()
	if !ok {
		return ""
	}
	var out strings.Builder
	for i := lo; i <= hi; i++ {
		r := &s.rows[i]
		if i > lo {
			out.WriteByte('\n')
		}
		if r.native != nil {
			// The source between the two endpoints, not the runes the view
			// draws: an emphasis's markers and a code span's backticks paint no
			// glyphs but occupy source bytes, so a selection keeps them. The
			// caret's rune is selected whole, and its end-aware offset leaves
			// out the markers that follow it unless the selection runs on into
			// the next text node.
			n := len(r.native.Model.Runes)
			if n == 0 {
				continue
			}
			from, to := 0, n
			if i == lo {
				from = fromCol
			}
			if i == hi {
				to = toCol + 1
			}
			from = max(0, min(from, n))
			to = max(0, min(to, n))
			if from > to {
				from = to
			}
			out.WriteString(r.native.Model.Slice(from, to))
			continue
		}
		if r.whole {
			// A projecting surface's row is one unit: a selection that reaches
			// it takes the whole canonical line, whatever cells the pointer was
			// over.
			out.WriteString(r.text)
			continue
		}
		from, to := 0, max(r.cells-1, 0)
		if i == lo {
			from = fromCol
		}
		if i == hi {
			to = toCol
		}
		out.WriteString(strings.TrimRight(sliceCells(r.text, from, to), " "))
	}
	return strings.TrimRight(out.String(), "\n")
}

// Cover reports the cells of row key the selection covers, for painting its
// background, and whether it covers any.
func (s *Selection) Cover(key Key) (from, to int, ok bool) {
	if s == nil || s.Empty() {
		return 0, 0, false
	}
	lo, hi, fromCol, toCol, ok := s.bounds()
	if !ok {
		return 0, 0, false
	}
	i, ok := s.index[key]
	if !ok || i < lo || i > hi {
		return 0, 0, false
	}
	if s.rows[i].whole {
		return 0, max(1, s.rows[i].cells) - 1, true
	}
	from, to = 0, max(1, s.rows[i].cells)-1
	if i == lo {
		from = fromCol
	}
	if i == hi {
		to = toCol
	}
	from = max(0, min(from, to))
	to = max(from, min(to, max(s.rows[i].cells-1, 0)))
	return from, to, true
}

// bounds returns the selected row indices and the endpoint columns in reading
// order.
func (s *Selection) bounds() (lo, hi, fromCol, toCol int, ok bool) {
	a, aok := s.index[s.anchor.Key]
	c, cok := s.index[s.caret.Key]
	if !aok || !cok {
		return 0, 0, 0, 0, false
	}
	lo, hi = a, c
	fromCol, toCol = s.anchor.Col, s.caret.Col
	if hi < lo || hi == lo && toCol < fromCol {
		lo, hi = hi, lo
		fromCol, toCol = toCol, fromCol
	}
	return lo, hi, fromCol, toCol, true
}

// DrawText paints the selection over a text row. The element is the paragraph
// the row was drawn as; spans are its rich text, so a selection rect follows
// the runes' own shaping.
func (s *Selection) DrawText(e ui.Element, key Key, spans []ui.Span, font ui.Font, dir ui.Direction, color ui.Color) {
	if s == nil {
		return
	}
	from, to, ok := s.Cover(key)
	if !ok {
		return
	}
	text := spansText(spans)
	start, end := cellRangeUnits(text, from, to)
	if start == end {
		return
	}
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		layout := ui.ShapeRichTextWith(spans, font, ui.TextShape{Width: r.W, Direction: dir})
		for _, rect := range layout.SelectionRects(ui.TextInputRange{Start: start, End: end}) {
			rect.X += r.X
			rect.Y += r.Y
			rect.W = min(rect.W, r.X+r.W-rect.X)
			rect.H = min(rect.H, r.Y+r.H-rect.Y)
			if rect.W > 0 && rect.H > 0 {
				p.Fill(rect, color, 0)
			}
		}
	})
}

// CellHighlight is the cells a cell-painted row selects, for gridRow.
type CellHighlight struct {
	From, To int
	Color    ui.Color
}

// Cells returns the row's selection as a grid-painted highlight.
func (s *Selection) Cells(key Key, color ui.Color) CellHighlight {
	from, to, ok := s.Cover(key)
	if !ok {
		return CellHighlight{}
	}
	return CellHighlight{From: from, To: to, Color: color}
}

// cellWidthOf is how many terminal cells text occupies.
func cellWidthOf(text string) int {
	n := 0
	for _, r := range text {
		n += runeCells(r)
	}
	return n
}

func runeCells(r rune) int {
	w := parse.RuneWidth(r)
	if w < 0 {
		return 0
	}
	return w
}

// clusterStart moves a column inside a wide rune to the column the rune starts
// at, so a selection never begins or ends on its second half.
func clusterStart(text string, col int) int {
	cell := 0
	for _, r := range text {
		w := runeCells(r)
		if w == 0 {
			continue
		}
		if col >= cell && col < cell+w {
			return cell
		}
		cell += w
	}
	return col
}

// sliceCells takes the runes that start in the inclusive cell range from..to.
// A wide rune is kept whole or left out entirely.
func sliceCells(text string, from, to int) string {
	var out strings.Builder
	cell := 0
	for _, r := range text {
		w := runeCells(r)
		if w == 0 {
			if out.Len() > 0 {
				out.WriteRune(r)
			}
			continue
		}
		if cell >= from && cell <= to {
			out.WriteRune(r)
		}
		cell += w
	}
	return out.String()
}

// cellRangeUnits converts an inclusive cell range into the UTF-16 range
// TextLayout uses, so SelectionRects can paint exactly those runes.
func cellRangeUnits(text string, from, to int) (start, end int) {
	cell, units := 0, 0
	start, end = -1, -1
	for _, r := range text {
		w := runeCells(r)
		n := utf16.RuneLen(r)
		if w == 0 {
			if start >= 0 {
				end = units + n
			}
			units += n
			continue
		}
		if cell >= from && cell <= to {
			if start < 0 {
				start = units
			}
			end = units + n
		}
		units += n
		cell += w
	}
	if start < 0 {
		return 0, 0
	}
	return start, end
}

// wordAt returns the inclusive cell range of the run of word runes around col,
// or col..col when col is on a boundary rune. Cells are walked as runes, so the
// second half of a wide rune belongs to that rune and is part of its word.
func wordAt(text string, col int) (from, to int) {
	type cellRune struct {
		start, width int
		r            rune
	}
	var cells []cellRune
	cell := 0
	for _, r := range text {
		w := runeCells(r)
		if w == 0 {
			continue
		}
		cells = append(cells, cellRune{start: cell, width: w, r: r})
		cell += w
	}
	at := -1
	for i, cr := range cells {
		if col >= cr.start && col < cr.start+cr.width {
			at = i
			break
		}
	}
	if at < 0 || !IsWordRune(cells[at].r) {
		return col, col
	}
	i, j := at, at
	for i > 0 && IsWordRune(cells[i-1].r) {
		i--
	}
	for j+1 < len(cells) && IsWordRune(cells[j+1].r) {
		j++
	}
	return cells[i].start, cells[j].start + cells[j].width - 1
}

// nativeWordAt returns the inclusive rune range of the word around rune at:
// a run of letters, digits and underscores, as Tern selects. A punctuation
// rune selects as itself.
func nativeWordAt(runes []rune, at int) (from, to int) {
	if len(runes) == 0 {
		return 0, 0
	}
	at = max(0, min(at, len(runes)-1))
	if !IsWordRune(runes[at]) {
		return at, at
	}
	i, j := at, at
	for i > 0 && IsWordRune(runes[i-1]) {
		i--
	}
	for j+1 < len(runes) && IsWordRune(runes[j+1]) {
		j++
	}
	return i, j
}

// IsWordRune is Tern's word rule: letters, digits and underscores, so that
// "hello,world" is two words and "foo_bar" one, and CJK text is one word.
func IsWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// nativeSourceLine returns the inclusive rune range of the source line that
// holds rune at. The model's marks map each rune back to its source bytes, so
// the whole line — markers and escapes the view does not paint included — is
// selected, and a soft break ends the line.
func nativeSourceLine(m *seltext.Model, at int) (from, to int) {
	if m == nil || len(m.Runes) == 0 {
		return 0, 0
	}
	n := len(m.Runes)
	at = max(0, min(at, n-1))
	prefix := m.SourceAt(0, false)
	src := m.Slice(0, n)
	off := m.SourceAt(at, false) - prefix
	off = max(0, min(off, len(src)))
	start := strings.LastIndexByte(src[:off], '\n') + 1
	end := len(src)
	if k := strings.IndexByte(src[off:], '\n'); k >= 0 {
		end = off + k
	}
	lineStart, lineEnd := prefix+start, prefix+end
	from, to = n, -1
	for i := 0; i < n; i++ {
		if s := m.SourceAt(i, false); s >= lineStart && s < lineEnd {
			if from == n {
				from = i
			}
			to = i
		}
	}
	if from == n {
		// A blank source line has no runes of its own: select the rune under
		// the pointer, as a double click there does.
		return at, at
	}
	return from, to
}

func spansText(spans []ui.Span) string {
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.Text)
	}
	return b.String()
}
