package appview

// Cursor-motion traces for the two reported quick-input scenarios. The
// captures under testdata/ are real program output recorded through this
// package's own terminal (see .scratch/terminal-cursor-animation/record):
// every read the terminal's pump got, with its arrival time. A test replays
// them at 60 frames a second and logs, frame by frame, where the animated
// cursor is drawn and where the terminal says its cell is, so the motion of a
// newline or a backspace can be read directly.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/terminal/cursoranim"
)

// cursorReplayFrame is the frame interval the captures are replayed at, the
// same 60 Hz a display would give the Pane.
const cursorReplayFrame = 16 * time.Millisecond

type captureChunkJSON struct {
	T int    `json:"t_us"` // microseconds since the program started
	D string `json:"d"`    // base64 of what one read returned
}

type captureJSON struct {
	Argv   []string           `json:"argv"`
	Cols   int                `json:"cols"`
	Rows   int                `json:"rows"`
	Chunks []captureChunkJSON `json:"chunks"`
}

type captureChunk struct {
	at   time.Duration
	data []byte
}

// loadCapture reads one recorded PTY capture and returns its chunks and grid.
func loadCapture(t *testing.T, name string) ([]captureChunk, Size) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatalf("read capture %s: %v", name, err)
	}
	var c captureJSON
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("parse capture %s: %v", name, err)
	}
	chunks := make([]captureChunk, len(c.Chunks))
	for i, ch := range c.Chunks {
		data, err := base64.StdEncoding.DecodeString(ch.D)
		if err != nil {
			t.Fatalf("capture %s chunk %d: %v", name, i, err)
		}
		chunks[i] = captureChunk{at: time.Duration(ch.T) * time.Microsecond, data: data}
	}
	return chunks, Size{Cols: c.Cols, Rows: c.Rows}
}

// cursorTrace is one frame of a replay: where the terminal says the cursor's
// cell is, and the extent of the red quad (or at-rest block) actually drawn,
// in cells from the grid's origin.
type cursorTrace struct {
	at                      time.Duration
	targetCol, targetRow    int
	col, row, right, bottom float32
	drawn                   bool
}

func (s cursorTrace) String() string {
	if !s.drawn {
		return fmt.Sprintf("t=%4dms target(r%d,c%d) no cursor drawn", s.at.Milliseconds(), s.targetRow, s.targetCol)
	}
	return fmt.Sprintf("t=%4dms target(r%d,c%d) drawn L=%.2f R=%.2f T=%.2f B=%.2f",
		s.at.Milliseconds(), s.targetRow, s.targetCol, s.col, s.right, s.row, s.bottom)
}

// redBounds is the bounding box of the cursor's red pixels, or ok false when
// none are drawn. The cursor is the only red thing in these panes.
func redBounds(img *image.RGBA) (minX, minY, maxX, maxY int, ok bool) {
	b := img.Bounds()
	minX, minY, maxX, maxY = b.Max.X, b.Max.Y, b.Min.X-1, b.Min.Y-1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			off := img.PixOffset(x, y)
			red := int(img.Pix[off])
			if red <= 100 || red <= int(img.Pix[off+1])+40 || red <= int(img.Pix[off+2])+40 {
				continue
			}
			minX = min(minX, x)
			minY = min(minY, y)
			maxX = max(maxX, x)
			maxY = max(maxY, y)
			ok = true
		}
	}
	return minX, minY, maxX, maxY, ok
}

// traceFrame samples the parsed cursor cell and the drawn cursor quad, the
// latter in cells from origin (the grid's top-left in window pixels).
func traceFrame(t *testing.T, tester *ui.Tester, term *terminal.Terminal, size Size, at time.Duration, origin ui.Point) cursorTrace {
	t.Helper()
	frame := ScreenFrame(term, size, true)
	s := cursorTrace{
		at:        at,
		targetCol: frame.CursorCol,
		targetRow: frame.CursorRow,
	}
	minX, minY, maxX, maxY, ok := redBounds(tester.Image())
	if !ok {
		return s
	}
	s.drawn = true
	cellW, cellH := CellSize()
	if cellW <= 0 || cellH <= 0 {
		t.Fatalf("the live cell metrics were not measured")
	}
	s.col = (float32(minX) - origin.X) / cellW
	s.right = (float32(maxX) + 1 - origin.X) / cellW
	s.row = (float32(minY) - origin.Y) / cellH
	s.bottom = (float32(maxY) + 1 - origin.Y) / cellH
	return s
}

// cursorExpect is what every replayed frame of one scenario must satisfy. In
// these captures the program never puts the cursor left of its text: the
// shell prompt ends at column 8 and vim's text starts at column 4 after the
// line-number gutter. So each frame may only place the cursor on one of cols,
// and the drawn cursor may not reach left of minLeft. The drawn quad must also
// reach the cell the terminal reports, so a failure tells placement and
// animation apart: if only the placement assertion fails, the animation
// followed a cell the terminal should never have exposed.
type cursorExpect struct {
	cols    []int
	minLeft float32
}

// touchesTargetCell reports whether the drawn quad covers part of the cell the
// terminal reports as the cursor's.
func (s cursorTrace) touchesTargetCell() bool {
	if !s.drawn {
		return true
	}
	const eps = 0.1
	col, row := float32(s.targetCol), float32(s.targetRow)
	return s.right > col+eps && s.col < col+1-eps &&
		s.bottom > row+eps && s.row < row+1-eps
}

// isShellEcho reports a chunk that is only Enter's echo: the terminal's
// cursor lands at the start of the next line, nothing else is drawn.
func isShellEcho(data []byte) bool {
	return len(data) <= 12 && bytes.HasSuffix(data, []byte("\r\n"))
}

// shellEchoWindow is the first window in a shell capture in which the
// terminal shows the cursor at the new line's first column: from the read
// that echoed the newline until the read that drew the prompt back. Its
// width is how long a display frame can catch that intermediate cell.
func shellEchoWindow(t *testing.T, chunks []captureChunk, firstInput time.Duration) (from, to time.Duration) {
	t.Helper()
	for i, ch := range chunks {
		if ch.at < firstInput || !isShellEcho(ch.data) {
			continue
		}
		for j := i + 1; j < len(chunks); j++ {
			if bytes.Contains(chunks[j].data, []byte("PROMPT>")) {
				return ch.at, chunks[j].at
			}
		}
	}
	t.Fatalf("the capture has no newline echo followed by the prompt")
	return 0, 0
}

// slowShellSchedule re-times the captured shell output so each prompt is
// drawn promptDelay after its newline echo, with the next Enter's echo keyGap
// after the prompt, as on a shell whose precmd (or a remote host) holds the
// prompt back. The bytes and their order are the recording's.
func slowShellSchedule(chunks []captureChunk, firstInput, promptDelay, keyGap, end time.Duration) []captureChunk {
	out := make([]captureChunk, 0, len(chunks))
	lastEcho, lastPrompt := time.Duration(-1), time.Duration(0)
	for _, ch := range chunks {
		if ch.at >= end {
			break
		}
		if ch.at < firstInput {
			out = append(out, ch)
			lastEcho = -1
			continue
		}
		if isShellEcho(ch.data) {
			at := ch.at
			if lastEcho >= 0 {
				at = lastPrompt + keyGap
			}
			out = append(out, captureChunk{at: at, data: ch.data})
			lastEcho = at
			continue
		}
		at := lastEcho + promptDelay
		out = append(out, captureChunk{at: at, data: ch.data})
		lastPrompt = at
	}
	return out
}

// perReadSchedule gives every read its own frame after firstInput. The app's
// frame loop and the terminal's read loop are asynchronous, so any read
// boundary can carry a frame; this is the replay that shows the worst case
// with the recording's own read boundaries.
func perReadSchedule(chunks []captureChunk, firstInput, end time.Duration) []captureChunk {
	out := make([]captureChunk, 0, len(chunks))
	at := firstInput
	for _, ch := range chunks {
		if ch.at >= end {
			break
		}
		if ch.at < firstInput {
			out = append(out, ch)
			continue
		}
		out = append(out, captureChunk{at: at, data: ch.data})
		at += cursorReplayFrame
	}
	return out
}

// splitAfterNewlineEcho splits an Enter's redraw where its newline echo ends
// and delivers the rest delay later, as a slower link (or a program writing
// the redraw in parts) delivers it: the terminal sits at the new line's first
// column for the frames in between.
func splitAfterNewlineEcho(chunks []captureChunk, firstInput, delay, end time.Duration) []captureChunk {
	out := make([]captureChunk, 0, len(chunks)+8)
	for _, ch := range chunks {
		if ch.at < end && ch.at >= firstInput {
			if i := bytes.Index(ch.data, []byte("\r\n")); i >= 0 && i <= 12 && i+2 < len(ch.data) {
				out = append(out, captureChunk{at: ch.at, data: ch.data[:i+2]})
				out = append(out, captureChunk{at: ch.at + delay, data: ch.data[i+2:]})
				continue
			}
		}
		out = append(out, ch)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at < out[j].at })
	return out
}

// TestCursorMotionQuickEnterInShell replays three quick Enters on an empty
// shell prompt, recorded from zsh. On this machine the prompt redraws within
// the same millisecond as the newline echo, so each frame already shows the
// new prompt cell and the cursor travels straight down. The second variant
// re-times the same output so the prompt follows its echo by 400 ms, the
// reported shell's behaviour, and the cursor's route to the new line's first
// column is visible.
func TestCursorMotionQuickEnterInShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The trace asserts calibrated pixel positions from unix-host text
		// metrics under grayscale antialiasing; Windows measures with Segoe UI
		// and renders ClearType subpixel fringes, so the columns move.
		t.Skip("cursor trace is calibrated for unix text metrics")
	}
	chunks, size := loadCapture(t, "quick_enter_shell")
	// "PROMPT> " is eight cells wide, so after every Enter the shell places
	// the cursor on column eight and never left of it. Each frame is asserted
	// against that placement.
	want := cursorExpect{cols: []int{8}, minLeft: 7.6}
	t.Run("as recorded", func(t *testing.T) {
		traceQuickInput(t, chunks, size, 700*time.Millisecond, 1500*time.Millisecond, want)
	})
	t.Run("prompt 400ms after the echo", func(t *testing.T) {
		slow := slowShellSchedule(chunks, 700*time.Millisecond, 400*time.Millisecond, 60*time.Millisecond, 1500*time.Millisecond)
		traceQuickInput(t, slow, size, 700*time.Millisecond, 2600*time.Millisecond, want)
	})
	t.Run("one read per frame", func(t *testing.T) {
		framed := perReadSchedule(chunks, 700*time.Millisecond, 1500*time.Millisecond)
		traceQuickInput(t, framed, size, 700*time.Millisecond, 1300*time.Millisecond, want)
	})
	t.Run("frame boundary inside the echo read gap", func(t *testing.T) {
		// The recording echoes the newline 386µs before the prompt read lands
		// (Enter one; the others are shorter). A 60Hz frame only sees the
		// cursor at column 0 when a frame boundary falls inside that window,
		// about 2% of alignments. Shift the grid to one that does, as a
		// display whose refresh phase differs would; the real bytes then make
		// the placement assertion fail on column 0.
		from, to := shellEchoWindow(t, chunks, 700*time.Millisecond)
		t.Logf("echo read to prompt read: %v", to-from)
		traceQuickInputAt(t, chunks, size, 700*time.Millisecond, 1200*time.Millisecond, from%cursorReplayFrame, want)
	})
	t.Run("twelve quick Enters", func(t *testing.T) {
		many, size := loadCapture(t, "quick_enter_shell_many")
		traceQuickInput(t, many, size, 700*time.Millisecond, 2100*time.Millisecond, want)
	})
	t.Run("twelve quick Enters, one read per frame", func(t *testing.T) {
		many, size := loadCapture(t, "quick_enter_shell_many")
		framed := perReadSchedule(many, 700*time.Millisecond, 2100*time.Millisecond)
		traceQuickInput(t, framed, size, 700*time.Millisecond, 1800*time.Millisecond, want)
	})
}

// TestCursorMotionQuickEnterAndBackspaceInVim replays quick Enters and quick
// Backspaces in a config-less vim showing line numbers: once in an empty
// buffer, once with a typed line, where the newline moves the cursor off the
// line's last column. The second variant of each splits every Enter's redraw
// after its newline echo, so the cursor is seen at the line's first column
// before the redraw lands.
func TestCursorMotionQuickEnterAndBackspaceInVim(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("cursor trace is calibrated for unix text metrics")
	}
	for _, name := range []string{"quick_enter_vim_empty", "quick_enter_vim_text"} {
		t.Run(name, func(t *testing.T) {
			chunks, size := loadCapture(t, name)
			// With line numbers the text starts at screen column four. The
			// empty buffer keeps the cursor there; the typed line also has it
			// after "abc" at column seven until Enter moves it to the next
			// line's first column.
			want := cursorExpect{cols: []int{4}, minLeft: 3.6}
			if name == "quick_enter_vim_text" {
				want.cols = []int{4, 7}
			}
			// The first key enters insert mode at 900 ms; the Backspaces end
			// at 2420, well before the quit at 3200.
			t.Run("as recorded", func(t *testing.T) {
				traceQuickInput(t, chunks, size, 900*time.Millisecond, 2500*time.Millisecond, want)
			})
			t.Run("redraw split after the echo", func(t *testing.T) {
				split := splitAfterNewlineEcho(chunks, 900*time.Millisecond, 2*cursorReplayFrame, 2500*time.Millisecond)
				traceQuickInput(t, split, size, 900*time.Millisecond, 2600*time.Millisecond, want)
			})
		})
	}
	t.Run("ten Enters and ten Backspaces", func(t *testing.T) {
		chunks, size := loadCapture(t, "quick_enter_vim_many")
		want := cursorExpect{cols: []int{4}, minLeft: 3.6}
		traceQuickInput(t, chunks, size, 900*time.Millisecond, 3200*time.Millisecond, want)
	})
}

// traceQuickInput replays chunks up to end on a frame grid starting at zero.
func traceQuickInput(t *testing.T, chunks []captureChunk, size Size, firstInput, end time.Duration, want cursorExpect) {
	t.Helper()
	traceQuickInputAt(t, chunks, size, firstInput, end, 0, want)
}

// traceQuickInputAt replays chunks up to end and asserts, on every frame after
// the first key, that the cursor is only placed on an expected column, that
// the drawn cursor never reaches left of the text, and that the drawn quad
// reaches the cell the terminal reports. The frame grid starts at phase, so a
// caller can move the boundaries across a read gap in the capture.
func traceQuickInputAt(t *testing.T, chunks []captureChunk, size Size, firstInput, end, phase time.Duration, want cursorExpect) {
	t.Helper()
	if size.Cols != 40 || size.Rows != 8 {
		t.Fatalf("the capture is %dx%d; the animation pane is built at 40x8", size.Cols, size.Rows)
	}
	term := newAnimPaneTerminal(t, "")
	anim := new(cursoranim.State)
	anim.SetOptions(cursoranim.DefaultOptions()) // the app's defaults: maximum trail
	tester := animPaneTester(t, term, anim)
	tester.Frame()

	var (
		origin     ui.Point
		haveOrigin bool
		minCol     float32
		minSet     bool
		last       cursorTrace
		bad        int
		// A target is only guaranteed to be reached once it has stood for a
		// whole animation; while the cursor travels, the quad sits between
		// the old cell and the new one and may not touch the new cell yet.
		lastTargetCol, lastTargetRow int
		stableFrames                 int
	)
	// settledFrames is how many frames a target must stand before the drawn
	// quad has to be in it: the default animation rounded up, plus one.
	settledFrames := int((cursoranim.DefaultOptions().AnimationLength+cursorReplayFrame-1)/cursorReplayFrame) + 1
	lastTargetCol, lastTargetRow = -1, -1
	fail := func(format string, args ...any) {
		bad++
		if bad <= 8 {
			t.Errorf(format, args...)
		}
	}
	next := 0
	calibrateAt := firstInput - cursorReplayFrame
	const settle = 800 * time.Millisecond
	for now := phase; now <= end+settle; now += cursorReplayFrame {
		for next < len(chunks) && chunks[next].at <= now && chunks[next].at < end {
			term.Feed(chunks[next].data)
			next++
		}
		tester.Advance(cursorReplayFrame)
		at := now + cursorReplayFrame
		if !haveOrigin && at >= calibrateAt {
			// The cursor rests in its cell before the first key, so the red
			// quad's top-left corner is the grid origin plus that cell.
			frame := ScreenFrame(term, size, true)
			minX, minY, _, _, ok := redBounds(tester.Image())
			if !ok {
				t.Fatalf("no cursor is drawn at the settle before the first key (t=%dms)", at.Milliseconds())
			}
			cellW, cellH := CellSize()
			if cellW <= 0 || cellH <= 0 {
				t.Fatalf("the live cell metrics were not measured")
			}
			origin = ui.Point{
				X: float32(minX) - float32(frame.CursorCol)*cellW,
				Y: float32(minY) - float32(frame.CursorRow)*cellH,
			}
			haveOrigin = true
		}
		s := traceFrame(t, tester, term, size, at, origin)
		if s.targetCol != lastTargetCol || s.targetRow != lastTargetRow {
			stableFrames = 0
		} else {
			stableFrames++
		}
		lastTargetCol, lastTargetRow = s.targetCol, s.targetRow
		if haveOrigin && at >= firstInput && s.drawn {
			if !minSet || s.col < minCol {
				minCol, minSet = s.col, true
			}
			if !slices.Contains(want.cols, s.targetCol) {
				fail("%s: the cursor is placed at column %d; the program only puts it at %v", s, s.targetCol, want.cols)
			}
			if s.col < want.minLeft {
				fail("%s: the drawn cursor reaches left of the text column %.2f", s, want.minLeft)
			}
			if stableFrames >= settledFrames && !s.touchesTargetCell() {
				fail("%s: the drawn cursor does not reach the cell it targets", s)
			}
		}
		last = s
	}
	if bad > 8 {
		t.Errorf("%d frames broke a cursor assertion; the first 8 are above", bad)
	}
	if !haveOrigin {
		t.Fatalf("the replay never reached the settle before the first key")
	}
	t.Logf("leftmost drawn column: %.2f cells; final target (r%d,c%d)", minCol, last.targetRow, last.targetCol)
	if !last.drawn {
		t.Fatalf("no cursor is drawn at the end of the replay")
	}
	if last.col < float32(last.targetCol)-0.3 || last.col > float32(last.targetCol)+0.3 {
		t.Fatalf("the cursor did not settle in its final cell: left edge %.2f, cell %d", last.col, last.targetCol)
	}
	if last.row < float32(last.targetRow)-0.3 || last.row > float32(last.targetRow)+0.3 {
		t.Fatalf("the cursor did not settle in its final row: top edge %.2f, row %d", last.row, last.targetRow)
	}
}
