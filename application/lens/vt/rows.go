package vt

import (
	"strings"
)

// rows is Terminal's capture model: a small screen the command writes into, whose rows
// are handed to the lens as they scroll off ("one output line fed to a lens, when
// its row scrolls off an 8-row scratch screen", flow.exe's Luau API definition).
//
// Splitting output on line feeds is not enough: a program that positions the cursor
// draws its rows without one (PowerShell's Get-ChildItem writes "Directory: …" and
// then moves to the next row), a progress bar overwrites a row with "\r", and a long
// row soft-wraps at the width. All of that is screen state, so the tap keeps a
// screen and takes rows from it, as Terminal does.
type rows struct {
	cols int
	rows int
	// nextCols is a width the terminal adopted mid-frame. The rows laid out at
	// the old width stay until the program starts its next repaint: the bytes
	// still in flight were written for the old width, and wrapping them now
	// would give the repaint's cursor moves a different row count.
	nextCols int

	cells [][]rune     // the glyphs of each row
	soft  []bool       // the row was soft-wrapped: its line continues on the next one
	style [][]styleRun // the escapes seen on each row, with the column they began at
	// erased marks a row the program blanked but has not written since. It is
	// kept apart from soft: erase must not destroy the old frame's line
	// structure, which is how a repaint is measured, but a rewritten row must
	// not inherit the old wrap marker.
	erased        []bool
	emitted       []bool // rows already handed to the transcript before scrolling
	emittedLine   []bool // emitted rows that produced a line of their own
	curR          int
	curC          int
	pending       strings.Builder // a soft-wrapped line waiting for its last row
	pendingStyled strings.Builder // its escapes, in the order they arrived

	savedR, savedC       int
	savedCursor          bool
	cursorExcursion      bool
	scrollTop, scrollEnd int // half-open row range; zero end uses the screen's bottom
	drawingFixedRow      bool
}

// styleRun is one SGR sequence a row received, at the column the cursor was on
// when it arrived. Keeping the column lets a line be rebuilt as the program
// wrote it: its text with the escapes where they apply.
type styleRun struct {
	col int
	esc []byte
}

// scratchRows is the height of the capture screen: Terminal's scratch screen is 8 rows,
// so a lens sees a line once it has scrolled off and the last rows at finish.
const scratchRows = 8

func newRows(cols int) *rows { return newRowsH(cols, scratchRows) }

// newRowsH makes a screen of an explicit height. The tap keeps a tall one because
// programs (and Windows' ConPTY, which reflows output) address rows of the real
// console with absolute cursor moves; a screen shorter than those rows would fold
// them onto its last row and scramble the text.
func newRowsH(cols, height int) *rows {
	if cols < 1 {
		cols = 1
	}
	if height < 1 {
		height = scratchRows
	}
	r := &rows{cols: cols, rows: height}
	r.clear()
	return r
}

func (r *rows) clear() {
	r.cells = make([][]rune, r.rows)
	r.soft = make([]bool, r.rows)
	r.style = make([][]styleRun, r.rows)
	r.erased = make([]bool, r.rows)
	r.emitted = make([]bool, r.rows)
	r.emittedLine = make([]bool, r.rows)
	r.curR, r.curC = 0, 0
	r.savedR, r.savedC = 0, 0
	r.pending.Reset()
	r.pendingStyled.Reset()
	r.nextCols = 0
}

// setCols records the terminal's new width but leaves the rows laid out at the
// old one until content starts. A rich Live region redraws by moving up over
// them, and that cursor move is the only record of how many lines belong to the
// region; both dropping the rows and wrapping in-flight bytes at the new width
// made the redraw append another copy of the whole region instead.
func (r *rows) setCols(cols int) {
	if cols < 1 {
		cols = 1
	}
	if cols == r.cols {
		r.nextCols = 0
		return
	}
	r.nextCols = cols
	if r.curC > cols {
		r.curC = cols
	}
}

// applyCols starts using the width the terminal adopted while the last frame
// was being written. It is called before content, after any repaint prefix's
// cursor moves have used the old rows as their reference.
func (r *rows) applyCols() {
	if r.nextCols <= 0 || r.nextCols == r.cols {
		r.nextCols = 0
		return
	}
	r.cols = r.nextCols
	r.nextCols = 0
	if r.curC > r.cols {
		r.curC = r.cols
	}
}

func (r *rows) put(ch rune, w int) {
	if w < 1 {
		w = 1
	}
	if r.curC+w > r.cols {
		// The row is full: the screen wraps, and the row is marked soft-wrapped so
		// the two display rows are one logical line for the lens. Its text joins the
		// line's pending text now that the row is complete.
		r.soft[r.curR] = true
		text, _ := r.rowLine(r.curR)
		r.pending.WriteString(text)
		r.pendingStyled.WriteString(r.styledLine(r.curR))
		r.cells[r.curR] = nil
		r.style[r.curR] = nil
		r.curR++
		r.curC = 0
		r.scrollIfNeeded(nil)
	}
	if r.erased[r.curR] {
		r.erased[r.curR] = false
		r.soft[r.curR] = false
	}
	row := r.cells[r.curR]
	for len(row) < r.curC+w {
		row = append(row, ' ')
	}
	if row[r.curC] == 0 {
		row[r.curC] = ch
	} else {
		row[r.curC] = ch
	}
	for i := 1; i < w; i++ {
		row[r.curC+i] = 0 // the wide glyph's padding cell
	}
	r.cells[r.curR] = row
	r.emitted[r.curR] = false
	r.curC += w
}

// styleBytes records the program's escapes for the row the cursor is on.
func (r *rows) styleBytes(b []byte) {
	r.style[r.curR] = append(r.style[r.curR], styleRun{col: r.curC, esc: append([]byte(nil), b...)})
}

func (r *rows) cr() { r.curC = 0 }

// moveTo positions the cursor, as CSI row;col H does: a program that draws a table
// with cursor addressing puts each of its rows down without a line feed.
func (r *rows) moveTo(row, col int) {
	if row < 0 {
		row = 0
	}
	if col < 0 {
		col = 0
	}
	if row > r.rows-1 {
		row = r.rows - 1
	}
	if col > r.cols-1 {
		col = r.cols - 1
	}
	r.curR, r.curC = row, col
}

func (r *rows) saveCursor() {
	r.savedR, r.savedC = r.curR, r.curC
	r.savedCursor, r.cursorExcursion = true, true
}

func (r *rows) restoreCursor() {
	if r.savedCursor {
		r.curR, r.curC = r.savedR, r.savedC
	}
	r.cursorExcursion, r.drawingFixedRow = false, false
}

func (r *rows) setScrollRegion(top, end int) {
	if end != 0 && end <= top+1 {
		return
	}
	r.scrollTop, r.scrollEnd = top, end
	r.curR, r.curC = 0, 0
	r.drawingFixedRow = false
}

func (r *rows) position(row, col int, out *[]Line) {
	row = max(row, 0)
	// A saved-cursor visit outside the scroll margins redraws fixed screen
	// content, such as apt's progress bar. The live terminal still gets it.
	fixed := r.cursorExcursion && (row < r.scrollTop || r.scrollEnd > 0 && row >= r.scrollEnd)
	if !fixed && !r.drawingFixedRow && row > r.curR {
		r.advanceTo(row, out)
	}
	r.moveTo(row, col)
	r.drawingFixedRow = fixed
}

// eraseLine blanks the row from the cursor (CSI K), as a progress redraw does.
func (r *rows) eraseLine() {
	row := r.cells[r.curR]
	if len(row) > r.curC {
		row = row[:r.curC]
	}
	r.cells[r.curR] = row
	if r.curC == 0 {
		// The whole row is blank now. Keep its wrap marker: a repaint measures
		// the old frame by the line structure, and the row may be rewritten
		// by the new frame with a different one.
		r.erased[r.curR] = true
	}
	runs := r.style[r.curR]
	k := 0
	for k < len(runs) && runs[k].col < r.curC {
		k++
	}
	r.style[r.curR] = runs[:k]
}

// eraseDisplay blanks the screen (CSI 2J), which a program does when it rewrites
// its output rather than appending it.
func (r *rows) eraseDisplay() {
	for i := range r.cells {
		r.cells[i] = nil
		r.soft[i] = false
		r.style[i] = nil
		r.erased[i] = false
	}
}

func (r *rows) back() {
	if r.curC > 0 {
		r.curC--
	}
}

func (r *rows) tab() {
	next := (r.curC/8 + 1) * 8
	for r.curC < next && r.curC < r.cols {
		r.put(' ', 1)
	}
}

// down moves to the next row, scrolling the screen (and emitting a line) when it
// moves past the last one.
func (r *rows) down(out *[]Line) {
	r.curC = 0
	r.curR++
	r.scrollIfNeeded(out)
}

// advanceTo moves the cursor to a later row, emitting the rows it passes in order:
// a program that jumps down with absolute addressing (git show --stat does) must
// not have the rows it skipped arrive after the ones it wrote below them.
func (r *rows) advanceTo(row int, out *[]Line) {
	if row > r.rows-1 {
		row = r.rows - 1
	}
	for r.curR < row && r.curR < r.rows {
		if !r.emitted[r.curR] {
			r.emitRow(out)
		}
		r.curR++
	}
	r.curC = 0
}

// newline ends the current row. When the row ends a logical line it is emitted at
// once, so a running block shows what has been printed without waiting for the
// scratch screen to fill; a row the console wrapped keeps its pending text for the
// row that follows.
func (r *rows) newline(out *[]Line) {
	r.emitRow(out)
	r.curC = 0
	r.curR++
	r.scrollIfNeeded(out)
}

// logicalStart is the first display row of the logical line row belongs to.
func (r *rows) logicalStart(row int) int {
	if row >= r.rows {
		row = r.rows - 1
	}
	for row > 0 && r.soft[row-1] {
		row--
	}
	return row
}

// reopenable reports how many lines the rows from start to end already handed
// to the lens. start must be the first display row of a logical line and end
// the bottom row the repaint moved over. Only that range is counted: rows
// below it were not rewritten and their lines must stay in the store.
func (r *rows) reopenable(start, end int) (int, bool) {
	if start < 0 || start >= r.rows {
		return 0, false
	}
	if end < start {
		end = start
	}
	n := r.lineCount(start, end)
	if n == 0 {
		return 0, false
	}
	return n, true
}

// lineCount counts the lines the rows from start to end handed to the lens.
func (r *rows) lineCount(start, end int) int {
	if start < 0 {
		start = 0
	}
	if end > r.rows-1 {
		end = r.rows - 1
	}
	n := 0
	for i := start; i <= end; i++ {
		if r.emittedLine[i] {
			n++
		}
	}
	return n
}

// regionLines counts the logical lines the region occupies. Every display row
// but a wrapped line's last one continues into the next, so the rows that do
// not continue end a line. The count includes a line still being written: its
// last display row is the cursor's row.
func (r *rows) regionLines(start, end int) int {
	if start < 0 {
		start = 0
	}
	if end > r.rows-1 {
		end = r.rows - 1
	}
	n := 0
	for i := start; i <= end; i++ {
		if !r.soft[i] {
			n++
		}
	}
	return n
}

// reopen marks the rows a rewind took back for a rewrite. from is the row the
// rewrite starts at: any head of its logical line above it has been discarded,
// because the program's frame is narrower than the wrapped line it landed in
// and will never rewrite that head. A row that is erased but not rewritten must
// not become a blank line at flush, so an emptied row stays emitted; writing to
// it marks it unemitted again.
func (r *rows) reopen(from, to int) {
	if from < 0 {
		from = 0
	}
	if to > r.rows-1 {
		to = r.rows - 1
	}
	if to < from {
		to = from
	}
	for i := from; i <= to; i++ {
		r.emittedLine[i] = false
		r.emitted[i] = len(r.cells[i]) == 0
		// The row is being rewritten; escapes from the frames it already held
		// would otherwise repeat the line's text once per frame.
		r.style[i] = nil
	}
}

// discard drops the rows above a repaint's start row. They hold part of the
// region the program is replacing, but its cursor stopped below them (its lines
// occupy more display rows than its own count), so its new frame never rewrites
// them; keeping them would emit a duplicate (or a blank line) at flush. The
// rows are marked emitted so they produce no line.
func (r *rows) discard(from, to int) {
	if from < 0 {
		from = 0
	}
	if to > r.rows {
		to = r.rows
	}
	for i := from; i < to; i++ {
		r.cells[i] = nil
		r.soft[i] = false
		r.style[i] = nil
		r.emitted[i] = true
		r.emittedLine[i] = false
	}
}

// discardPending drops the text of a soft-wrapped line a rewind is about to
// rewrite. The line's earlier display rows already fed pending, while erase
// only touches the row under the cursor; without this the rewritten frame
// carried the old line's head into its first new line.
func (r *rows) discardPending(from int) {
	if r.pending.Len() == 0 && r.pendingStyled.Len() == 0 {
		return
	}
	start := r.curR
	for start > 0 && r.soft[start-1] {
		start--
	}
	if from > start {
		return
	}
	r.pending.Reset()
	r.pendingStyled.Reset()
}

func (r *rows) emitRow(out *[]Line) {
	text, soft := r.rowLine(r.curR)
	if r.erased[r.curR] {
		soft = false
	}
	r.pending.WriteString(text)
	r.pendingStyled.WriteString(r.styledLine(r.curR))
	if !soft {
		*out = append(*out, Line{Text: r.pending.String(), Styled: r.pendingStyled.String()})
		r.pending.Reset()
		r.pendingStyled.Reset()
	}
	// Keep the cells: a program that moves the cursor back over this row (a
	// progress region) rewrites it, and a row it leaves alone is emitted again
	// at flush. Clearing them would leave a rewind nothing to re-emit.
	r.soft[r.curR] = false
	r.emitted[r.curR] = true
	r.emittedLine[r.curR] = !soft
}

// scrollIfNeeded scrolls the screen up while the cursor is below it, emitting the
// row that leaves the top.
func (r *rows) scrollIfNeeded(out *[]Line) {
	for r.curR >= r.rows {
		r.curR--
		r.scrollOne(out)
	}
}

func (r *rows) scrollOne(out *[]Line) {
	// A row already handed to the lens keeps its cells so a cursor-up can
	// rewrite it; scrolling it away now must not hand the same line over again.
	emitted := r.emitted[0]
	line, soft := r.rowLine(0)
	styled := r.styledLine(0)
	r.cells = append(r.cells[1:], nil)
	r.soft = append(r.soft[1:], false)
	r.style = append(r.style[1:], nil)
	r.emitted = append(r.emitted[1:], false)
	r.emittedLine = append(r.emittedLine[1:], false)
	r.erased = append(r.erased[1:], false)
	if emitted {
		return
	}
	written := len(line) > 0 || styled != "" || soft
	// A real blank line was already emitted on LF. An empty slot at the
	// top of the scratch screen must not turn into another blank line.
	if !written {
		return
	}
	r.pending.WriteString(line)
	r.pendingStyled.WriteString(styled)
	if soft {
		return // the logical line goes on in the row that followed
	}
	if out != nil {
		*out = append(*out, Line{Text: r.pending.String(), Styled: r.pendingStyled.String()})
	}
	r.pending.Reset()
	r.pendingStyled.Reset()
}

// styledLine is a row as the program wrote it: its text with the SGR escapes
// inserted at the columns they arrived at. A line's text and escapes are kept
// apart from the cells' final state, so a lens that replays the line through an
// ANSI screen needs them together; escapes alone would draw blank rows.
func (r *rows) styledLine(i int) string {
	cells, runs := r.cells[i], r.style[i]
	last := len(cells) - 1
	for last >= 0 && (cells[last] == 0 || cells[last] == ' ') {
		last--
	}
	if len(runs) == 0 {
		var b strings.Builder
		for _, ch := range cells[:last+1] {
			if ch != 0 {
				b.WriteRune(ch)
			}
		}
		return b.String()
	}
	var b strings.Builder
	k := 0
	for col := 0; col <= last; col++ {
		for k < len(runs) && runs[k].col <= col {
			b.Write(runs[k].esc)
			k++
		}
		if cells[col] != 0 {
			b.WriteRune(cells[col])
		}
	}
	for ; k < len(runs); k++ {
		b.Write(runs[k].esc)
	}
	return b.String()
}

// rowLine is a row's text, wide glyphs kept and padding cells dropped.
func (r *rows) rowLine(i int) (text string, soft bool) {
	var b strings.Builder
	for _, ch := range r.cells[i] {
		if ch == 0 {
			continue
		}
		b.WriteRune(ch)
	}
	return strings.TrimRight(b.String(), " "), r.soft[i]
}

// flush emits the remaining rows and resets the scratch screen.
func (r *rows) flush(out *[]Line) {
	r.savedCursor, r.cursorExcursion, r.drawingFixedRow = false, false, false
	// Trailing blank rows are the empty rest of the screen and are not output; a
	// blank row before the content is a blank line of the command's output.
	last := -1
	for i := 0; i < r.rows; i++ {
		if text, _ := r.rowLine(i); text != "" {
			last = i
		}
	}
	if last < 0 {
		r.clear()
		return
	}
	var b, sb strings.Builder
	b.WriteString(r.pending.String())
	sb.WriteString(r.pendingStyled.String())
	r.pending.Reset()
	r.pendingStyled.Reset()
	for i := 0; i <= last; i++ {
		if r.emitted[i] {
			continue
		}
		if r.erased[i] && len(r.cells[i]) == 0 {
			continue
		}
		text, soft := r.rowLine(i)
		if r.erased[i] {
			soft = false
		}
		b.WriteString(text)
		sb.WriteString(r.styledLine(i))
		if soft {
			continue
		}
		*out = append(*out, Line{Text: b.String(), Styled: sb.String()})
		b.Reset()
		sb.Reset()
	}
	if b.Len() > 0 {
		*out = append(*out, Line{Text: b.String(), Styled: sb.String()})
	}
	r.clear()
}

// Line is one captured output line, from the screen.
type Line struct {
	Text   string
	Styled string
}
