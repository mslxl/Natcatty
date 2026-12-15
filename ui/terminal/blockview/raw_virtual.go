package blockview

import (
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens/parse"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/seltext"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// CellWidth is one cell of the terminal grid across, in DIPs, which appview
// sets beside CellRowHeight. Raw output virtualization converts a body's
// width into columns with it; zero leaves long outputs on the unvirtualized
// path.
var CellWidth float32

const (
	// rawVirtualMargin is how many rows beyond the viewport a virtualized body
	// builds, so a small scroll does not show a blank spacer for a frame.
	rawVirtualMargin = 24
	// rawFallbackRows is the window built at each end of a virtualized body
	// when it has no placed box or viewport yet.
	rawFallbackRows = 80
	// rawInnerMaxHeight bounds the inner scroll of a virtualized body that
	// falls back to one; a viewport's height may narrow it.
	rawInnerMaxHeight = float32(480)
)

// rawInnerScrollAbove is the row count past which an expanded block gets a
// bounded inner scroll instead of growing the page. A variable so tests can
// exercise the fallback without building hundreds of thousands of rows.
var rawInnerScrollAbove = 200_000

// rawLayout is the per-row geometry of one long output at a body width: how
// many visual lines each logical row wraps to, and the height before it.
type rawLayout struct {
	cols   int
	rowH   float32
	lines  []uint16  // visual line count of each logical row
	prefix []float32 // prefix[i] is row i's top; len(lines)+1 entries
	dirty  bool
}

var (
	rawLayoutsMu sync.Mutex
	rawLayouts   = map[string]*rawLayout{}
)

// rawLayoutFor returns the layout of lines at cols and rowH, computing it the
// first time. Row counts start as an estimate from the cell width and are
// corrected by rawLayout.record as rows are measured while drawn.
func rawLayoutFor(cacheKey string, lines []string, cols int, rowH float32, fontSig string) *rawLayout {
	if cols < 1 {
		cols = 1
	}
	key := cacheKey + ":" + strconv.Itoa(cols) + ":" + fontSig
	rawLayoutsMu.Lock()
	defer rawLayoutsMu.Unlock()
	if l, ok := rawLayouts[key]; ok && len(l.lines) == len(lines) {
		if l.dirty || l.rowH != rowH || len(l.prefix) != len(lines)+1 {
			l.rowH = rowH
			l.rebuildPrefix()
		}
		return l
	}
	if len(rawLayouts) > 512 {
		rawLayouts = map[string]*rawLayout{}
	}
	l := &rawLayout{cols: cols, rowH: rowH, lines: make([]uint16, len(lines))}
	for i, ln := range lines {
		n := estimateWrappedLines(strings.TrimRight(ln, " "), cols)
		if n > 0xFFFF {
			n = 0xFFFF
		}
		l.lines[i] = uint16(n)
	}
	l.rebuildPrefix()
	rawLayouts[key] = l
	return l
}

// rebuildPrefix fills prefix from lines at rowH. The caller holds rawLayoutsMu
// or has exclusive access.
func (l *rawLayout) rebuildPrefix() {
	n := len(l.lines)
	if cap(l.prefix) < n+1 {
		l.prefix = make([]float32, n+1)
	}
	l.prefix = l.prefix[:n+1]
	var y float32
	l.prefix[0] = 0
	for i, lines := range l.lines {
		y += float32(lines) * l.rowH
		l.prefix[i+1] = y
	}
	l.dirty = false
}

// record corrects row index's visual line count from a drawn row's height.
func (l *rawLayout) record(index int, height float32) {
	if l == nil || l.rowH <= 0 || index < 0 || index >= len(l.lines) {
		return
	}
	n := int(math.Round(float64(height / l.rowH)))
	if n < 1 {
		n = 1
	}
	if n > 0xFFFF {
		n = 0xFFFF
	}
	rawLayoutsMu.Lock()
	if l.lines[index] != uint16(n) {
		l.lines[index] = uint16(n)
		l.dirty = true
	}
	rawLayoutsMu.Unlock()
}

// rowAtY returns the first row whose bottom lies below y, or len(lines) past
// the end.
func (l *rawLayout) rowAtY(y float32) int {
	lo, hi := 0, len(l.lines)
	for lo < hi {
		mid := (lo + hi) / 2
		if l.prefix[mid+1] <= y {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// window returns the half-open row range [lo, hi) intersecting the vertical
// band [top, bottom), widened by margin rows on each side.
func (l *rawLayout) window(top, bottom float32, margin int) (int, int) {
	n := len(l.lines)
	if n == 0 || bottom <= 0 || top >= l.prefix[n] {
		return 0, 0
	}
	lo := l.rowAtY(top)
	hi := l.rowAtY(bottom)
	if hi < n {
		hi++
	}
	lo = max(0, lo-margin)
	hi = min(n, hi+margin)
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

// estimateWrappedLines estimates how many visual lines RichText will wrap s
// into at cols cells, using terminal cell widths and word breaks. It is
// corrected by measurement when the row is drawn.
func estimateWrappedLines(s string, cols int) int {
	if cols < 1 || s == "" {
		return 1
	}
	if n := estimateASCILLines(s, cols); n > 0 {
		return n
	}
	return estimateRuneLines(s, cols)
}

// estimateASCILLines is estimateWrappedLines for plain ASCII, which is the
// common terminal output and stays a byte loop; it returns -1 when s holds a
// byte outside that range.
func estimateASCILLines(s string, cols int) int {
	if len(s) <= cols {
		for i := 0; i < len(s); i++ {
			if s[i] < 0x20 || s[i] > 0x7e {
				return -1
			}
		}
		return 1
	}
	lines := 1
	line := 0
	pending := 0
	canBreak := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			return -1
		}
		w := 1
		if c == '\t' {
			w = 4
		}
		if line+w > cols && line > 0 {
			lines++
			if canBreak {
				line = pending
			} else {
				line = 0
			}
			canBreak = false
			pending = line
		}
		line += w
		pending += w
		if c == ' ' || c == '\t' {
			canBreak = true
			pending = 0
		}
	}
	return lines
}

// estimateRuneLines is estimateWrappedLines for text with wide, combining or
// control runes.
func estimateRuneLines(s string, cols int) int {
	lines := 1
	line := 0    // cells used on the current line
	pending := 0 // cells since the last break opportunity
	canBreak := false
	for _, r := range s {
		cw := rawRuneCells(r)
		if cw <= 0 {
			continue
		}
		if line+cw > cols && line > 0 {
			lines++
			if canBreak {
				line = pending
			} else {
				line = 0
			}
			canBreak = false
			pending = line
			// A single word longer than a line keeps breaking where it must.
			for line+cw > cols && line > 0 {
				lines++
				line -= cols
				pending = line
			}
		}
		line += cw
		pending += cw
		if r == ' ' || r == '\t' || cw >= 2 {
			canBreak = true
			pending = 0
		}
	}
	return lines
}

func rawRuneCells(r rune) int {
	if r == '\t' {
		// RichText lays a tab out as spaces to the next tab stop; four cells
		// is the common width and the estimate is corrected when measured.
		return 4
	}
	w := parse.RuneWidth(r)
	if w < 0 {
		return 0
	}
	return w
}

// LineRange is a half-open range of a block's canonical output lines, as the
// raw/cell body registers them with the transcript selection.
type LineRange struct {
	First int
	Count int
}

// OutputRanges returns the canonical line ranges a raw or cell body draws:
// one range for the whole output, or two for the head and tail it draws while
// a long output is folded. Toggle rows are not transcript rows and are left
// out. lines yields the block's canonical lines.
func OutputRanges(store *model.Store, b *model.Block) []LineRange {
	lines := rawLines(store, b)
	total := len(lines)
	if total == 0 {
		return nil
	}
	base := b.EvictedLines
	if total > rawFoldAbove && !rawFoldGet(rawKey(store, b)) {
		return []LineRange{{First: base, Count: rawFoldHead}, {First: base + total - rawFoldTail, Count: rawFoldTail}}
	}
	return []LineRange{{First: base, Count: total}}
}

// EstimateBodyHeight estimates the height of a raw/cell body column at the
// given body width and viewport height, without building rows. It matches the
// layout the body draws (fold, visible-row virtualization, inner scroll), so a
// block out of view keeps its place in the flow. viewportH narrows the inner
// scroll fallback as the drawn block does.
func EstimateBodyHeight(c *ui.Context, store *model.Store, b *model.Block, width, viewportH float32) float32 {
	lines := rawLines(store, b)
	total := len(lines)
	if total == 0 {
		return 0
	}
	rf := rawFontFor(c)
	cols := 0
	if CellWidth > 0 && width > 0 {
		cols = int(width / CellWidth)
	}
	if cols < 1 {
		cols = 80
	}
	lay := rawLayoutFor(rawKey(store, b), lines, cols, CellRowHeight, rf.sig)
	expanded := rawFoldGet(rawKey(store, b))
	if total > rawFoldAbove && !expanded {
		return lay.prefix[rawFoldHead] + rawToggleEstimate + (lay.prefix[total] - lay.prefix[total-rawFoldTail])
	}
	if expanded && total > rawInnerScrollAbove {
		return rawInnerHeight(viewportH)
	}
	return lay.prefix[total]
}

// rawToggleEstimate approximates the fold toggle row's height for unbuilt
// blocks; a built folded block is measured exactly.
const rawToggleEstimate = float32(18)

// rawInnerHeight is the maximum height of the bounded inner scroll fallback
// for a viewport of height viewportH.
func rawInnerHeight(viewportH float32) float32 {
	maxH := rawInnerMaxHeight
	if viewportH > 0 {
		if h := viewportH * 0.6; h < maxH {
			if h < 160 {
				h = 160
			}
			maxH = h
		}
	}
	return maxH
}

// DropCaches releases the per-block layout, fold and inner-scroll state of one
// store run, as a Clear resets the pane's history.
func DropCaches(storeUID uint64) {
	prefix := strconv.FormatUint(storeUID, 10) + ":"
	rawLayoutsMu.Lock()
	for k := range rawLayouts {
		if strings.HasPrefix(k, prefix) {
			delete(rawLayouts, k)
		}
	}
	rawLayoutsMu.Unlock()
	rawFoldMu.Lock()
	for k := range rawExpanded {
		if strings.HasPrefix(k, prefix) {
			delete(rawExpanded, k)
		}
	}
	rawFoldMu.Unlock()
	rawInnerMu.Lock()
	for k := range rawInnerScrolls {
		if strings.HasPrefix(k, prefix) {
			delete(rawInnerScrolls, k)
		}
	}
	rawInnerMu.Unlock()
}

// rawInnerScrolls keeps the scroll position of each block that uses the
// bounded inner scroll fallback.
var (
	rawInnerMu      sync.Mutex
	rawInnerScrolls = map[string]*ui.ScrollState{}
)

func rawInnerScrollFor(key string) *ui.ScrollState {
	rawInnerMu.Lock()
	defer rawInnerMu.Unlock()
	if st, ok := rawInnerScrolls[key]; ok {
		return st
	}
	if len(rawInnerScrolls) > 64 {
		rawInnerScrolls = map[string]*ui.ScrollState{}
	}
	st := &ui.ScrollState{}
	rawInnerScrolls[key] = st
	return st
}

// rawRowFont is the text style the rows of one body draw in.
type rawRowFont struct {
	font     ui.Font
	family   string
	size     float32
	features string
	dir      ui.Direction
	sig      string
}

func rawFontFor(c *ui.Context) rawRowFont {
	family, size, features := terminalTextFont(c)
	return rawRowFont{
		font:     ui.Font{Family: family, Size: size, Features: features},
		family:   family,
		size:     size,
		features: features,
		dir:      c.Direction(),
		sig:      family + ":" + strconv.FormatFloat(float64(size), 'f', 1, 32) + ":" + features,
	}
}

// outputVirtualBody draws a finished raw/cell output, building only the rows
// that intersect the viewport (plus a margin). Rows that are not built are
// represented by spacers of their estimated height, so the block still reports
// its full height to the page's scroll.
func outputVirtualBody(c *ui.Context, store *model.Store, b *model.Block, lines []string, viewport, box ui.Rect, selection *Selection) {
	total := len(lines)
	rf := rawFontFor(c)
	width := box.W
	if width <= 0 {
		width = viewport.W
	}
	cols := 0
	if CellWidth > 0 && width > 0 {
		cols = int(width / CellWidth)
	}
	if cols < 1 {
		cols = 80
	}
	rowH := CellRowHeight
	lay := rawLayoutFor(rawKey(store, b), lines, cols, rowH, rf.sig)

	tr := transcriptOf(selection)
	if tr != nil {
		base := b.EvictedLines
		tr.AddVirtualRange(transcript.Output, b.ID, base, total, false, func(i int) string {
			if i < base || i >= base+total {
				return ""
			}
			return strings.TrimRight(lines[i-base], " ")
		})
	}

	if total > rawInnerScrollAbove {
		outputVirtualInner(c, store, b, lines, viewport, box, lay, rf, selection, tr)
		return
	}

	var intervals [][2]int
	if box.W > 0 && box.H > 0 && viewport.W > 0 && viewport.H > 0 {
		top := viewport.Y - box.Y
		bottom := top + viewport.H
		lo, hi := lay.window(top, bottom, rawVirtualMargin)
		if lo < hi {
			intervals = [][2]int{{lo, hi}}
		}
	} else {
		// No placed box or viewport yet: build a window at each end, so a
		// block that appears at the tail of the flow shows its newest rows.
		n := rawFallbackRows
		if viewport.H > 0 && rowH > 0 {
			n = int(viewport.H/rowH) + rawVirtualMargin
		}
		n = min(total, max(n, 1))
		intervals = append(intervals, [2]int{0, n})
		if tail := max(n, total-n); tail < total {
			intervals = append(intervals, [2]int{tail, total})
		}
	}
	originX, originY := box.X, box.Y
	renderVirtualIntervals(c, store, b, lines, intervals, lay, rf, selection, tr, originX, originY, width)
}

// renderVirtualIntervals draws the rows of the intervals and a spacer for
// every gap, in document order. originX and originY are the window point of
// row 0's top-left.
func renderVirtualIntervals(c *ui.Context, store *model.Store, b *model.Block, lines []string, intervals [][2]int, lay *rawLayout, rf rawRowFont, selection *Selection, tr *transcript.Selection, originX, originY, width float32) {
	total := len(lines)
	prev := 0
	for _, iv := range intervals {
		lo, hi := iv[0], iv[1]
		if lo < prev {
			lo = prev
		}
		if hi > total {
			hi = total
		}
		if lo >= hi {
			continue
		}
		if lo > prev {
			ui.Box(c).Height(lay.prefix[lo] - lay.prefix[prev]).FillWidth()
		}
		for i := lo; i < hi; i++ {
			outputVirtualRow(c, b, lines, i, lay, rf, selection, tr, ui.Rect{
				X: originX,
				Y: originY + lay.prefix[i],
				W: width,
				H: lay.prefix[i+1] - lay.prefix[i],
			})
		}
		prev = hi
	}
	if prev < total {
		ui.Box(c).Height(lay.prefix[total] - lay.prefix[prev]).FillWidth()
	}
}

// outputVirtualInner draws the bounded inner scroll fallback: the block holds
// a maximum height with its own scrollbar and virtualizes against that
// scroll's offset.
func outputVirtualInner(c *ui.Context, store *model.Store, b *model.Block, lines []string, viewport, box ui.Rect, lay *rawLayout, rf rawRowFont, selection *Selection, tr *transcript.Selection) {
	total := len(lines)
	st := rawInnerScrollFor(rawKey(store, b))
	maxH := rawInnerHeight(viewport.H)
	scroll := ui.Scroll(c).Height(maxH).FillWidth().TrackScroll(st)
	sbox := scroll.LayoutBounds()
	sx, sy := scroll.LocalToWindow(0, 0)
	if sbox.W <= 0 || sbox.H <= 0 {
		sbox = ui.Rect{}
	} else {
		sbox.X, sbox.Y = sx, sy
	}
	width := box.W
	if width <= 0 {
		width = viewport.W
	}
	if width <= 0 {
		width = sbox.W
	}
	scroll.Children(func() {
		top := st.Y
		bottom := top + maxH
		lo, hi := lay.window(top, bottom, rawVirtualMargin)
		if lo >= hi {
			if total > 0 {
				ui.Box(c).Height(lay.prefix[total]).FillWidth()
			}
			return
		}
		renderVirtualIntervals(c, store, b, lines, [][2]int{{lo, hi}}, lay, rf, selection, tr, sbox.X, sbox.Y-st.Y, width)
	})
}

// outputVirtualRow draws one logical row of a virtualized body and registers
// it with the transcript selection at its estimated rect; the element refines
// the rect when it paints.
func outputVirtualRow(c *ui.Context, b *model.Block, lines []string, idx int, lay *rawLayout, rf rawRowFont, selection *Selection, tr *transcript.Selection, rect ui.Rect) {
	line := lines[idx]
	txt := " "
	if line != "" {
		txt = line
	}
	key := transcript.Key{Kind: transcript.Output, Owner: b.ID, Index: b.EvictedLines + idx}
	m := seltext.Plain(strings.TrimRight(line, " "))
	spans := []ui.Span{{Text: txt}}
	if tr != nil {
		if from, to, ok := tr.NativeRange(key); ok {
			spans = seltext.Paint(spans, from, to+1, selection.Color)
		} else if len(m.Runes) == 0 {
			if _, _, ok := tr.Cover(key); ok {
				spans = seltext.Paint(spans, 0, 1, selection.Color)
			}
		}
	}
	e := ui.RichText(c, spans...).Font(rf.family).FontSize(rf.size)
	if CellRowHeight > 0 {
		e = e.FixedLineHeight(CellRowHeight)
	}
	if tr != nil {
		tr.AddNativeRect(key, transcript.NativeText{Model: m, Spans: spans, Font: rf.font, Dir: rf.dir}, rect)
		e.Draw(func(_ *ui.Painter, r ui.Rect) {
			tr.SetNativeRect(key, r)
			lay.record(idx, r.H)
		})
	} else {
		e.Draw(func(_ *ui.Painter, r ui.Rect) { lay.record(idx, r.H) })
	}
}

// bodyBox is the body column's box in window coordinates from the committed
// frame, or the zero rect before it has been laid out.
func bodyBox(e ui.Element) ui.Rect {
	b := e.LayoutBounds()
	if b.W <= 0 || b.H <= 0 {
		return ui.Rect{}
	}
	x, y := e.LocalToWindow(0, 0)
	return ui.Rect{X: x, Y: y, W: b.W, H: b.H}
}

// transcriptOf returns the transcript selection a block body reports to.
func transcriptOf(selection *Selection) *transcript.Selection {
	if selection == nil {
		return nil
	}
	return selection.Transcript
}
