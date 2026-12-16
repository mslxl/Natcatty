// Package model holds the data the terminal tap, the lens engine and the
// views share: command lines, output lines and the blocks they form.
package model

import (
	"bytes"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Link is an OSC 8 hyperlink inside a line's text, as byte offsets.
type Link struct {
	From, To int
	Href     string
}

// Line is one line of a command's output, escapes applied.
type Line struct {
	Text string
	// Styled is the same line with the program's SGR escapes kept, the way
	// Terminal's LensLine arrives with "escapes applied" (flow.exe strings
	// 801257-801258). It is empty when the line carried no escapes.
	Styled string
	Links  []Link
}

// Cmd is a command line as the shell reported it (OSC 133;C).
type Cmd struct {
	Line    string // the line, alias-expanded when the shell reports it
	Typed   string // the line as typed
	Cwd     string
	Program string   // after wrappers, VAR= prefixes and basename
	Args    []string // the arguments after the program
}

// ViewMode is how a block shows: the lens view (native) or the raw output.
type ViewMode int

// Image is a picture a command printed as inline graphics (Kitty APC, iTerm2
// OSC 1337 File, Sixel). Data holds the PNG bytes the graphics parser decoded;
// Path and Alt name it when the source had a name. It is a model type rather
// than lens.Image because the lens package imports this one.
type Image struct {
	Data []byte
	Path string
	Alt  string
}

const (
	ViewAuto ViewMode = iota
	ViewNative
	ViewRaw
)

// Block is one command and its output, the unit Terminal calls a block.
type Block struct {
	ID      int
	Cmd     Cmd
	Started time.Time
	Ended   time.Time
	Status  int
	Exited  bool
	Raw     string // the output as the program wrote it, escapes stripped
	// CaptureCols is the terminal width the output was captured at. Copy and
	// rehydration use it as Tern does ("as a terminal of the capture's width
	// shows it"); zero falls back to the historical 120 columns for binary
	// output.
	CaptureCols int
	// rawBytes holds the complete raw byte stream of a finished binary-captured
	// block until Raw is first requested (switching to Raw view or Copy), so
	// Native image blocks pay zero formatting cost while preserving every byte.
	rawBytes []byte
	// rawLines caches the captured output split at newlines. Splitting the
	// whole output on every frame made a long block cost its full length to
	// draw even when the view showed only a window of it. A running block is
	// scanned as bytes arrive, and its last element is the line still being
	// written; canonical text drops that element when it is blank.
	rawLines []string
	// rawOpen is the line still being written. Keeping it apart means a
	// long line arriving in chunks is appended to a byte slice, not
	// concatenated into a string on every chunk.
	rawOpen []byte
	// rawView is outputLines' scratch slice when rawOpen joins the completed
	// lines. It is reused, so callers must treat the result as valid until
	// the block changes.
	rawView          []string
	rawFirstLineDone bool
	rawLinesLen      int
	rawLinesOK       bool
	LensID           string // "" when no lens claimed the command
	LensErr          string
	Native           any // the lens view tree (lens.Node); nil means raw
	State            any // the lens state, opaque here
	Mode             ViewMode
	// Progress is the program's OSC 9;4 progress: nil when it reported none,
	// negative for the indeterminate state.
	Progress *float64
	// StateText is the program's OSC 7501 status ("working", "waiting", …).
	StateText string
	// Images are the inline pictures the command printed. They belong to the
	// block, so they stay in the flow with its output instead of floating
	// above the live screen until the buffer is cleared.
	Images []Image
	// Binary marks a command whose lens asked for the raw byte stream (see
	// lens.ByteSink). The tap checks it on the running block: a binary block
	// does not have its bytes run through the screen and split into rows,
	// because that pipeline is meaningless for binary output and floods the
	// store with garbage rows.
	Binary bool
	// Picture marks a block whose native view is a picture. The store cannot
	// inspect the view tree (the lens package owns those types, and importing
	// them here would be a cycle), so the engine sets this when it records a
	// view: a picture's raw view is binary noise, which is what makes replacing
	// it worth confirming.
	Picture bool
	// EvictedLines is how many canonical lines were removed from the front of
	// the output by the history budget. Retained lines keep their original
	// row index: a row named Index names the same line before and after.
	EvictedLines int
	// Evicted marks a block whose output was removed entirely to stay within
	// the history budget; the flow draws nothing for it.
	Evicted bool
	// trimmed marks a block whose Raw is derived from the retained rawLines.
	// evictGap counts line bytes removed since rawLines got a backing of its
	// own, so a partially trimmed block is compacted once its old buffer holds
	// more than the retained lines.
	trimmed  bool
	evictGap int64
	// outBytes is the block's retained output bytes counted against the
	// budget: canonical line text plus embedded image payloads.
	outBytes int64
}

// DefaultHistoryBudget is how many bytes of finished command output one pane
// keeps before evicting the oldest lines: 64 MiB.
const DefaultHistoryBudget int64 = 64 << 20

// showsPicture reports whether the block's native view is a picture, which is
// what makes its raw view destructive enough to confirm first.
func (b *Block) showsPicture() bool { return b.Picture }

// MarkBinary flags the block with id as binary-captured. The engine calls it
// right after Open when the lens asked for raw bytes.
func (s *Store) MarkBinary(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	s.blocks[id].Binary = true
	s.blocks[id].rawLinesOK = false
	s.rev++
}

// BinaryRunning reports whether the currently running block is binary-captured.
// The tap reads it on every output byte, so it is cheap: a single locked load.
func (s *Store) BinaryRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur != nil && s.cur.Binary
}

// SetProgress records the running block's OSC 9;4 progress.
func (s *Store) SetProgress(id int, value float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	v := value
	s.blocks[id].Progress = &v
	s.rev++
}

// SetStateText records the running block's OSC 7501 program status.
func (s *Store) SetStateText(id int, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	s.blocks[id].StateText = text
	s.rev++
}

// AddImage records an inline picture the block with id printed. Data is copied:
// the graphics parser may reuse its buffers, while Snapshot shares the slice
// and callers must treat it as immutable, as they do Native and Raw.
func (s *Store) AddImage(id int, img Image) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	cp := img
	cp.Data = append([]byte(nil), img.Data...)
	b := &s.blocks[id]
	b.Images = append(b.Images, cp)
	if b.Exited && !b.Evicted {
		n := int64(len(cp.Data))
		b.outBytes += n
		s.historyBytes += n
		s.evictLocked()
	}
	s.rev++
}

// View reports the mode the block shows in: a manual choice wins, else the
// lens decides (native when it built a view).
// View is the block's own choice: a manual switch, else native when the lens built
// a view, else raw. It does not know about the global `command_lenses` setting;
// use Store.EffectiveView for what is actually drawn (the two disagreed before).
func (b *Block) View() ViewMode {
	if b.Mode != ViewAuto {
		return b.Mode
	}
	if b.Native != nil {
		return ViewNative
	}
	return ViewRaw
}

// EffectiveView is what the block actually shows: a manual choice always wins,
// then Terminal's `command_lenses` setting, then "native when the lens built a view".
// The renderer and the header both use this, so there is one definition.
func (s *Store) EffectiveView(b *Block) ViewMode {
	s.mu.Lock()
	on := s.lensesOn
	s.mu.Unlock()
	if b.Mode != ViewAuto {
		return b.Mode
	}
	if !on {
		return ViewRaw
	}
	if b.Native != nil {
		return ViewNative
	}
	return ViewRaw
}

// Elapsed is how long the command ran.
func (b *Block) Elapsed() time.Duration {
	if b.Started.IsZero() {
		return 0
	}
	end := b.Ended
	if end.IsZero() {
		end = time.Now()
	}
	return end.Sub(b.Started)
}

// Hooks receive what the tap sees, in order. The lens engine implements them.
type Hooks interface {
	Begin(cmd Cmd)
	Line(l Line)
	End(status int)
	OSC(code string, args []string)
}

// LineRetractor is the optional part of Hooks that can take back lines already
// delivered. A program that repaints a region with cursor-up rewrites lines the
// tap handed over as it read them; a hook that can drop them keeps a native
// view from showing every frame at once.
type LineRetractor interface {
	RetractLines(n int) bool
}

// Store keeps the blocks of one terminal and feeds the hooks.
type Store struct {
	mu     sync.Mutex
	uid    uint64
	blocks []Block
	cur    *Block
	curRaw []byte
	rev    uint64
	epoch  uint64
	nextID int
	hooks  Hooks

	// lensesOn is Terminal's `command_lenses` setting: when off, a block shows raw
	// output unless it was switched by hand (Block.Mode).
	lensesOn bool

	// pendingRaw is the block whose switch to the raw view waits for the user's
	// confirmation (see RequestRaw), or -1. A picture's raw view is binary
	// noise, so replacing the picture with it is asked about first.
	pendingRaw int

	// historyBudget and historyBudgetSet hold the history budget that applies
	// to this store's finished blocks (DefaultHistoryBudget until set), and
	// historyBytes is what they retain now. See evictLocked.
	historyBudget    int64
	historyBudgetSet bool
	historyBytes     int64
}

// storeSeq numbers the stores so their block ids never collide.
var storeSeq uint64

// NewStore makes an empty store.
func NewStore(hooks Hooks) *Store {
	storeSeq++
	return &Store{uid: storeSeq, hooks: hooks, lensesOn: true, pendingRaw: -1}
}

// LensesOn reports whether command lenses may claim new commands. When it is
// off, a recognized command is not claimed and prints cells (no .sf-block);
// blocks already on screen keep their lens, so the setting can still switch them
// between native and raw. This is Terminal's `command_lenses` setting ("Native
// command output"), whose toggle also switches blocks already on screen.
func (s *Store) LensesOn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lensesOn
}

// SetLenses turns command lenses on or off for every block that has no manual
// choice of its own.
func (s *Store) SetLenses(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lensesOn == on {
		return
	}
	s.lensesOn = on
	s.rev++
}

// Revision grows whenever the blocks change; views snapshot on change.
func (s *Store) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

// LastID is the id of the block added last, or -1 when there is none. A hook
// called from Begin sees the new block's id here.
func (s *Store) LastID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.blocks) == 0 {
		return -1
	}
	return s.blocks[len(s.blocks)-1].ID
}

// HasRunning reports whether the terminal tap currently owns an unfinished
// command block. A shell integration handshake from a child interactive shell
// uses this to retire the parent shell-launch command before the child starts
// reporting its own commands.
func (s *Store) HasRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur != nil
}

// Snapshot returns a copy of the block list. The caller may replace a Block, its
// ID/Raw/Status fields, Cmd.Args and Progress without touching the store (Args and
// Progress are deep-copied). The lens view (Native/State) and the Raw string are
// shared by design: they are immutable once written, and copying an arbitrary
// view tree on every frame would cost more than it protects.
func (s *Store) Snapshot() []Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Block, len(s.blocks))
	copy(out, s.blocks)
	// Deep-copy the mutable parts: callers may edit the copy, and a shallow copy
	// would let them change the store's command args or progress ring.
	for i := range out {
		if out[i].Cmd.Args != nil {
			args := make([]string, len(out[i].Cmd.Args))
			copy(args, out[i].Cmd.Args)
			out[i].Cmd.Args = args
		}
		if out[i].Progress != nil {
			v := *out[i].Progress
			out[i].Progress = &v
		}
	}
	return out
}

// SetNative records the lens view for the block with id.
func (s *Store) SetNative(id int, lensID string, state, native any, err error) {
	s.setNative(id, lensID, state, native, err, false)
}

// SetNativePicture is SetNative for a view that shows a picture: it also marks
// the block, so a switch to the raw view (a wall of image bytes) is confirmed
// first. The engine knows the view tree and the store does not, so the fact
// travels with the call instead of being re-derived here.
func (s *Store) SetNativePicture(id int, lensID string, state, native any, err error) {
	s.setNative(id, lensID, state, native, err, true)
}

func (s *Store) setNative(id int, lensID string, state, native any, err error, picture bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	b := &s.blocks[id]
	b.LensID = lensID
	b.State = state
	b.Native = native
	b.Picture = picture
	if err != nil {
		b.LensErr = err.Error()
	} else {
		b.LensErr = ""
	}
	s.rev++
}

// Raw is the captured output text of the block with id, or "" when there is no
// such block. For a binary-captured block, the complete raw byte stream is
// formatted on first demand and cached on the block.
func (s *Store) Raw(id int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return ""
	}
	b := &s.blocks[id]
	if b.Binary && b.Exited && b.Raw == "" && len(b.rawBytes) > 0 {
		b.Raw = FormatBinaryRawWidth(b.rawBytes, b.CaptureCols)
		b.rawBytes = nil
		s.rev++
	}
	return b.Raw
}

// PartialRaw is the output captured so far for the running block with id (the
// block's Raw until it ends), and "" for any other block.
func (s *Store) PartialRaw(id int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil || s.cur.ID != id {
		return ""
	}
	if s.cur.Binary {
		return FormatBinaryRawWidth(s.curRaw, s.cur.CaptureCols)
	}
	return string(s.curRaw)
}

// SetCaptureCols records the terminal width a command's output was captured at.
// The tap calls it when the command starts; copy and rehydration use it instead
// of the current view width.
func (s *Store) SetCaptureCols(id, cols int) {
	if cols <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	if s.blocks[id].CaptureCols == cols {
		return
	}
	s.blocks[id].CaptureCols = cols
	// The binary view is formatted at this width, so its cached lines no longer
	// describe it. A text block's lines come from the tap and do not reflow.
	if s.blocks[id].Binary {
		s.blocks[id].rawLinesOK = false
	}
	s.rev++
}

// RawText is the block's canonical output text: the program's logical lines,
// with the line break that ended the prompt row and trailing blank lines
// removed, and inner blank lines kept empty. Every copy path uses it, so the
// block's Copy button, a drag over its raw view and a transcript selection all
// put the same bytes on the clipboard.
func (s *Store) RawText(id int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return CanonicalText(s.rawTextLocked(id))
}

// RawLines is RawText split into logical lines. An empty output has no lines.
// The lines are cached per block: a running block extends the cache as its
// output arrives, and a finished one splits its text once, so drawing a long
// block does not re-normalize and re-split it on every frame.
func (s *Store) RawLines(id int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rawLinesLocked(id)
}

// rawLinesLocked returns the block's canonical lines, building the cache if the
// output changed since it was last built. The caller holds s.mu.
func (s *Store) rawLinesLocked(id int) []string {
	if id < 0 || id >= len(s.blocks) {
		return nil
	}
	b := &s.blocks[id]
	if !b.Exited {
		if s.cur == nil || s.cur.ID != id {
			return nil
		}
		if b.Binary {
			// Binary formatting wraps every byte onto the capture width, so a
			// chunk cannot be appended to it: rebuild the whole stream once per
			// change and keep that result until the stream grows again.
			if !b.rawLinesOK || b.rawLinesLen != len(s.curRaw) {
				b.rawLines = CanonicalLines(CanonicalText(FormatBinaryRawWidth(s.curRaw, b.CaptureCols)))
				b.rawLinesLen = len(s.curRaw)
				b.rawLinesOK = true
			}
			return b.rawLines
		}
		if !b.rawLinesOK {
			b.rebuildRawLines(s.curRaw)
		}
		return b.outputLines()
	}
	if b.Evicted {
		return nil
	}
	if !b.rawLinesOK {
		b.rawLines = CanonicalLines(CanonicalText(s.rawTextLocked(id)))
		b.rawLinesLen = -1
		b.rawLinesOK = true
	}
	return b.rawLines
}

// accountFinishedLocked starts charging a finished block's retained output to
// the history budget. The caller holds s.mu.
func (s *Store) accountFinishedLocked(b *Block) {
	var lines int64
	switch {
	case b.Binary && len(b.rawBytes) > 0:
		// Count the raw payload until it is formatted; materializing the lines
		// later adjusts the charge to the canonical text it becomes.
		lines = int64(len(b.rawBytes))
	case b.rawLinesOK:
		for _, line := range b.rawLines {
			lines += int64(len(line))
		}
	default:
		text := CanonicalText(b.Raw)
		lines = int64(len(text) - strings.Count(text, "\n"))
	}
	b.outBytes = lines + s.imageBytesLocked(b)
	s.historyBytes += b.outBytes
}

func (s *Store) imageBytesLocked(b *Block) int64 {
	var n int64
	for _, img := range b.Images {
		n += int64(len(img.Data))
	}
	return n
}

// evictLocked evicts the oldest retained lines (then images) of finished
// blocks until the store is within its history budget. A block with nothing
// left is marked Evicted. The caller holds s.mu.
func (s *Store) evictLocked() {
	budget := s.budgetLocked()
	if s.historyBytes <= budget {
		return
	}
	changed := false
	for i := 0; i < len(s.blocks) && s.historyBytes > budget; i++ {
		b := &s.blocks[i]
		if !b.Exited || b.Evicted || b.outBytes == 0 {
			continue
		}
		if s.evictBlockLocked(b, budget) {
			changed = true
		}
	}
	if changed {
		s.rev++
	}
}

// evictBlockLocked evicts one block's oldest lines, truncating the boundary
// line from its end when only part of it has to go, and then its images. It
// returns whether anything was evicted. The caller holds s.mu.
func (s *Store) evictBlockLocked(b *Block, budget int64) bool {
	changed := false
	linesChanged := false

	if b.outBytes > s.imageBytesLocked(b) && !b.linesReadyLocked() {
		s.materializeLinesLocked(b)
	}
	if len(b.rawLines) > 0 {
		start := 0
		for start < len(b.rawLines) && s.historyBytes > budget {
			excess := s.historyBytes - budget
			line := b.rawLines[start]
			n := int64(len(line))
			if n > excess {
				cut := len(line) - int(excess)
				if cut > 0 {
					b.rawLines[start] = line[:cut]
					s.historyBytes -= excess
					b.outBytes -= excess
					b.evictGap += excess
					changed, linesChanged = true, true
					break
				}
			}
			b.rawLines[start] = ""
			start++
			b.EvictedLines++
			s.historyBytes -= n
			b.outBytes -= n
			b.evictGap += n
			changed, linesChanged = true, true
		}
		if linesChanged {
			b.rawLines = b.rawLines[start:]
			b.rawLinesOK = true
			b.trimmed = true
			b.Raw = ""
			b.rawBytes = nil
			b.rawView = nil
			b.rawOpen = nil
			retained := b.outBytes - s.imageBytesLocked(b)
			if len(b.rawLines) == 0 || b.evictGap >= retained {
				b.compactLinesLocked()
			}
		}
	}
	// When a block has no lines left, the whole block goes, pictures and all.
	if linesChanged && len(b.rawLines) == 0 && len(b.Images) > 0 {
		for _, img := range b.Images {
			n := int64(len(img.Data))
			s.historyBytes -= n
			b.outBytes -= n
		}
		b.Images = nil
	}
	// A block that never had lines (a picture-only command) loses its oldest
	// pictures when the budget reaches it.
	if len(b.rawLines) == 0 {
		for len(b.Images) > 0 && s.historyBytes > budget {
			img := b.Images[0]
			b.Images = b.Images[1:]
			n := int64(len(img.Data))
			s.historyBytes -= n
			b.outBytes -= n
			changed = true
		}
	}
	if changed && b.outBytes <= 0 && len(b.rawLines) == 0 && len(b.Images) == 0 {
		b.Evicted = true
		b.Raw = ""
		b.rawBytes = nil
		b.rawLines = nil
		b.rawLinesOK = false
		b.trimmed = true
		b.evictGap = 0
		b.outBytes = 0
	}
	return changed
}

// linesReadyLocked reports whether a block's canonical lines are split in
// rawLines. Heavy/binary raw payloads are formatted on demand instead.
func (b *Block) linesReadyLocked() bool {
	if b.Binary && len(b.rawBytes) > 0 {
		return false
	}
	return b.rawLinesOK
}

// materializeLinesLocked formats a binary block's payload or splits a styled
// stream's text into canonical lines so lines can be evicted, adjusting the
// budget charge from the payload size to the canonical line text.
func (s *Store) materializeLinesLocked(b *Block) {
	old := b.outBytes
	if b.Binary && len(b.rawBytes) > 0 {
		b.Raw = FormatBinaryRawWidth(b.rawBytes, b.CaptureCols)
		b.rawBytes = nil
	}
	text := CanonicalText(b.Raw)
	b.rawLines = CanonicalLines(text)
	b.rawLinesOK = true
	b.rawView = nil
	lines := int64(len(text) - strings.Count(text, "\n"))
	newOut := lines + s.imageBytesLocked(b)
	s.historyBytes += newOut - old
	b.outBytes = newOut
}

// compactLinesLocked gives the retained lines a backing of their own, so the
// old output buffer (which the line substrings kept alive) can be freed once
// enough of it has been evicted.
func (b *Block) compactLinesLocked() {
	if len(b.rawLines) == 0 {
		b.rawLines = nil
		b.Raw = ""
		b.evictGap = 0
		return
	}
	b.rawLines = strings.Split(strings.Join(b.rawLines, "\n"), "\n")
	b.Raw = ""
	b.trimmed = true
	b.evictGap = 0
}

// rebuildRawLines rescans a running block's stream from scratch. A retraction
// leaves the incremental cache describing content that is no longer there, and
// the retained stream is short: a progress redraw that retracts has just
// written the lines it takes back.
func (b *Block) rebuildRawLines(raw []byte) {
	b.rawLines = b.rawLines[:0]
	b.rawOpen = b.rawOpen[:0]
	b.rawView = b.rawView[:0]
	b.rawFirstLineDone = false
	b.rawLinesOK = true
	b.scanRawLines(raw)
}

// scanRawLines folds newly arrived bytes into a running block's line cache.
// Completed lines go to rawLines; the line still being written stays in
// rawOpen, so a long line arriving in chunks is appended, never re-concatenated
// into a string.
func (b *Block) scanRawLines(chunk []byte) {
	for len(chunk) > 0 {
		i := bytes.IndexByte(chunk, '\n')
		if i < 0 {
			b.rawOpen = append(b.rawOpen, chunk...)
			return
		}
		line := chunk[:i]
		chunk = chunk[i+1:]
		full := line
		if len(b.rawOpen) > 0 {
			// The open line meets its break: append the final segment once,
			// then use the whole line.
			b.rawOpen = append(b.rawOpen, line...)
			full = b.rawOpen
			b.rawOpen = b.rawOpen[:0]
		}
		full = bytes.TrimSuffix(full, []byte("\r"))
		if !b.rawFirstLineDone {
			b.rawFirstLineDone = true
			// The break that ended the prompt row is not a line. The first
			// line is judged here, when its break arrives, so an LF and a CRLF
			// (even one split across chunks) get the same treatment.
			if len(full) == 0 {
				continue
			}
		}
		b.rawLines = append(b.rawLines, string(full))
	}
}

// outputLines is the running block's cache without the trailing blank lines
// canonical text drops. When a line is still open, blank completed lines
// before it are inner blank lines and stay. The result shares the cache's
// backing array (rawView when an open line is joined), so a caller that
// appends must copy it first (a full slice expression makes append do that).
func (b *Block) outputLines() []string {
	n := len(b.rawLines)
	if len(b.rawOpen) == 0 {
		for n > 0 && b.rawLines[n-1] == "" {
			n--
		}
		if n == 0 {
			return nil
		}
		return b.rawLines[:n:n]
	}
	b.rawView = append(b.rawView[:0], b.rawLines[:n]...)
	b.rawView = append(b.rawView, string(b.rawOpen))
	return b.rawView[:len(b.rawView):len(b.rawView)]
}

// finalizeRawLines turns the running cache into a finished block's canonical
// lines. The open line, if any, becomes the last line; trailing blank lines
// are dropped. It is O(lines), not O(bytes).
func (b *Block) finalizeRawLines() {
	if len(b.rawOpen) > 0 {
		b.rawLines = append(b.rawLines, string(b.rawOpen))
		b.rawOpen = nil
	}
	n := len(b.rawLines)
	for n > 0 && b.rawLines[n-1] == "" {
		n--
	}
	b.rawLines = b.rawLines[:n:n]
	b.rawView = nil
}

// rawTextLocked returns the block's captured text before canonical trimming.
// The caller holds s.mu.
func (s *Store) rawTextLocked(id int) string {
	if id < 0 || id >= len(s.blocks) {
		return ""
	}
	b := &s.blocks[id]
	if !b.Exited {
		if s.cur == nil || s.cur.ID != id {
			return ""
		}
		if b.Binary {
			return FormatBinaryRawWidth(s.curRaw, b.CaptureCols)
		}
		return string(s.curRaw)
	}
	if b.Evicted {
		return ""
	}
	if b.Binary && b.Raw == "" && len(b.rawBytes) > 0 {
		b.Raw = FormatBinaryRawWidth(b.rawBytes, b.CaptureCols)
		b.rawBytes = nil
		s.rev++
	}
	if b.trimmed && b.Raw == "" && len(b.rawLines) > 0 {
		b.Raw = rawFromCanonicalLines(b.rawLines)
	}
	return b.Raw
}

// rawFromCanonicalLines returns raw text whose canonical form splits into
// lines: one extra leading break keeps a leading blank line through
// CanonicalText.
func rawFromCanonicalLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	text := strings.Join(lines, "\n")
	if strings.HasPrefix(text, "\n") {
		text = "\n" + text
	}
	return text
}

// CanonicalText trims a captured block's raw text the way a terminal of the
// capture's width shows it: "\r\n" is the same line ending as "\n", the break
// that ended the prompt row is not a line, and trailing blank lines are not
// output.
func CanonicalText(raw string) string {
	raw = strings.TrimRight(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	if rest, ok := cutLeadingBreak(raw); ok {
		raw = rest
	}
	return raw
}

// CanonicalLines splits canonical block text into logical lines.
func CanonicalLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// cutLeadingBreak removes one leading line break from s.
func cutLeadingBreak(s string) (string, bool) {
	if strings.HasPrefix(s, "\n") {
		return s[1:], true
	}
	return s, false
}

// SetCmd records the normalized command on the block with id.
func (s *Store) SetCmd(id int, cmd Cmd) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	s.blocks[id].Cmd = cmd
	s.rev++
}

// SetMode records a manual native/raw choice for the block with id.
func (s *Store) SetMode(id int, mode ViewMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return
	}
	s.blocks[id].Mode = mode
	// A mode the user just made is no longer a pending switch: an accepted
	// Raw, or a switch back to Native, settles the question.
	if s.pendingRaw == id {
		s.pendingRaw = -1
	}
	s.rev++
}

// PendingRaw is the id of the block whose switch to the raw view is waiting for
// the user's confirmation, or -1 when nothing waits.
//
// The raw view of a picture block is a wall of binary, and the picture it
// replaces is the reason the block exists: `cat photo.jpg` is readable as a
// thumbnail and unreadable as bytes. The switch is offered, not taken: asking
// first keeps a stray click on the toolbar from destroying the view, and the
// confirmation names what the raw view will be so the choice is informed.
func (s *Store) PendingRaw() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingRaw
}

// RequestRaw asks for the raw view of the block with id. A block whose view is
// a picture does not switch yet: it is put aside as PendingRaw until ConfirmRaw
// or CancelRaw. Every other block switches at once, because its raw view is the
// text it printed and nothing is lost.
//
// It reports whether the switch happened right away.
func (s *Store) RequestRaw(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return false
	}
	if s.blocks[id].showsPicture() {
		s.pendingRaw = id
		s.rev++
		return false
	}
	s.blocks[id].Mode = ViewRaw
	if s.pendingRaw == id {
		s.pendingRaw = -1
	}
	s.rev++
	return true
}

// ConfirmRaw takes the pending switch to the raw view, and reports whether one
// was waiting.
func (s *Store) ConfirmRaw() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.pendingRaw
	if id < 0 || id >= len(s.blocks) {
		s.pendingRaw = -1
		return false
	}
	s.blocks[id].Mode = ViewRaw
	s.pendingRaw = -1
	s.rev++
	return true
}

// CancelRaw drops the pending switch, leaving the picture on screen.
func (s *Store) CancelRaw() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingRaw < 0 {
		return
	}
	s.pendingRaw = -1
	s.rev++
}

// Clear drops every block.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocks = nil
	s.cur = nil
	s.curRaw = nil
	s.nextID = 0
	s.pendingRaw = -1
	s.historyBytes = 0
	s.epoch++
	s.rev++
}

// HistoryBudget returns the output bytes this store keeps across its finished
// blocks.
func (s *Store) HistoryBudget() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.budgetLocked()
}

func (s *Store) budgetLocked() int64 {
	if s.historyBudgetSet {
		return s.historyBudget
	}
	return DefaultHistoryBudget
}

// SetHistoryBudget sets how many output bytes finished blocks may retain. A
// negative value restores DefaultHistoryBudget. Lowering it evicts at once.
func (s *Store) SetHistoryBudget(n int64) {
	if n < 0 {
		n = DefaultHistoryBudget
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.historyBudgetSet && s.historyBudget == n {
		return
	}
	s.historyBudget, s.historyBudgetSet = n, true
	s.evictLocked()
	s.rev++
}

// RetainedBytes reports the bytes finished blocks retain against the history
// budget: canonical output line text plus embedded image payloads.
func (s *Store) RetainedBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.historyBytes
}

// Epoch counts Clear calls. Block ids restart at zero after a Clear, so data a
// caller keeps per block id (a block's captured prompt rows, say) must be
// dropped when the epoch it was captured under no longer matches.
func (s *Store) Epoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

// UID identifies this store's run: block ids restart at zero after Clear, so the
// renderer combines the uid with the id and the block's start time to key
// per-block UI state.
func (s *Store) UID() uint64 { return s.uid }

// Block returns the block with this id, or nil. The pointer stays valid until the
// block list grows; callers that only read one field are safe (the UI mutex holds
// the render).
func (s *Store) Block(id int) *Block {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id < 0 || id >= len(s.blocks) {
		return nil
	}
	return &s.blocks[id]
}

// Begin starts a block for a command the shell reported.
func (s *Store) Begin(cmd Cmd) int {
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	// Copy the caller's Args: a shell-side slice must not be able to change a
	// block after it started (Snapshot copies it back out for the same reason).
	if cmd.Args != nil {
		args := make([]string, len(cmd.Args))
		copy(args, cmd.Args)
		cmd.Args = args
	}
	s.blocks = append(s.blocks, Block{
		ID:      id,
		Cmd:     cmd,
		Started: time.Now(),
	})
	s.cur = &s.blocks[len(s.blocks)-1]
	s.curRaw = s.curRaw[:0]
	// The empty stream is a valid, empty cache: the block is scanned as lines
	// arrive instead of being re-split when it is drawn.
	s.cur.rawLinesOK = true
	s.rev++
	h := s.hooks
	s.mu.Unlock()
	if h != nil {
		h.Begin(cmd)
	}
	return id
}

// Append adds output bytes to the running block.
func (s *Store) Append(b []byte) {
	s.mu.Lock()
	if s.cur != nil {
		s.curRaw = append(s.curRaw, b...)
		if !s.cur.Binary && s.cur.rawLinesOK {
			s.cur.scanRawLines(b)
		}
	}
	s.mu.Unlock()
}

// AddLine hands one parsed output line to the hooks and the raw buffer.
func (s *Store) AddLine(l Line) {
	s.mu.Lock()
	if s.cur == nil {
		s.mu.Unlock()
		return
	}
	s.rev++
	h := s.hooks
	s.mu.Unlock()
	if h != nil {
		h.Line(l)
	}
}

// RetractLines takes back the last n output lines of the running block. A
// program that redraws a progress region with cursor-up rewrites lines it
// already wrote, and the tap must not keep both copies. A lens that claims the
// block is told how many non-blank lines it was handed so it can drop them from
// its own state; one that cannot take them back is left with the duplicate,
// while the raw output (Raw and Copy) is still retracted.
func (s *Store) RetractLines(n int) bool {
	if n <= 0 {
		return false
	}
	s.mu.Lock()
	if s.cur == nil || s.cur.Binary {
		s.mu.Unlock()
		return false
	}
	cut := len(s.curRaw)
	for i := 0; i < n; i++ {
		if cut == 0 {
			s.mu.Unlock()
			return false
		}
		j := bytes.LastIndexByte(s.curRaw[:cut-1], '\n')
		if j < 0 {
			cut = 0
		} else {
			cut = j + 1
		}
	}
	// Blank lines never reach the lens, so it can only take back the non-blank
	// ones.
	fed := nonEmptyLines(s.curRaw[cut:])
	s.curRaw = s.curRaw[:cut]
	s.cur.retractRawLines(n, s.curRaw)
	s.rev++
	h := s.hooks
	s.mu.Unlock()
	if fed > 0 {
		if r, ok := h.(LineRetractor); ok {
			r.RetractLines(fed)
		}
	}
	return true
}

// retractRawLines drops the last n lines from a running block's cache. The
// cache is the same stream curRaw holds, split at its last newline, so the cut
// is a slice: rescanning the whole retained output on every repaint made a long
// command cost its full length per frame.
func (b *Block) retractRawLines(n int, raw []byte) {
	if !b.rawLinesOK {
		b.rebuildRawLines(raw)
		return
	}
	// The cache holds completed lines in rawLines and the line still being
	// written in rawOpen. The cut is at a line boundary, so the retracted
	// lines are the tail of that sequence.
	total := len(b.rawLines)
	if len(b.rawOpen) > 0 {
		total++
	}
	keep := total - n
	if keep < 0 || keep > len(b.rawLines) {
		b.rebuildRawLines(raw)
		return
	}
	b.rawLines = b.rawLines[:keep]
	b.rawOpen = b.rawOpen[:0]
	b.rawView = b.rawView[:0]
}

// nonEmptyLines counts the lines of b that carry text. The tap keeps a blank
// row in the raw buffer but does not hand it to the lens.
func nonEmptyLines(b []byte) int {
	n := 0
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		var line []byte
		if i < 0 {
			line, b = b, nil
		} else {
			line, b = b[:i], b[i+1:]
		}
		if len(line) > 0 {
			n++
		}
	}
	return n
}

// FixedLine offers a status row to the lens without appending it to the output.
func (s *Store) FixedLine(text string) {
	s.mu.Lock()
	running, hooks := s.cur != nil, s.hooks
	s.mu.Unlock()
	if sink, ok := hooks.(interface{ FixedLine(string) }); running && ok {
		sink.FixedLine(text)
	}
}

// binaryRawWrapCols wraps long runs of binary output that have no newlines,
// matching how a terminal wraps raw binary bytes onto screen rows.
const binaryRawWrapCols = 120

// AppendBytes hands a chunk of raw output bytes to the hooks of a binary
// block, and retains the complete raw byte stream in curRaw so switching the
// block to Raw shows every byte of the command's output like a normal terminal.
func (s *Store) AppendBytes(b []byte) {
	s.mu.Lock()
	if s.cur == nil || !s.cur.Binary {
		s.mu.Unlock()
		return
	}
	s.curRaw = append(s.curRaw, b...)
	h := s.hooks
	s.mu.Unlock()
	if h == nil {
		return
	}
	// Bytes is the binary counterpart of Line; the hooks interface predates
	// binary capture, so it is reached through a type assertion rather than a
	// new method on it.
	if be, ok := h.(interface{ Bytes([]byte) }); ok {
		be.Bytes(b)
	}
}

// End closes the running block with the program's exit status.
func (s *Store) End(status int) {
	s.mu.Lock()
	if s.cur == nil {
		s.mu.Unlock()
		return
	}
	binary := s.cur.Binary
	s.cur.Ended = time.Now()
	s.cur.Status = status
	s.cur.Exited = true
	if binary {
		// Transfer ownership of the complete raw byte slice without copying or
		// eagerly formatting: Native view stays instant, and Raw() formats the
		// entire stream on demand if the user switches to Raw or copies it.
		s.cur.rawBytes = s.curRaw
		s.curRaw = nil
		s.cur.rawLinesOK = false
		s.cur.rawOpen = nil
		s.cur.rawView = nil
	} else if bytes.IndexByte(s.curRaw, 0x1b) < 0 {
		// The tap hands over plain line text. There is no escape to strip, and
		// the incremental line cache already describes this stream: finalize
		// it instead of re-splitting the whole output on the next draw.
		s.cur.Raw = string(s.curRaw)
		if s.cur.rawLinesOK {
			s.cur.finalizeRawLines()
		} else {
			s.cur.rawOpen = nil
			s.cur.rawView = nil
		}
		s.curRaw = nil
	} else {
		s.cur.Raw = StripANSI(string(s.curRaw))
		// The cache holds the styled stream's lines, not Raw's.
		s.cur.rawLinesOK = false
		s.cur.rawOpen = nil
		s.cur.rawView = nil
		s.curRaw = nil
	}
	s.accountFinishedLocked(s.cur)
	s.cur = nil
	s.evictLocked()
	s.rev++
	h := s.hooks
	s.mu.Unlock()
	if h != nil {
		h.End(status)
	}
}

// ScreenErased reports a main-screen erase by the running command to hooks
// that use it to distinguish clear commands from informational invocations.
func (s *Store) ScreenErased() {
	if h, ok := s.hooks.(interface{ ScreenErased() }); ok {
		h.ScreenErased()
	}
}

// FormatBinaryRaw renders raw binary bytes the way a terminal prints them:
// escape sequences stripped, invalid UTF-8 bytes replaced with U+FFFD,
// non-printable C0/C1 control codes dropped (preserving newlines and tabs),
// and long newline-less runs wrapped to binaryRawWrapCols.
func FormatBinaryRaw(data []byte) string {
	return FormatBinaryRawWidth(data, binaryRawWrapCols)
}

// FormatBinaryRawWidth is FormatBinaryRaw at a captured terminal width. A
// width of zero falls back to binaryRawWrapCols.
func FormatBinaryRawWidth(data []byte, cols int) string {
	if len(data) == 0 {
		return ""
	}
	if cols <= 0 {
		cols = binaryRawWrapCols
	}
	cleaned := StripANSI(string(data))
	var b strings.Builder
	b.Grow(len(cleaned))
	col := 0
	for i := 0; i < len(cleaned); {
		r, size := utf8.DecodeRuneInString(cleaned[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			col++
		} else if r == '\n' {
			b.WriteByte('\n')
			col = 0
			continue
		} else if r == '\t' {
			b.WriteByte('\t')
			col += 4
		} else if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		} else {
			b.WriteRune(r)
			col++
		}
		if col >= cols {
			b.WriteByte('\n')
			col = 0
		}
	}
	return b.String()
}

// OSC hands a non-133 OSC to the hooks.
func (s *Store) OSC(code string, args []string) {
	s.mu.Lock()
	h := s.hooks
	s.mu.Unlock()
	if h != nil {
		h.OSC(code, args)
	}
}

// stripANSI removes escape sequences so the raw view reads as text.
func StripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c != 0x1b {
			b.WriteByte(c)
			i++
			continue
		}
		// ESC [ ... final byte in @..~
		if i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
			continue
		}
		// ESC ] ... BEL or ESC \
		if i+1 < len(s) && s[i+1] == ']' {
			j := i + 2
			for j < len(s) && s[j] != 0x07 {
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j++
					break
				}
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
			continue
		}
		// APC (ESC _), DCS (ESC P), PM (ESC ^) and SOS (ESC X) ... BEL or ESC \:
		// an inline picture's payload (Kitty graphics, Sixel) is not text and
		// must not reach a block's output.
		if i+1 < len(s) && (s[i+1] == '_' || s[i+1] == 'P' || s[i+1] == '^' || s[i+1] == 'X') {
			j := i + 2
			for j < len(s) && s[j] != 0x07 {
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j++
					break
				}
				j++
			}
			if j < len(s) {
				j++
			}
			i = j
			continue
		}
		// Two-byte escape.
		i += 2
	}
	return b.String()
}
