// Package vt taps the terminal's byte stream: it parses the OSC the shell
// integration sends (133 command marks, 7 working directory, 9;4 progress,
// 7501 program status), splits the output into lines, and fills the block
// store. It only observes; the bytes go on to the terminal unchanged.
package vt

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/mslxl/natcatty/application/lens/lens/parse"
	"github.com/mslxl/natcatty/application/lens/model"
)

const (
	stGround = iota
	stEsc
	stCSI
	stOSC
	stOSCEsc
	// stString and stStringEsc swallow a control string's payload: APC (Kitty
	// graphics), DCS (Sixel), PM and SOS carry pictures or private data, not
	// command output. Without them the payload after ESC _ or ESC P became
	// block text ("Gf=100,a=T;iVBORw…"), the garbage a picture left in its
	// command's output.
	stString
	stStringEsc
)

// Tap is the incremental parser. Feed it every byte the PTY produced, in
// order; it may be called from any goroutine, and the store guards itself.
type Tap struct {
	store *model.Store

	state  int
	osc    []byte
	line   []byte
	raw    []byte
	sawCR  bool
	bells  atomic.Int64
	colsMu sync.RWMutex
	cols   int // capture width in cells; 0 disables soft-wrap joining
	col    int // cells used by the current logical line

	// binBuf accumulates ground-state bytes while the running command is
	// binary-captured (lens.ByteSink). They are flushed to the engine through
	// the store at the end of every chunk (holding back any trailing escape
	// prefix that might be a split OSC 133;D) and in full on command end.
	binBuf []byte
	// binTail keeps the last binTerminatorScanBytes of the binary stream across
	// chunks so an OSC 133;D split across two PTY reads is still recognized and
	// re-emitted whole into the filtered terminal stream.
	binTail []byte
	// binaryCapture caches t.store.BinaryRunning() for the active command so
	// FeedFilter does not lock the store on every byte of a multi-megabyte file.
	binaryCapture bool

	// ansi keeps the same line with escapes, and escLine/escBlock mark where the
	// last escape began so our own OSC marks (133/7/9/7501) can be dropped from
	// it while the program's colours stay.
	ansi      []byte
	escStart  int
	escActive bool
	// utf8Carry holds a multi-byte rune whose bytes were split across reads.
	// Decoding the fragment as it stands writes one U+FFFD cell per byte for a
	// single glyph, so a row that fit becomes wider than the program laid it
	// out: it soft-wraps, the program's cursor-up moves stop matching the
	// rows, and every repaint of a Rich region appends another copy.
	utf8Carry []byte

	// inCommand is between OSC 133;C and OSC 133;D.
	inCommand bool
	atPrompt  bool
	// rewind is the top row a repaint prefix has moved back over, and hasRewind
	// says one is open. Rich's Live region erases and moves up one row at a
	// time before writing its next frame; retracting on each CSI A rebuilt the
	// lens once per row and, when the move landed inside one of our wrapped
	// lines, took back the wrong rows. The prefix is settled once, when the
	// program starts writing the new frame.
	rewind int
	// rewindEnd is the row the cursor was on before the prefix moved up: the
	// last row of the frame being replaced. Only rows up to it are retracted;
	// rows below it may belong to output the region never rewrote.
	rewindEnd int
	hasRewind bool
	// alt is DECSET ?47/?1047/?1049: a full-screen program
	// (vim, less, top) owns the screen, and what it paints is not the
	// command's output. The terminal restores the main screen when the
	// program quits, so the tap ignores the painting in between instead of
	// keeping a monochrome copy of the TUI in the block.
	alt bool
	// tookOver records that the running command cleared the main screen
	// (CSI 2 J or 3 J). procps top is the important case: unlike Darwin's top
	// and vim it does not take the alternate screen, it clears and repaints the
	// main one. The Pane must then draw the screen from its own first row, not
	// from the shell's prompt row, which the program has overwritten. Atomic
	// because the UI thread reads it while the reader feeds the tap.
	tookOver atomic.Bool
	// Netcatty's session hook reports the exact typed command and cwd in a
	// private OSC 1337 marker immediately before the standard OSC 133;C mark.
	// Keeping it here lets the Terminal lens path work with Natcatty's existing
	// capture hook as well as shells that put the line directly in OSC 133;C.
	pendingTyped string
	pendingCwd   string

	// marks records one entry per OSC 133;C the stream delivered: the block
	// that mark started (-1 when it started none: Enter on an empty prompt,
	// Nushell's duplicate mark) and the store epoch at the mark. The terminal
	// flow pairs these in order with the prompt rows its own mirror captures at
	// the same marks, which is how a finished block gets the shell's real
	// prompt.
	marksMu sync.Mutex
	marks   []CommandMark

	// The capture screen: Terminal feeds a lens the rows of an 8-row scratch screen as
	// they scroll off it, not the bytes' line feeds. Rows emitted by the screen are
	// drained into the store after each step.
	rowsModel *rows
	rowsOut   []Line
	fixedLine []byte
	csi       []byte
	cwd       string

	// Progress is what OSC 9;4 reported last.
	Progress float64
	HasProg  bool
	// Status is what OSC 7501 reported last: working, waiting, finished, failed.
	Status string
}

// CommandMark is one OSC 133;C a tap saw: the block it started, and the store
// epoch at that moment. The epoch is read in the tap, before a later OSC 133;D
// in the same read can clear the store and restart block ids, so a consumer
// that keys data by block id can tell which run the id belongs to.
type CommandMark struct {
	ID    int
	Epoch uint64
}

// maxMarks bounds the command-mark queue. The flow drains it after every feed,
// so the cap only matters for a mirror that is never bound (its captures are
// not recorded either, and both queues keep the same tail).
const maxMarks = 4096

// New makes a tap that fills store.
func New(store *model.Store) *Tap { return &Tap{store: store} }

// recordMark appends one OSC 133;C mark: the block it started, or -1.
func (t *Tap) recordMark(id int) {
	mark := CommandMark{ID: id, Epoch: t.store.Epoch()}
	t.marksMu.Lock()
	t.marks = append(t.marks, mark)
	if len(t.marks) > maxMarks {
		t.marks = append([]CommandMark(nil), t.marks[len(t.marks)-maxMarks:]...)
	}
	t.marksMu.Unlock()
}

// TakeCommandMarks returns and clears the OSC 133;C marks recorded since the
// last call, in stream order. The terminal flow pairs them with the prompt rows
// it captured at the same marks.
func (t *Tap) TakeCommandMarks() []CommandMark {
	t.marksMu.Lock()
	defer t.marksMu.Unlock()
	marks := t.marks
	t.marks = nil
	return marks
}

// WithCols tells the tap the pseudo-console's width so it can join rows that
// the console soft-wrapped. Terminal does the same in its lens capture ("soft-
// wrapped rows joined", flow.exe strings line 801257-801258), because a lens
// must see one logical line, not the display rows.
// Cwd is the working directory the shell last reported with OSC 7.
func (t *Tap) Cwd() string { return t.cwd }

func (t *Tap) WithCols(cols int) *Tap {
	t.SetCols(cols)
	return t
}

// SetCols sets the width the console soft-wraps at; the app resizes it when the
// window changes size, from the UI thread while the reader feeds this tap.
func (t *Tap) SetCols(cols int) {
	t.colsMu.Lock()
	t.cols = cols
	t.colsMu.Unlock()
	if t.rowsModel != nil && cols > 0 {
		t.rowsModel.setCols(cols)
	}
}

// captureRows is the height of the tap's capture screen: tall enough for the
// absolute row addressing that Windows' ConPTY emits when it reflows output.
const captureRows = 200

// screen is the capture screen: the command's output is written into it, and the
// rows it scrolls off are the lines a lens reads.
func (t *Tap) screen() *rows {
	if t.rowsModel == nil {
		cols := t.Cols()
		if cols <= 0 {
			cols = 200 // no width known: rows cannot wrap, so nothing is misjoined
		}
		t.rowsModel = newRowsH(cols, captureRows)
	}
	return t.rowsModel
}

// drain hands the rows the screen emitted to the block: one lens line each, and the
// same text as raw output.
func (t *Tap) drain() {
	for _, ln := range t.rowsOut {
		if ln.Text != "" {
			t.store.AddLine(model.Line{Text: ln.Text, Styled: ln.Styled})
		}
		t.store.Append([]byte(ln.Text + "\n"))
	}
	t.rowsOut = t.rowsOut[:0]
	if t.state != stString && t.state != stStringEsc {
		// A control string's introducer stays in the buffer until its end cuts
		// it: the payload arrives over many reads, and the offset recorded at
		// the introducer only means anything while the buffer it points into
		// is the same one.
		t.ansi = t.ansi[:0]
	}
}

// Bells counts the bells the program rang (BEL, 0x07). An OSC may end with a BEL
// too, and that one is not a bell, so only the ground state counts.
func (t *Tap) Bells() int64 { return t.bells.Load() }

// ScreenCleared reports whether the command running now has cleared the main
// screen. The Pane then shows the screen from its first row rather than
// cropping at the shell's prompt row: a main-screen TUI (procps top) repaints
// over the prompt, and a prompt row that still names a line of its screen kept
// only the rows below it, leaving the top of the program's own screen blank.
func (t *Tap) ScreenCleared() bool { return t.tookOver.Load() }

// applyCSI follows the cursor operations a program uses to draw its rows without
// line feeds (PowerShell's formatting does), and the erases it uses to redraw.
func (t *Tap) applyCSI(final byte) {
	if final == 'h' || final == 'l' {
		// DECSET/DECRST: of the modes a program sets, only the alternate
		// screen matters to the transcript.
		if len(t.csi) > 0 && t.csi[0] == '?' {
			for _, field := range strings.Split(string(t.csi[1:]), ";") {
				if n, err := strconv.Atoi(field); err == nil && (n == 47 || n == 1047 || n == 1049) {
					t.alt = final == 'h'
					return
				}
			}
		}
		return
	}
	if t.alt {
		return // the program's painting is not the command's output
	}
	if !t.inCommand {
		// Line editors repaint the prompt with an erase and no command
		// markers. A program erasing its own screen still owns its block.
		if t.atPrompt && final == 'J' && (string(t.csi) == "2" || string(t.csi) == "3") {
			t.store.Clear()
		}
		return
	}
	r := t.screen()
	parts := strings.Split(string(t.csi), ";")
	arg := func(i, def int) int {
		if i < len(parts) {
			if n, err := strconv.Atoi(parts[i]); err == nil && n > 0 {
				return n
			}
		}
		return def
	}
	switch final {
	case 'H', 'f':
		t.flushFixedLine()
		row := arg(0, 1) - 1
		t.rewindTo(row)
		r.position(row, arg(1, 1)-1, &t.rowsOut)
		t.drain()
	case 'A':
		t.flushFixedLine()
		row := r.curR - arg(0, 1)
		t.noteRewind(row)
		r.position(row, r.curC, &t.rowsOut)
	case 'B':
		t.flushFixedLine()
		row := r.curR + arg(0, 1)
		t.rewindTo(row)
		r.position(row, r.curC, &t.rowsOut)
		t.drain()
	case 'r':
		for _, c := range t.csi {
			if c != ';' && (c < '0' || c > '9') {
				return
			}
		}
		if len(parts) <= 2 {
			t.flushFixedLine()
			r.setScrollRegion(arg(0, 1)-1, arg(1, 0))
		}
	case 's':
		if len(t.csi) == 0 {
			r.saveCursor()
		}
	case 'u':
		if len(t.csi) == 0 {
			t.flushFixedLine()
			t.rewindTo(r.savedR)
			r.restoreCursor()
		}
	case 'C':
		r.moveTo(r.curR, r.curC+arg(0, 1))
	case 'D':
		r.moveTo(r.curR, r.curC-arg(0, 1))
	case 'G':
		r.moveTo(r.curR, arg(0, 1)-1)
	case 'K':
		if !r.drawingFixedRow {
			r.eraseLine()
		}
	case 'J':
		v := arg(0, 1)
		if v == 2 {
			r.eraseDisplay()
		}
		if v == 2 || v == 3 {
			// The command owns the main screen now; the Pane draws it from
			// its first row instead of cropping at the shell's prompt (see
			// ScreenCleared).
			if !t.tookOver.Swap(true) {
				t.store.ScreenErased()
			}
		}
	case 'm':
		t.beginContent()
		if !r.drawingFixedRow {
			r.styleBytes([]byte{0x1b, '['})
			r.styleBytes(t.csi)
			r.styleBytes([]byte{'m'})
		}
	}
}

// noteRewind opens a repaint prefix at target. A Rich Live redraw moves up with
// CSI A once per row; taking the lines back on the first move would leave the
// rest of the prefix crossing rows the store no longer has, so the lowest row
// is recorded and the whole region is settled when content starts.
func (t *Tap) noteRewind(target int) {
	r := t.screen()
	if target < 0 {
		target = 0
	}
	if target >= r.curR || r.drawingFixedRow {
		return
	}
	if r.cursorExcursion && (target < r.scrollTop || r.scrollEnd > 0 && target >= r.scrollEnd) {
		return
	}
	if !t.hasRewind {
		t.rewindEnd = r.curR
		t.rewind = target
		t.hasRewind = true
		return
	}
	if target < t.rewind {
		t.rewind = target
	}
}

// settleRewind takes back everything the open repaint prefix moved over. It
// runs before the prefix's first content byte, so the lens sees one frame
// replacement instead of one rebuild per cursor move.
func (t *Tap) settleRewind() {
	if !t.hasRewind {
		return
	}
	target := t.rewind
	end := t.rewindEnd
	t.hasRewind = false
	t.repaintFrom(target, end)
}

// beginContent runs before a byte that starts or continues the program's
// output. A pending width change is adopted here, but only after an open
// repaint prefix has been settled: the prefix's cursor moves describe rows laid
// out at the old width, and wrapping them at the new one would change how many
// rows it crosses.
func (t *Tap) beginContent() {
	if t.hasRewind {
		t.settleRewind()
		return
	}
	t.screen().applyCols()
}

// rewindTo takes back the lines a one-step cursor move is about to rewrite.
// Rows a program saves and restores around are left to the fixed-row path,
// which captures them as a status line instead.
func (t *Tap) rewindTo(target int) {
	r := t.screen()
	if target < 0 {
		target = 0
	}
	if target >= r.curR || r.drawingFixedRow {
		return
	}
	t.repaintFrom(target, r.curR)
}

// repaintFrom retracts the rows from target down and reopens them for the new
// frame. target may be the row the cursor is already on: a settled prefix ends
// there. end is the bottom row the prefix moved over, so output below the
// region is left alone. The top of the replacement is found from the number of
// lines the program moved over, not from the display row its cursor stopped on:
// a line wider than the terminal wraps, so the program's count and our rows do
// not line up. Rows above that top belong to the old region and are dropped.
func (t *Tap) repaintFrom(target, end int) {
	r := t.screen()
	if target < 0 {
		target = 0
	}
	if target > r.curR || r.drawingFixedRow {
		return
	}
	if r.cursorExcursion && (target < r.scrollTop || r.scrollEnd > 0 && target >= r.scrollEnd) {
		return
	}
	if end < target {
		end = target
	}
	r.applyCols()
	start := r.logicalStart(target)
	// A program that repaints its whole region moves up once per line it
	// wrote. When the region's lines occupy more display rows than that (the
	// program rendered wider than the terminal and the terminal wrapped them),
	// the move lands partway into the region. Comparing the lines already
	// handed over with the rows the program crossed makes the region start at
	// the line the program's count reaches, not at the display row its cursor
	// happened to stop on.
	crossed := end - target + 1
	for start > 0 && r.regionLines(start, end) < crossed {
		start = r.logicalStart(start - 1)
	}
	n, ok := r.reopenable(start, end)
	if !ok {
		return
	}
	r.discardPending(start)
	r.discard(start, target)
	t.drain()
	if !t.store.RetractLines(n) {
		return
	}
	r.reopen(target, end)
}

// Cols is the width the tap joins wrapped rows at.
func (t *Tap) Cols() int {
	t.colsMu.RLock()
	defer t.colsMu.RUnlock()
	return t.cols
}

// Feed parses a chunk of the program's output.
func (t *Tap) Feed(b []byte) {
	t.FeedFilter(b)
}

// FeedFilter parses a chunk of the program's output and returns the slice of
// bytes that should continue on to the terminal (everything outside an active
// binary capture, plus the complete OSC 133;D mark that ends one). Filtering
// inline with the parser guarantees exact byte alignment with no separate
// offset tracking that can drift across stripped or highlighted streams.
func (t *Tap) FeedFilter(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	whole := b
	if len(t.utf8Carry) > 0 {
		// Complete the rune the previous read cut short before parsing this
		// one, so the screen sees one glyph at its own width.
		consumed := 0
		complete := false
		for consumed < len(b) {
			t.utf8Carry = append(t.utf8Carry, b[consumed])
			consumed++
			if !utf8.FullRune(t.utf8Carry) {
				continue
			}
			r, size := utf8.DecodeRune(t.utf8Carry)
			if size == len(t.utf8Carry) {
				if !t.alt && !t.binaryCapture {
					t.ansi = append(t.ansi, b[:consumed]...)
				}
				t.beginContent()
				t.screen().put(r, parse.RuneWidth(r))
				complete = true
			}
			// A carried fragment is resolved either by completing the rune or
			// by being invalid; it cannot grow past this read.
			t.utf8Carry = t.utf8Carry[:0]
			break
		}
		switch {
		case complete:
			b = b[consumed:]
		case len(t.utf8Carry) > 0:
			// The read still ends mid-rune: the bytes themselves are ordinary
			// text and must reach the terminal unchanged.
			if !t.alt && !t.binaryCapture {
				t.ansi = append(t.ansi, b...)
			}
			t.flushRaw()
			return whole
		default:
			// An invalid fragment: drop it and parse this read on its own. Its
			// bytes stay in the styled line, which is built from the stream.
			if !t.alt && !t.binaryCapture {
				t.ansi = append(t.ansi, b[:consumed]...)
			}
			b = b[consumed:]
		}
	}
	var filtered []byte
	filtering := false
	keepFrom := 0
	for i := 0; i < len(b); i++ {
		c := b[i]
		// Keep every byte for the styled line; an OSC that turns out to be one of
		// our own marks is truncated back to escStart when it is dispatched. An
		// alternate screen's painting is not kept: it belongs to the program,
		// not to the command's output. A control string's payload is not kept
		// either, byte by byte as it arrives: an image is read in many reads,
		// and the buffer is emptied after each of them, so remembering the
		// introducer's offset alone could never cut the payload back out.
		if !t.alt && !t.binaryCapture && t.state != stString && t.state != stStringEsc {
			t.ansi = append(t.ansi, c)
		}
		switch t.state {
		case stGround:
			switch {
			case t.inCommand && !t.alt && t.binaryCapture:
				// A binary capture (lens.ByteSink): every byte is the binary
				// payload, including the control characters and the escape
				// introducer. High-entropy payload produces \x1b bytes often
				// enough that the regular escape machine would swallow whole
				// APC/OSC/CSI sequences over them and lose the picture, so the
				// only sequence this mode recognizes is the exact end-of-command
				// mark — OSC 133;D plus its terminator — scanned for with a
				// sliding match over binTail across chunks.
				if !filtering {
					filtering = true
					filtered = make([]byte, 0, len(b))
				}
				if keepFrom < i {
					filtered = append(filtered, b[keepFrom:i]...)
				}
				keepFrom = i + 1
				t.binBuf = append(t.binBuf, c)
				t.binTail = append(t.binTail, c)
				if len(t.binTail) > binTerminatorScanBytes {
					copy(t.binTail, t.binTail[len(t.binTail)-binTerminatorScanBytes:])
					t.binTail = t.binTail[:binTerminatorScanBytes]
				}
				// The terminator can only complete on a BEL or a backslash —
				// anything else is payload, and scanning the tail on every
				// payload byte is waste on a large file.
				if c == 0x07 || c == '\\' {
					if status, termLen, done := matchBinaryTerminator(t.binTail); done {
						// Re-emit the complete OSC 133;D mark into the filtered
						// stream so downstream consumers (session tap, bell
						// mirror, visible terminal) close the command cleanly
						// even when the mark arrived split across two reads.
						filtered = append(filtered, t.binTail[len(t.binTail)-termLen:]...)
						if len(t.binBuf) >= termLen {
							t.binBuf = t.binBuf[:len(t.binBuf)-termLen]
						} else {
							t.binBuf = t.binBuf[:0]
						}
						t.flushBinaryAll()
						t.binTail = t.binTail[:0]
						t.inCommand = false
						t.binaryCapture = false
						t.store.End(status)
					}
				}
			case c == 0x07:
				// A bell: Terminal answers it with a ripple from the cursor, so it must
				// not reach the line the lens reads.
				if !t.alt {
					t.ansi = t.ansi[:len(t.ansi)-1]
				}
				t.bells.Add(1)
			case c == 0x1b:
				t.state = stEsc
				t.escStart = len(t.ansi) - 1
				t.escActive = true
			case !t.inCommand:
				// Between the marks the screen shows the prompt and the typed line;
				// none of that is the command's output.
			case t.alt:
				// Alternate-screen painting belongs to the live terminal.
			case t.screen().drawingFixedRow:
				switch {
				case c == '\r':
					t.fixedLine = t.fixedLine[:0]
				case c == '\n':
					t.flushFixedLine()
				case c >= 0x20 && c != 0x7f && len(t.fixedLine) < 80:
					// The percentage is in the label; the bar can span the terminal.
					t.fixedLine = append(t.fixedLine, c)
				}
			case c == '\n':
				t.beginContent()
				t.screen().newline(&t.rowsOut)
				t.drain()
			case c == '\r':
				t.screen().cr()
			case c == '\b':
				t.beginContent()
				t.screen().back()
			case c == '\t':
				t.beginContent()
				t.screen().tab()
			default:
				t.beginContent()
				if c < 0x80 {
					t.screen().put(rune(c), 1)
					continue
				}
				// Decode the rune so a wide (CJK/emoji) cell counts as two.
				r, size := utf8.DecodeRune(b[i:])
				if r == utf8.RuneError && size == 1 {
					if !utf8.FullRune(b[i:]) {
						// The read ended inside a multi-byte rune: keep its
						// bytes for the next read instead of writing a
						// replacement cell for each of them.
						t.utf8Carry = append(t.utf8Carry[:0], b[i:]...)
						// The current byte was kept by the styled line above;
						// the tail has not been reached yet.
						if !t.alt && !t.binaryCapture {
							t.ansi = append(t.ansi, b[i+1:]...)
						}
						// The rest of this read is the fragment; skipping to
						// its end keeps the loop from decoding its tail as a
						// standalone byte.
						i = len(b)
						break
					}
				}
				t.screen().put(r, parse.RuneWidth(r))
				i += size - 1
			}
		case stEsc:
			switch c {
			case '7', '8':
				if t.inCommand && !t.alt {
					if c == '7' {
						t.screen().saveCursor()
					} else {
						t.flushFixedLine()
						t.rewindTo(t.screen().savedR)
						t.screen().restoreCursor()
					}
				}
				t.state = stGround
			case '[':
				t.state = stCSI
			case ']':
				t.osc = t.osc[:0]
				t.state = stOSC
			case '_', 'P', '^', 'X':
				// APC, DCS and the PM/SOS strings carry no command output. The
				// whole sequence, payload included, is taken back out of the
				// styled line; the graphics parser reads the stream separately.
				t.state = stString
			default:
				t.state = stGround // two byte escape, ignored
			}
		case stString:
			switch c {
			case 0x07:
				t.endString()
			case 0x1b:
				t.state = stStringEsc
			}
		case stStringEsc:
			if c == '\\' {
				t.endString()
			} else {
				t.state = stString
			}
		case stCSI:
			if c >= 0x40 && c <= 0x7e {
				t.applyCSI(c)
				t.csi = t.csi[:0]
				t.state = stGround // final byte
			} else {
				t.csi = append(t.csi, c)
			}
		case stOSC:
			switch c {
			case 0x07:
				t.dispatchOSC()
				t.state = stGround
			case 0x1b:
				t.state = stOSCEsc
			default:
				t.osc = append(t.osc, c)
			}
		case stOSCEsc:
			if c == '\\' {
				t.dispatchOSC()
				t.state = stGround
			} else {
				t.osc = append(t.osc, 0x1b, c)
				t.state = stOSC
			}
		}
	}
	// Flush after the chunk as well: the output may share the chunk with the
	// OSC that ends the command, and the store must see the bytes first.
	if t.binaryCapture {
		t.flushBinarySafe()
	} else {
		t.flushRaw()
	}
	if !filtering {
		// Returning the original slice also passes the bytes a pending rune
		// consumed at the top of this call through to the terminal.
		return whole
	}
	if keepFrom < len(b) {
		filtered = append(filtered, b[keepFrom:]...)
	}
	return filtered
}

// flushBinarySafe hands captured binary bytes to the store while holding back
// any trailing escape sequence inside the last binTerminatorScanBytes bytes so
// an OSC 133;D split across two reads is never fed into the lens payload and
// can be stripped cleanly when its terminator arrives.
func (t *Tap) flushBinarySafe() {
	if len(t.binBuf) == 0 {
		return
	}
	scanStart := len(t.binBuf) - binTerminatorScanBytes
	if scanStart < 0 {
		scanStart = 0
	}
	flushEnd := len(t.binBuf)
	if idx := bytes.IndexByte(t.binBuf[scanStart:], 0x1b); idx >= 0 {
		flushEnd = scanStart + idx
	}
	if flushEnd > 0 {
		t.store.AppendBytes(t.binBuf[:flushEnd])
		remaining := len(t.binBuf) - flushEnd
		copy(t.binBuf, t.binBuf[flushEnd:])
		t.binBuf = t.binBuf[:remaining]
	}
}

// flushBinaryAll hands every remaining captured binary byte to the store.
func (t *Tap) flushBinaryAll() {
	if len(t.binBuf) > 0 {
		t.store.AppendBytes(t.binBuf)
		t.binBuf = t.binBuf[:0]
	}
}

// flushRaw hands the output seen so far to the running block. It runs before
// every OSC is dispatched, so a command's last output is never lost when it
// arrives in the same read as the mark that ends the command.
func (t *Tap) flushRaw() {
	t.flushBinaryAll()
	t.drain()
}

// Flush ends a line the program left open (no trailing newline).
func (t *Tap) Flush() { t.flushLine() }

// endString closes an APC/DCS/PM/SOS payload. Every byte of it, including the
// introducer and the terminator, is cut back out of the styled line: the
// picture a program printed is read by the graphics parser, and the block's
// text must not show its base64 or Sixel payload.
func (t *Tap) endString() {
	if t.escActive && t.escStart >= 0 && t.escStart <= len(t.ansi) {
		t.ansi = t.ansi[:t.escStart]
	}
	t.escActive = false
	t.state = stGround
}

func (t *Tap) flushLine() {
	t.beginContent()
	t.flushFixedLine()
	t.screen().flush(&t.rowsOut)
	t.drain()
}

func (t *Tap) flushFixedLine() {
	if len(t.fixedLine) > 0 {
		t.store.FixedLine(string(t.fixedLine))
		t.fixedLine = t.fixedLine[:0]
	}
}

// dispatchOSC handles one complete OSC payload (without ESC ] and terminator).
func (t *Tap) dispatchOSC() {
	t.beginContent()
	t.flushRaw() // the output before the mark belongs to the command it ends
	payload := string(t.osc)
	if payload == "" {
		return
	}
	code, rest, _ := strings.Cut(payload, ";")
	// 133/7/9/7501 are the integration's marks, not the program's output: take
	// them back out of the styled line (the program's colours stay). OSC 1337
	// is an extension namespace: only NatcattyExec is ours; iTerm2 File images
	// must remain available to the graphics parser and block stream.
	switch code {
	case "133", "7", "9", "7501":
		if t.escActive && t.escStart >= 0 && t.escStart <= len(t.ansi) {
			t.ansi = t.ansi[:t.escStart]
		}
	}
	t.escActive = false
	switch code {
	case "1337":
		// A child shell that installed the Natcatty hook announces the same
		// handshake as the parent. The Lens store has one active block, so
		// retire the parent shell-launch command at the child prompt before
		// accepting the child's first OSC 133;C. This keeps the child output
		// in its own block without guessing from prompt text. The Session
		// capture tap has its own nested-shell state; this is only the UI Lens
		// boundary.
		if shell, ok := parseNetcattyHook(rest); ok && t.store.HasRunning() {
			t.flushLine()
			t.store.End(0)
			t.inCommand = false
			t.binaryCapture = false
			t.binTail = t.binTail[:0]
			t.rowsModel = nil
			t.rowsOut = t.rowsOut[:0]
			t.line = t.line[:0]
			t.ansi = t.ansi[:0]
			t.col = 0
			t.alt = false
			t.tookOver.Store(false)
			_ = shell
		}
		if cwd, typed, ok := parseNetcattyExec(rest); ok {
			if t.escActive && t.escStart >= 0 && t.escStart <= len(t.ansi) {
				t.ansi = t.ansi[:t.escStart]
			}
			t.pendingCwd = cwd
			t.pendingTyped = typed
		}
	case "133":
		sub, args, _ := strings.Cut(rest, ";")
		switch sub {
		case "B":
			t.atPrompt = !t.inCommand && !t.alt
		case "C":
			t.atPrompt = false
			// Every C the stream delivers gets one mark, even when it starts no
			// block: the terminal flow records one prompt-row capture per C
			// from its own mirror, and the two queues are paired in order.
			markID := -1
			defer func() { t.recordMark(markID) }()
			// Nushell emits its own bare OSC 133;C right after the hook's
			// 133;C (the hook's carries no line either, so it started the block
			// from NetcattyExec). Starting a second, empty command there would
			// throw away the output the block is about to receive, so a bare C
			// while a command is already running is that command's mark again.
			if t.inCommand && strings.TrimSpace(args) == "" && t.pendingTyped == "" {
				return
			}
			t.inCommand = true
			t.alt = false
			// A new command starts on the screen the shell left behind; its
			// first clear is what asks the Pane to show the whole screen.
			t.tookOver.Store(false)
			// A fresh scratch screen; the prompt and the echoed command are not output.
			cols := t.Cols()
			if cols <= 0 {
				cols = 200
			}
			t.rowsModel = newRowsH(cols, captureRows)
			t.rowsOut = t.rowsOut[:0]
			t.fixedLine = t.fixedLine[:0]
			t.line = t.line[:0]
			t.ansi = t.ansi[:0]
			t.col = 0
			typed, line := parseCommandLine(args)
			if typed == "" && t.pendingTyped != "" {
				typed = t.pendingTyped
				line = typed
			}
			if strings.TrimSpace(line) == "" {
				line = typed // a present but blank expansion falls back to the typed line
			}
			if strings.TrimSpace(line) == "" && strings.TrimSpace(typed) == "" {
				// Enter on an empty prompt: no command ran, so there is no block.
				// Terminal does the same — "Enter on an empty prompt moves the bar and
				// the cursor to the next prompt at once" (changelog 884).
				t.inCommand = false
				t.tookOver.Store(false)
				t.line = t.line[:0]
				t.ansi = t.ansi[:0]
				t.col = 0
				return
			}
			cwd := t.cwd
			if t.pendingCwd != "" {
				cwd = t.pendingCwd
			}
			markID = t.store.Begin(model.Cmd{Line: line, Typed: typed, Cwd: cwd})
			t.store.SetCaptureCols(markID, t.screen().cols)
			t.binaryCapture = t.store.BinaryRunning()
			t.binTail = t.binTail[:0]
			t.pendingTyped = ""
			t.pendingCwd = ""
		case "D":
			status := 0
			if n, err := strconv.Atoi(strings.TrimSuffix(args, ";")); err == nil {
				status = n
			}
			t.flushLine()
			t.inCommand = false
			t.tookOver.Store(false)
			t.binaryCapture = false
			t.binTail = t.binTail[:0]
			t.store.End(status)
		}
	case "7":
		if u := decode(rest); u != "" {
			if parsed, err := url.Parse(u); err == nil && parsed.Path != "" {
				p := parsed.Path
				if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
					p = p[1:] // file://host/C:/work → C:/work
				}
				t.cwd = p
			} else {
				t.cwd = strings.TrimPrefix(u, "file://")
			}
		}
	case "9":
		sub, args, _ := strings.Cut(rest, ";")
		if sub == "4" {
			f := strings.Split(args, ";")
			if len(f) >= 2 {
				if n, err := strconv.Atoi(f[len(f)-1]); err == nil {
					t.Progress = float64(n) / 100
					t.HasProg = f[0] != "0"
				}
			}
		}
	case "7501":
		t.Status = strings.Trim(rest, ";")
	}
	t.store.OSC(code, strings.Split(rest, ";"))
}

// binTerminatorScanBytes bounds how far back matchBinaryTerminator looks in
// the captured payload. It covers "\x1b]133;D;NNNNN;aid=...\x1b\\" with ample
// room without making the scan cost grow with the payload.
const binTerminatorScanBytes = 64

// matchBinaryTerminator reports whether the captured payload ends with the
// shell integration's end-of-command mark, OSC 133;D. The regular escape
// machine cannot be trusted inside binary capture, so this scans the tail of
// the payload for the exact byte sequence: ESC ] 133 ; D, an optional ;status
// of ASCII digits, optional ;key=val printable parameters, then BEL or ESC \.
// It returns the parsed exit status (zero when the mark carries none), the byte
// length of the matched mark, and whether the terminator is complete.
func matchBinaryTerminator(buf []byte) (status, termLen int, done bool) {
	start := len(buf) - binTerminatorScanBytes
	if start < 0 {
		start = 0
	}
	tail := buf[start:]
	// Find the last "\x1b]133;D" in the tail; everything after it must be the
	// optional status, optional parameters, and the terminator.
	idx := -1
	for i := len(tail) - len("\x1b]133;D"); i >= 0; i-- {
		if tail[i] == 0x1b && string(tail[i:i+len("\x1b]133;D")]) == "\x1b]133;D" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, 0, false
	}
	rest := tail[idx+len("\x1b]133;D"):]
	// Optional ";digits".
	if len(rest) > 0 && rest[0] == ';' {
		j := 1
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			status = status*10 + int(rest[j]-'0')
			j++
		}
		// Allow ";aid=..." (no numeric status) or ";0;aid=..." (status + params)
		// or ";0;" (trailing semicolon), as long as every parameter byte is
		// printable ASCII (0x20..0x7e) so binary noise cannot masquerade as params.
		if j == 1 && (len(rest) <= 1 || rest[1] == 0x07 || rest[1] == 0x1b) {
			return 0, 0, false // bare ";" with neither digits nor params
		}
		rest = rest[j:]
		if len(rest) > 0 && rest[0] == ';' {
			k := 1
			for k < len(rest) && rest[k] >= 0x20 && rest[k] <= 0x7e {
				k++
			}
			rest = rest[k:]
		} else if j == 1 {
			// Started with ";" followed by non-digit printable param (e.g. ";aid=1").
			k := 0
			for k < len(rest) && rest[k] >= 0x20 && rest[k] <= 0x7e {
				k++
			}
			rest = rest[k:]
		}
	}
	// The terminator proper: BEL, or ESC \. Either way, rest must be exactly
	// the terminator.
	switch {
	case len(rest) == 1 && rest[0] == 0x07:
		return status, len(tail) - idx, true
	case len(rest) == 2 && rest[0] == 0x1b && rest[1] == '\\':
		return status, len(tail) - idx, true
	}
	return 0, 0, false
}

func decode(s string) string {
	if s == "" {
		return ""
	}
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// parseCommandLine reads the command line a start-of-command mark carries. It
// returns the line as the user typed it and the line with aliases expanded (the
// same when there is none).
//
// The form is the terminal-agnostic one kitty's shell integration uses, so a
// shell script written for any terminal speaks it:
//
//	cmdline=<word>                          bash, and zsh with no alias match
//	cmdline=<word>;cmdline_expanded=<word>  zsh, when an alias expanded
//	cmdline_url=<pct-encoded>               fish, PowerShell, nushell, xonsh
//
// Older sessions of this terminal sent the line separately, in
// OSC 1337;NetcattyExec, and left the mark bare; a mark that carries neither
// key falls back to that layout, where the two fields are base64 text.
func parseCommandLine(args string) (typed, line string) {
	if strings.TrimSpace(args) == "" {
		return "", ""
	}
	var quoted, quotedExpanded string
	var haveQuoted, haveURL bool
	for _, field := range splitMarkFields(args) {
		// Only the mark's own keys count. A bare base64 word can contain '=' —
		// the padding — and must not be read as a key.
		var key string
		switch {
		case strings.HasPrefix(field, "cmdline_url="):
			key = "cmdline_url"
		case strings.HasPrefix(field, "cmdline_expanded="):
			key = "cmdline_expanded"
		case strings.HasPrefix(field, "cmdline="):
			key = "cmdline"
		default:
			continue
		}
		value := field[len(key)+1:]
		switch key {
		case "cmdline":
			quoted, haveQuoted = value, true
		case "cmdline_expanded":
			quotedExpanded = value
		case "cmdline_url":
			if u, err := url.QueryUnescape(value); err == nil {
				typed, line = u, u
				haveURL = true
			}
		}
	}
	if haveURL {
		if strings.TrimSpace(quotedExpanded) != "" {
			if e, err := url.QueryUnescape(quotedExpanded); err == nil {
				line = e
			}
		}
		if strings.TrimSpace(quoted) != "" {
			if t := unquoteShellWord(quoted); strings.TrimSpace(t) != "" {
				typed = t
			}
		}
		return typed, line
	}
	if haveQuoted {
		typed = unquoteShellWord(quoted)
		line = typed
		if strings.TrimSpace(quotedExpanded) != "" {
			if e := unquoteShellWord(quotedExpanded); strings.TrimSpace(e) != "" {
				line = e
			}
		}
		return typed, line
	}
	// No keys: the two-field layout of the earlier mark, where each field is
	// percent-encoded (the same encoding the mark has always used for these).
	parts := strings.SplitN(args, ";", 2)
	typed = decode(parts[0])
	line = typed
	if len(parts) > 1 && parts[1] != "" {
		line = decode(parts[1])
	}
	return typed, line
}

// splitMarkFields splits a mark's parameters on ';', keeping a ';' that belongs
// to a quoted word: a command line like `sh -c 'a; b'` arrives shell-quoted, so
// the quoted regions are skipped over.
func splitMarkFields(args string) []string {
	var fields []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(args); i++ {
		c := args[i]
		switch {
		case quote != 0:
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(args) {
				i++
				cur.WriteByte(args[i])
				continue
			}
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			cur.WriteByte(c)
		case c == '\\' && i+1 < len(args):
			i++
			cur.WriteByte(args[i])
		case c == ';':
			fields = append(fields, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	fields = append(fields, cur.String())
	return fields
}

// unquoteShellWord undoes the shell quoting a reported command line carries. zsh
// reports it with its `%q` form (backslash-escaped words), bash and the others
// with single quotes, and PowerShell and fish send a percent-encoded line
// instead (handled before this). A word with no quoting is returned as is.
func unquoteShellWord(word string) string {
	word = strings.TrimSpace(word)
	if word == "" {
		return ""
	}
	if len(word) >= 2 {
		if (word[0] == '\'' && word[len(word)-1] == '\'') ||
			(word[0] == '"' && word[len(word)-1] == '"') {
			inner := word[1 : len(word)-1]
			if word[0] == '\'' {
				return inner
			}
			// Double quotes keep only these escapes; any other backslash is
			// literal, as the shell reads it.
			var b strings.Builder
			for i := 0; i < len(inner); i++ {
				if inner[i] == '\\' && i+1 < len(inner) {
					switch inner[i+1] {
					case '"', '\\', '$', '`':
						b.WriteByte(inner[i+1])
						i++
						continue
					}
				}
				b.WriteByte(inner[i])
			}
			return b.String()
		}
	}
	// %q form: spaces and specials are backslash-escaped. A backslash before a
	// character only ever escapes that character, so dropping it is exact.
	var b strings.Builder
	for i := 0; i < len(word); i++ {
		if word[i] == '\\' && i+1 < len(word) {
			i++
			b.WriteByte(word[i])
			continue
		}
		b.WriteByte(word[i])
	}
	return b.String()
}

// parseNetcattyExec reads the hook's private command marker: the working
// directory and the line as typed, both base64url. The shell the marker names
// is validated but not returned: the prompt row is the shell's own drawing,
// captured from the screen, so its name is not needed to style anything.
func parseNetcattyExec(rest string) (cwd, command string, ok bool) {
	const prefix = "NetcattyExec;"
	if !strings.HasPrefix(rest, prefix) {
		return "", "", false
	}
	fields := strings.Split(rest[len(prefix):], ";")
	if len(fields) != 3 || !validHookShell(fields[0]) {
		return "", "", false
	}
	cwdBytes, err := decodeBase64URL(fields[1])
	if err != nil || !utf8.Valid(cwdBytes) {
		return "", "", false
	}
	commandBytes, err := decodeBase64URL(fields[2])
	if err != nil || len(commandBytes) == 0 || !utf8.Valid(commandBytes) {
		return "", "", false
	}
	return string(cwdBytes), string(commandBytes), true
}

func parseNetcattyHook(rest string) (string, bool) {
	const prefix = "NetcattyHook;"
	if !strings.HasPrefix(rest, prefix) {
		return "", false
	}
	shell := rest[len(prefix):]
	if !validHookShell(shell) {
		return "", false
	}
	return shell, true
}

func decodeBase64URL(value string) ([]byte, error) {
	if decoded, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	return base64.URLEncoding.DecodeString(value)
}

func validHookShell(shell string) bool {
	if shell == "" || len(shell) > 32 {
		return false
	}
	for i := 0; i < len(shell); i++ {
		c := shell[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}
