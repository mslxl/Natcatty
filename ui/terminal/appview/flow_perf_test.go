package appview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	lensmodel "github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// flowHarness draws the Pane over a store of finished plain-cell blocks in a
// scroll, as a Surface does, without a real shell.
type flowHarness struct {
	tester *ui.Tester
	scroll *ui.ScrollState
	sel    *transcript.Selection
	store  *lensmodel.Store
}

func newFlowHarness(t *testing.T, width, height int, blocks, lines int) *flowHarness {
	t.Helper()
	term, err := terminal.New(terminal.Options{Conn: newNopConn(), Scrollback: -1})
	if err != nil {
		t.Skipf("terminal unavailable: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })
	store := lensmodel.NewStore(nil)
	for b := range blocks {
		store.Begin(lensmodel.Cmd{})
		var out strings.Builder
		out.WriteString("\n")
		for i := range lines {
			fmt.Fprintf(&out, "b%02d-line-%04d %s\n", b, i, strings.Repeat("x", (b+i)%20))
		}
		store.Append([]byte(out.String()))
		store.End(0)
	}
	scroll := &ui.ScrollState{}
	follow := &Follow{}
	sel := &transcript.Selection{}
	frame := &FrameCache{}
	render := func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, scroll, follow,
			nil, Bell{Col: -1, Row: -1}, Tail{ShowHistory: true}, Cursor{}, nil,
			Hooks{FrameCache: frame, Transcript: sel}, func(string) {})
	}
	tt := ui.NewTester(render, width, height)
	fh := &flowHarness{tester: tt, scroll: scroll, sel: sel, store: store}
	return fh
}

func (h *flowHarness) frames(n int) {
	for range n {
		h.tester.Frame()
	}
}

func (h *flowHarness) outKey(b, line int) transcript.Key {
	return transcript.Key{Kind: transcript.Output, Owner: b, Index: line}
}

// Off-screen finished blocks are replaced by spacers: far rows are not
// registered while the flow still reaches the end.
func TestFlowSkipsOffscreenBlocks(t *testing.T) {
	const nb, nl = 12, 200
	h := newFlowHarness(t, 700, 350, nb, nl)
	h.frames(4)

	if h.scroll.MaxY < 12*200*10 {
		t.Fatalf("the flow does not cover all blocks: MaxY=%v", h.scroll.MaxY)
	}
	// At the pinned end the last block is built and the first is not.
	if _, ok := h.sel.RowRect(h.outKey(nb-1, nl-1)); !ok {
		t.Fatalf("the last block's last row is not registered at the end")
	}
	if _, ok := h.sel.RowRect(h.outKey(0, 0)); ok {
		t.Fatal("the first block was built while scrolled to the end")
	}
	joined := strings.Join(h.tester.Texts(), "\n")
	if strings.Contains(joined, "b00-line-0000") {
		t.Fatal("the first block's text is drawn while scrolled to the end")
	}

	// Scroll to the top: the first block is built and the last is skipped.
	h.scroll.Y = 0
	h.frames(3)
	if _, ok := h.sel.RowRect(h.outKey(0, 0)); !ok {
		t.Fatalf("the first block is not built at the top")
	}
	if _, ok := h.sel.RowRect(h.outKey(nb-1, nl-1)); ok {
		t.Fatal("the last block is still built at the top")
	}
}

// A selection that starts in a built block and continues in another block
// after scrolling copies every row between them, including rows of blocks
// that were never built.
func TestFlowSelectionCrossesSkippedBlocks(t *testing.T) {
	const nb, nl = 6, 80
	h := newFlowHarness(t, 700, 320, nb, nl)
	h.frames(4)
	h.scroll.Y = 0
	h.frames(3)

	// Start on block 0's third row.
	first, ok := h.sel.RowRect(h.outKey(0, 2))
	if !ok {
		t.Fatal("block 0 row 2 is not registered at the top")
	}
	h.tester.Press(first.X+1, first.Y+first.H/2)
	h.tester.Release(first.X+1, first.Y+first.H/2)

	// Ensure the middle blocks are skipped at the bottom.
	h.scroll.Y = h.scroll.MaxY
	h.frames(3)
	if _, ok := h.sel.RowRect(h.outKey(2, 10)); ok {
		t.Fatal("block 2 is still built at the bottom")
	}
	last, ok := h.sel.RowRect(h.outKey(nb-1, nl-1))
	if !ok {
		t.Fatal("the last block's last row is not registered after scrolling")
	}
	// Stay clear of the scrollbar at the window's right edge.
	h.tester.ClickAtWith(ui.Shift, last.X+last.W-20, last.Y+last.H/2)

	var want []string
	for b := 0; b < nb; b++ {
		for i := 0; i < nl; i++ {
			if b == 0 && i < 2 {
				continue
			}
			line := fmt.Sprintf("b%02d-line-%04d %s", b, i, strings.Repeat("x", (b+i)%20))
			want = append(want, strings.TrimRight(line, " "))
		}
	}
	if got := h.sel.Text(); got != strings.Join(want, "\n") {
		t.Fatalf("selection has %d bytes, want %d", len(got), len(strings.Join(want, "\n")))
	}
}

// Prompt bands of skipped blocks stay in the transcript order for a selection
// that crosses them.
func TestFlowSkippedBlocksKeepPromptRowsInSelection(t *testing.T) {
	term, err := terminal.New(terminal.Options{Conn: newNopConn(), Scrollback: -1})
	if err != nil {
		t.Skipf("terminal unavailable: %v", err)
	}
	defer func() { _ = term.Close() }()
	store := lensmodel.NewStore(nil)
	var all [][]string
	for b := range 4 {
		store.Begin(lensmodel.Cmd{})
		var out strings.Builder
		out.WriteString("\n")
		var lines []string
		for i := range 80 {
			line := fmt.Sprintf("b%02d-line-%04d", b, i)
			lines = append(lines, line)
			fmt.Fprintf(&out, "%s\n", line)
		}
		all = append(all, lines)
		store.Append([]byte(out.String()))
		store.End(0)
	}
	scroll := &ui.ScrollState{}
	follow := &Follow{}
	sel := &transcript.Selection{}
	frame := &FrameCache{}
	tt := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, scroll, follow,
			nil, Bell{Col: -1, Row: -1}, Tail{ShowHistory: true}, Cursor{}, nil,
			Hooks{FrameCache: frame, Transcript: sel, PromptRows: func(id int) [][]ui.Span {
				return [][]ui.Span{{{Text: fmt.Sprintf("P%02d>", id)}}}
			}}, func(string) {})
	}, 700, 320)
	tt.Frame()
	tt.Frame()
	tt.Frame()
	scroll.Y = 0
	for range 3 {
		tt.Frame()
	}
	first, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: 0, Index: 2})
	if !ok {
		t.Fatal("block 0 row 2 is not built at the top")
	}
	tt.Press(first.X+1, first.Y+first.H/2)
	tt.Release(first.X+1, first.Y+first.H/2)

	scroll.Y = scroll.MaxY
	for range 3 {
		tt.Frame()
	}
	last, ok := sel.RowRect(transcript.Key{Kind: transcript.Output, Owner: 3, Index: 79})
	if !ok {
		t.Fatal("block 3's last row is not built at the bottom")
	}
	if _, ok := sel.RowRect(transcript.Key{Kind: transcript.Prompt, Owner: 1, Index: 0}); ok {
		t.Fatal("block 1 is still built at the bottom")
	}
	tt.ClickAtWith(ui.Shift, last.X+last.W-20, last.Y+last.H/2)

	var want []string
	want = append(want, all[0][2:]...)
	for b := 1; b < 4; b++ {
		want = append(want, fmt.Sprintf("P%02d>", b))
		want = append(want, all[b]...)
	}
	if got := sel.Text(); got != strings.Join(want, "\n") {
		t.Fatalf("selection with prompts has %d bytes, want %d", len(got), len(strings.Join(want, "\n")))
	}
}

// A block inserted at the tail while scrolled to the top does not bring the
// far-off blocks above into the build, and the visible block keeps its place.
func TestFlowTailInsertLeavesFarBlocksSkipped(t *testing.T) {
	const nb, nl = 12, 200
	h := newFlowHarness(t, 700, 350, nb, nl)
	h.frames(4)
	h.scroll.Y = 0
	h.frames(3)

	visible, ok := h.sel.RowRect(h.outKey(0, 2))
	if !ok {
		t.Fatal("block 0 is not built at the top")
	}
	beforeY := h.scroll.Y

	h.store.Begin(lensmodel.Cmd{})
	h.store.Append([]byte("\ntail-block-line\n"))
	h.store.End(0)
	h.frames(3)

	if h.scroll.Y != beforeY {
		t.Fatalf("tail insert moved the scroll offset from %v to %v", beforeY, h.scroll.Y)
	}
	if _, ok := h.sel.RowRect(h.outKey(nb-1, nl-1)); ok {
		t.Fatal("a far-off block was built after a tail insert")
	}
	visible2, ok := h.sel.RowRect(h.outKey(0, 2))
	if !ok || visible2 != visible {
		t.Fatalf("block 0 moved or was rebuilt: %v -> %v (ok=%v)", visible, visible2, ok)
	}
}

// The live terminal keeps focus and its keys route to the program while
// blocks scroll out and back in through virtualization.
func TestFlowFocusSurvivesBlockVirtualization(t *testing.T) {
	conn := newNopConn()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: -1})
	if err != nil {
		t.Skipf("terminal unavailable: %v", err)
	}
	defer func() { _ = term.Close() }()
	term.Resize(40, 6)
	store := lensmodel.NewStore(nil)
	for b := range 12 {
		store.Begin(lensmodel.Cmd{})
		var out strings.Builder
		out.WriteString("\n")
		for i := range 200 {
			fmt.Fprintf(&out, "b%02d line %04d\n", b, i)
		}
		store.Append([]byte(out.String()))
		store.End(0)
	}
	var scroll ui.ScrollState
	var follow Follow
	sel := &transcript.Selection{}
	frame := &FrameCache{}
	focus := false
	tt := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, &scroll, &follow,
			nil, Bell{Col: -1, Row: -1}, Tail{ShowHistory: true}, Cursor{}, nil,
			Hooks{Key: "stable-live", FrameCache: frame, Transcript: sel, Focus: focus}, func(string) {})
	}, 700, 350)
	tt.Frame()
	tt.Frame()

	// Focus the live input, type, then scroll through the history and back.
	focus = true
	tt.Frame()
	focus = false
	tt.TypeKey(0, ui.KeyX, "x")
	waitFlowWritten(t, conn, "x")

	scroll.Y = 0
	for range 3 {
		tt.Frame()
	}
	tt.TypeKey(0, ui.KeyY, "y")
	waitFlowWritten(t, conn, "xy")

	scroll.Y = scroll.MaxY
	for range 3 {
		tt.Frame()
	}
	tt.TypeKey(0, ui.KeyZ, "z")
	waitFlowWritten(t, conn, "xyz")
}

func waitFlowWritten(t *testing.T, conn *nopConn, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && conn.Written() != want {
		time.Sleep(time.Millisecond)
	}
	if got := conn.Written(); got != want {
		t.Fatalf("input reached %q, want %q", got, want)
	}
}

// Scroll anchoring keeps the anchored block at the same viewport offset when
// a block above it grows, unless the reader scrolled themselves.
func TestFlowScrollAnchorHoldsOnHeightCorrection(t *testing.T) {
	store := lensmodel.NewStore(nil)
	for range 3 {
		store.Begin(lensmodel.Cmd{})
		store.Append([]byte("\nline\n"))
		store.End(0)
	}
	blocks := store.Snapshot()
	st := flowStateFor(store, 0)
	const width, cellH = float32(800), float32(20)
	for i := range blocks {
		st.record(flowBlockKey(store, &blocks[i]), 100, width, cellH)
	}
	rendered := []int{0, 1, 2}
	scroll := &ui.ScrollState{Y: 150}
	viewport := ui.Rect{W: width, H: 200}
	planFlow(nil, store, st, blocks, rendered, make([][][]ui.Span, 3), viewport, scroll, false, false, 0, cellH)
	// Block 1's top is 106 (block 0 is 100 tall plus the 6 DIP gap); the
	// viewport is 44 DIP into it.
	if _, _, _, ok := st.anchor(); !ok {
		t.Fatal("no anchor was recorded")
	}
	// Block 0 above the viewport grows by 200 DIP. The same offset from block
	// 1's top must stay at the viewport top.
	st.record(flowBlockKey(store, &blocks[0]), 300, width, cellH)
	planFlow(nil, store, st, blocks, rendered, make([][][]ui.Span, 3), viewport, scroll, false, false, 0, cellH)
	if scroll.Y != 350 {
		t.Fatalf("anchor did not hold: scroll.Y=%v, want 350", scroll.Y)
	}
	// A reader scroll is left alone.
	scroll.Y = 160
	planFlow(nil, store, st, blocks, rendered, make([][][]ui.Span, 3), viewport, scroll, false, false, 0, cellH)
	if scroll.Y != 160 {
		t.Fatalf("a reader scroll was moved to %v", scroll.Y)
	}
}

func flowBenchSetup(b *testing.B, blocks, lines int) (*flowHarness, *terminal.Terminal) {
	b.Helper()
	term, err := terminal.New(terminal.Options{Conn: newNopConn(), Scrollback: -1})
	if err != nil {
		b.Skipf("terminal unavailable: %v", err)
	}
	b.Cleanup(func() { _ = term.Close() })
	store := lensmodel.NewStore(nil)
	var out strings.Builder
	for blk := range blocks {
		store.Begin(lensmodel.Cmd{})
		out.Reset()
		out.WriteString("\n")
		for i := range lines {
			fmt.Fprintf(&out, "%05d  the quick brown fox jumps over the lazy dog %s\n", i, strings.Repeat("=", (blk+i)%40))
		}
		store.Append([]byte(out.String()))
		store.End(0)
	}
	scroll := &ui.ScrollState{}
	follow := &Follow{}
	sel := &transcript.Selection{}
	frame := &FrameCache{}
	tt := ui.NewTester(func(c *ui.Context) {
		Pane(c, store, nil, term, Size{Cols: 40, Rows: 6}, nil, scroll, follow,
			nil, Bell{Col: -1, Row: -1}, Tail{ShowHistory: true}, Cursor{}, nil,
			Hooks{FrameCache: frame, Transcript: sel}, func(string) {})
	}, 1600, 1000)
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	return &flowHarness{tester: tt, scroll: scroll, sel: sel, store: store}, term
}

// BenchmarkFlow100x1000Frame measures a steady frame of a transcript holding
// 100 blocks of 1000 lines each at its pinned end.
func BenchmarkFlow100x1000Frame(b *testing.B) {
	h, _ := flowBenchSetup(b, 100, 1000)
	h.frames(3)
	b.ResetTimer()
	for b.Loop() {
		h.tester.Frame()
	}
}

// BenchmarkFlow100x1000MiddleFrame measures the same transcript scrolled into
// its middle, where different blocks enter and leave the window.
func BenchmarkFlow100x1000MiddleFrame(b *testing.B) {
	h, _ := flowBenchSetup(b, 100, 1000)
	h.frames(3)
	h.scroll.Y = h.scroll.MaxY * 0.5
	h.frames(2)
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		// Scroll a little so neighboring blocks swap in and out.
		h.scroll.Y += float32(i%20) - 10
		h.tester.Frame()
	}
}

// BenchmarkFlow100x1000Resize measures frames while the window alternates
// width and height.
func BenchmarkFlow100x1000Resize(b *testing.B) {
	h, _ := flowBenchSetup(b, 100, 1000)
	h.frames(3)
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			h.tester.SetSize(1200, 900)
		} else {
			h.tester.SetSize(1600, 1000)
		}
		h.tester.Frame()
	}
}
