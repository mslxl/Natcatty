package appview

import (
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/blockview"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// Block-level virtualization of the flow's finished command blocks.
//
// The flow column holds the startup band, one cell per rendered command block
// and the live terminal, separated by flowGap. Building every block on every
// frame made a long session cost seconds per frame, so a finished block never
// in or near the viewport is replaced by a spacer of its cached height. Blocks
// showing a native lens view stay built: their rows are the view's own text
// nodes, which a virtual source cannot reproduce, and the transcript selection
// must keep working across them. Running blocks stay built so streaming output
// keeps growing the flow.

const (
	flowBlockGap        = float32(6)
	flowBlockMargin     = float32(240)
	flowFallbackHeight  = float32(800)
	flowStartupKey      = "\x00startup"
	flowLiveKey         = "\x00live"
	flowRawCardMinH     = float32(34)
	flowRawCardPadding  = float32(2)
	flowNativeEstHeight = float32(160)
)

// flowHeight is a block's measured height at one flow width and cell height.
type flowHeight struct {
	height float32
	width  float32
	cellH  float32
	valid  bool
}

// flowState is one Pane's block height and scroll-anchor cache. The Pane is
// rebuilt every frame, so it lives here keyed by the store's run.
type flowState struct {
	epoch   uint64
	heights map[string]flowHeight
	// anchor is the flow child at the top of the viewport: its key and how
	// far below the viewport top its own top lies. lastY is the scroll offset
	// the anchor was recorded at; when the offset did not move, a height
	// correction above the viewport shifts scroll.Y so the same content stays.
	anchorKey string
	anchorOff float32
	anchorOK  bool
	lastY     float32
}

var (
	flowStateMu sync.Mutex
	flowStates  = map[uint64]*flowState{}
)

func flowStateFor(store *model.Store, epoch uint64) *flowState {
	id := store.UID()
	flowStateMu.Lock()
	defer flowStateMu.Unlock()
	st := flowStates[id]
	if st == nil || st.epoch != epoch {
		if st != nil {
			// A Clear dropped the pane's history: release its block layout
			// caches too.
			blockview.DropCaches(id)
		}
		if len(flowStates) > 64 {
			flowStates = map[uint64]*flowState{}
		}
		st = &flowState{epoch: epoch, heights: map[string]flowHeight{}}
		flowStates[id] = st
	}
	return st
}

func (st *flowState) lookup(key string, width, cellH float32) (h float32, exact, has bool) {
	if st == nil {
		return 0, false, false
	}
	flowStateMu.Lock()
	fh := st.heights[key]
	flowStateMu.Unlock()
	if !fh.valid {
		return 0, false, false
	}
	return fh.height, fh.width == width && fh.cellH == cellH, true
}

func (st *flowState) record(key string, height, width, cellH float32) {
	if st == nil || height < 0 || width <= 0 {
		return
	}
	flowStateMu.Lock()
	if st.heights == nil {
		st.heights = map[string]flowHeight{}
	}
	if prev, ok := st.heights[key]; !ok || !prev.valid ||
		prev.width != width || prev.cellH != cellH ||
		math.Abs(float64(prev.height-height)) > 0.01 {
		st.heights[key] = flowHeight{height: height, width: width, cellH: cellH, valid: true}
	}
	flowStateMu.Unlock()
}

func (st *flowState) anchor() (key string, off, lastY float32, ok bool) {
	if st == nil {
		return "", 0, 0, false
	}
	flowStateMu.Lock()
	defer flowStateMu.Unlock()
	if !st.anchorOK {
		return "", 0, 0, false
	}
	return st.anchorKey, st.anchorOff, st.lastY, true
}

func (st *flowState) setAnchor(key string, off, lastY float32) {
	if st == nil {
		return
	}
	flowStateMu.Lock()
	st.anchorKey, st.anchorOff, st.anchorOK, st.lastY = key, off, key != "", lastY
	flowStateMu.Unlock()
}

// flowBlockKey names one block run, as blockview's rawKey does.
func flowBlockKey(store *model.Store, b *model.Block) string {
	return strconv.FormatUint(store.UID(), 10) + ":" + strconv.Itoa(b.ID) + "@" +
		strconv.FormatInt(b.Started.UnixNano(), 10)
}

// blockHasLensNode reports whether the block carries a lens view node.
func blockHasLensNode(b *model.Block) bool {
	_, ok := b.Native.(lens.Node)
	return ok
}

// blockShowsNative reports whether the block draws its lens's native view
// rather than raw output or cells.
func blockShowsNative(store *model.Store, b *model.Block) bool {
	if b.LensID == "" || !blockHasLensNode(b) {
		return false
	}
	return store.EffectiveView(b) == model.ViewNative
}

// flowBlockVirtualizable reports whether a finished block may be skipped when
// it is away from the viewport: its body must be raw or cell output, whose
// rows and text a virtual transcript source can reproduce.
func flowBlockVirtualizable(store *model.Store, b *model.Block) bool {
	return b.Exited && !blockShowsNative(store, b)
}

// estimateFlowBlockHeight estimates a block cell's height without building
// it: the prompt band, the body padding and, depending on the view, the raw
// body or a lens card around it.
func estimateFlowBlockHeight(c *ui.Context, store *model.Store, b *model.Block, promptCount int, bodyWidth, viewportH, cellH float32) float32 {
	promptH := float32(0)
	bodyPad := float32(livePad)
	if promptCount > 0 {
		promptH = float32(livePad) + float32(promptCount)*cellH
		bodyPad = 0
	}
	if blockShowsNative(store, b) {
		return promptH + bodyPad + flowNativeEstHeight
	}
	bodyH := blockview.EstimateBodyHeight(c, store, b, bodyWidth, viewportH)
	if b.LensID == "" || !blockHasLensNode(b) {
		// renderCell: the body column holds the output rows directly.
		return promptH + bodyPad + bodyH
	}
	// A lens block switched to its raw view draws inside the block card: one
	// DIP of top and bottom padding, and at least the height of the floating
	// action bar (see blockview's card). A raw view has no foot.
	cardH := max(flowRawCardPadding+bodyH, flowRawCardMinH)
	return promptH + bodyPad + cardH
}

// planFlow decides which rendered blocks are built this frame. It returns one
// entry per rendered position and the block heights used for layout (measured
// where known, estimated otherwise).
func planFlow(
	c *ui.Context,
	store *model.Store,
	st *flowState,
	blocks []model.Block,
	rendered []int,
	prompts [][][]ui.Span,
	viewport ui.Rect,
	scroll *ui.ScrollState,
	pinned bool,
	startupPresent bool,
	startupEnd int,
	cellH float32,
) (built []bool, heights []float32) {
	n := len(rendered)
	built = make([]bool, n)
	heights = make([]float32, n)
	width := viewport.W
	bodyW := width - 2*flowPadY - livePad
	if bodyW < 0 {
		bodyW = 0
	}
	startupH := float32(0)
	if startupPresent {
		if h, _, has := st.lookup(flowStartupKey, width, cellH); has {
			startupH = h
		} else {
			startupH = float32(livePad) + float32(startupEnd)*cellH
		}
	}
	for pos, i := range rendered {
		b := &blocks[i]
		key := flowBlockKey(store, b)
		h, exact, has := st.lookup(key, width, cellH)
		switch {
		case exact:
			heights[pos] = h
		case blockShowsNative(store, b) && has:
			heights[pos] = h
		default:
			heights[pos] = estimateFlowBlockHeight(c, store, b, len(prompts[pos]), bodyW, viewport.H, cellH)
		}
	}

	// Cumulative positions inside the flow column.
	tops := make([]float32, n)
	posY := float32(0)
	if startupPresent {
		posY = startupH + flowBlockGap
	}
	for pos := range rendered {
		tops[pos] = posY
		posY += heights[pos] + flowBlockGap
	}
	liveTop := posY

	validView := viewport.H > 0 && viewport.W > 0 && scroll != nil
	var visTop, visBot float32
	if validView {
		visTop, visBot = scroll.Y, scroll.Y+viewport.H
	} else {
		// No laid-out viewport yet: build the tail, where following lands.
		visTop = liveTop - flowFallbackHeight
		visBot = liveTop + flowBlockMargin
	}

	// Scroll anchoring: while the reader's offset has not moved, a correction
	// to a height above the viewport moves scroll.Y by as much, so the content
	// on screen stays put. A scroll the reader made (offset changed since the
	// anchor was recorded) is left alone.
	if validView && !pinned {
		if akey, aoff, lastY, ok := st.anchor(); ok && math.Abs(float64(scroll.Y-lastY)) < 0.5 {
			var aTop float32
			found := false
			switch {
			case akey == flowStartupKey && startupPresent:
				aTop, found = 0, true
			case akey == flowLiveKey:
				aTop, found = liveTop, true
			default:
				for pos, i := range rendered {
					if flowBlockKey(store, &blocks[i]) == akey {
						aTop, found = tops[pos], true
						break
					}
				}
			}
			if found {
				want := aTop + aoff
				if want < 0 {
					want = 0
				}
				if want != scroll.Y {
					scroll.Y = want
					visTop, visBot = scroll.Y, scroll.Y+viewport.H
				}
			}
		}
	}

	for pos, i := range rendered {
		b := &blocks[i]
		if !flowBlockVirtualizable(store, b) {
			built[pos] = true
			continue
		}
		top, bottom := tops[pos], tops[pos]+heights[pos]
		built[pos] = bottom >= visTop-flowBlockMargin && top <= visBot+flowBlockMargin
	}

	// Record the child at the top of the viewport for the next frame.
	if validView && scroll != nil {
		akey := flowLiveKey
		aTop := liveTop
		if startupPresent && scroll.Y < startupH+flowBlockGap {
			akey, aTop = flowStartupKey, 0
		} else {
			for pos, i := range rendered {
				end := tops[pos] + heights[pos] + flowBlockGap
				if scroll.Y < end {
					akey, aTop = flowBlockKey(store, &blocks[i]), tops[pos]
					break
				}
			}
		}
		st.setAnchor(akey, scroll.Y-aTop, scroll.Y)
	}
	return built, heights
}

// registerSkippedBlockRows registers the rows a skipped raw/cell block would
// have added to the transcript selection: its prompt band's cell rows and its
// canonical output lines, so a selection and Copy can still cross the block.
func registerSkippedBlockRows(store *model.Store, b *model.Block, prompt [][]ui.Span, tr *transcript.Selection) {
	if tr == nil {
		return
	}
	if len(prompt) > 0 {
		rows := prompt
		tr.AddVirtualRange(transcript.Prompt, b.ID, 0, len(rows), true, func(i int) string {
			return rowTextOf(rows[i])
		})
	}
	lines := store.RawLines(b.ID)
	if len(lines) == 0 {
		return
	}
	base := b.EvictedLines
	text := func(i int) string {
		local := i - base
		if local < 0 || local >= len(lines) {
			return ""
		}
		return strings.TrimRight(lines[local], " ")
	}
	for _, r := range blockview.OutputRanges(store, b) {
		tr.AddVirtualRange(transcript.Output, b.ID, r.First, r.Count, false, text)
	}
}
