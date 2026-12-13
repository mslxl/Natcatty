package nativeui

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Chunked code-editor text. An editor stores its text outside the retained
// tree: the ordinary node text cap stays 64 KiB, while one editor buffer may
// hold up to 1 MiB and is mutated through bounded ranges. Offsets are byte
// offsets into the full buffer.
const (
	// MaxEditorBytes bounds one editor's full text.
	MaxEditorBytes = 1 << 20
	// EditorChunkBytes bounds one range set, append, or read.
	EditorChunkBytes = 64 << 10
	// MaxEditorSpans, MaxEditorDiagnostics, MaxEditorFolds, and
	// MaxEditorCompletions bound the decoration collections of one editor.
	MaxEditorSpans        = 4096
	MaxEditorDiagnostics  = 1024
	MaxEditorFolds        = 1024
	MaxEditorCompletions  = 256
	MaxEditorFindMatches  = 1000
	MaxEditorQueryBytes   = 1024
	MaxEditorLabelBytes   = 256
	MaxEditorInsertBytes  = 4 << 10
	MaxEditorMessageBytes = 4 << 10
	// MaxEditorBuffers bounds how many editor buffers one view may allocate,
	// so the per-editor 1 MiB allowance cannot multiply across every node.
	MaxEditorBuffers = 64
)

// ErrEditorLimit reports a chunk, buffer, or collection above its contract
// limit.
var ErrEditorLimit = errors.New("native ui: editor limit exceeded")

// ErrEditorRange reports an offset or range outside the editor buffer.
var ErrEditorRange = errors.New("native ui: editor range is outside the buffer")

// ByteRange is one half-open byte range in an editor buffer.
type ByteRange struct {
	Start  uint32
	Length uint32
}

// End returns the exclusive end offset.
func (r ByteRange) End() uint32 { return r.Start + r.Length }

// EditorSpan is one plugin-supplied highlighting range. Token is a semantic
// syntax theme token.
type EditorSpan struct {
	Start  uint32
	Length uint32
	Token  Token
}

// DiagnosticSeverity is the closed severity vocabulary of one editor
// diagnostic.
type DiagnosticSeverity int32

const (
	DiagnosticInfo    DiagnosticSeverity = 0
	DiagnosticWarning DiagnosticSeverity = 1
	DiagnosticError   DiagnosticSeverity = 2
)

// Valid reports whether s is a declared diagnostic severity.
func (s DiagnosticSeverity) Valid() bool {
	return s >= DiagnosticInfo && s <= DiagnosticError
}

// EditorDiagnostic is one diagnostic range and its message.
type EditorDiagnostic struct {
	Start    uint32
	Length   uint32
	Severity DiagnosticSeverity
	Message  string
}

// EditorFold marks the lines hidden by one folded region, inclusive.
type EditorFold struct {
	StartLine uint32
	EndLine   uint32
}

// EditorCompletion is one plugin-supplied completion suggestion. The host
// never invents or edits completions.
type EditorCompletion struct {
	Label  string
	Insert string
	Detail string
}

// EditorState is the host-owned text and decoration state of one
// code_editor node. It is stored beside the retained tree because the text is
// far larger than one node's 64 KiB text cap. All methods are safe for the
// guest call path and the renderer to use concurrently.
type EditorState struct {
	mu sync.Mutex

	data []byte
	// dirty holds coalesced ranges changed since the plugin last read them.
	dirty []ByteRange

	spans       []EditorSpan
	diagnostics []EditorDiagnostic
	folds       []EditorFold
	completions []EditorCompletion

	caret          uint32
	selectionStart uint32
	selectionEnd   uint32

	// version counts text mutations, so the renderer can notice a plugin-side
	// change without comparing the whole buffer each frame.
	version uint64
}

// NewEditorState returns an empty editor buffer.
func NewEditorState() *EditorState { return &EditorState{} }

// Version returns a counter that increases on every text mutation. It is the
// cheap way for the renderer to detect a plugin-side edit.
func (e *EditorState) Version() uint64 {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.version
}

// Len returns the byte length of the full buffer.
func (e *EditorState) Len() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.data)
}

// Replace replaces remove bytes at offset with text. It appends when offset is
// the current end and remove is zero. The replacement text must fit one chunk,
// and the resulting buffer must fit MaxEditorBytes.
func (e *EditorState) Replace(offset, remove uint32, text string) (ByteRange, error) {
	if e == nil {
		return ByteRange{}, ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.replaceLocked(offset, remove, text)
}

// replaceLocked applies one bounded replacement. The caller holds e.mu.
func (e *EditorState) replaceLocked(offset, remove uint32, text string) (ByteRange, error) {
	if len(text) > EditorChunkBytes {
		return ByteRange{}, fmt.Errorf("%w: chunk of %d bytes exceeds %d",
			ErrEditorLimit, len(text), EditorChunkBytes)
	}
	if uint64(offset)+uint64(remove) > uint64(len(e.data)) {
		return ByteRange{}, fmt.Errorf("%w: offset %d plus %d exceeds %d",
			ErrEditorRange, offset, remove, len(e.data))
	}
	next := len(e.data) - int(remove) + len(text)
	if next > MaxEditorBytes {
		return ByteRange{}, fmt.Errorf("%w: buffer of %d bytes exceeds %d",
			ErrEditorLimit, next, MaxEditorBytes)
	}
	updated := make([]byte, 0, next)
	updated = append(updated, e.data[:offset]...)
	updated = append(updated, text...)
	updated = append(updated, e.data[offset+remove:]...)
	e.data = updated
	e.version++
	delta := int64(len(text)) - int64(remove)
	e.remapLocked(offset, remove, uint32(len(text)), delta)
	changed := ByteRange{Start: offset, Length: uint32(len(text))}
	e.addDirtyLocked(changed)
	return changed, nil
}

// Append appends one bounded text chunk.
func (e *EditorState) Append(text string) (ByteRange, error) {
	if e == nil {
		return ByteRange{}, ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.replaceLocked(uint32(len(e.data)), 0, text)
}

// Read returns at most one chunk starting at offset. A zero length asks for
// one full chunk (or what remains); a longer explicit range is rejected
// instead of silently truncated so guests discover the chunk contract.
func (e *EditorState) Read(offset, length uint32) (string, error) {
	if e == nil {
		return "", ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if offset > uint32(len(e.data)) {
		return "", fmt.Errorf("%w: offset %d exceeds %d", ErrEditorRange, offset, len(e.data))
	}
	remaining := uint32(len(e.data)) - offset
	if length == 0 || length > remaining {
		length = min(remaining, EditorChunkBytes)
	}
	if length > EditorChunkBytes {
		return "", fmt.Errorf("%w: read of %d bytes exceeds %d",
			ErrEditorLimit, length, EditorChunkBytes)
	}
	return string(e.data[offset : offset+length]), nil
}

// Text returns a copy of the full buffer for rendering and whole-document
// language analysis. Ordinary edits use Read and Replace so they never
// materialize the full document.
func (e *EditorState) Text() string {
	if e == nil {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return string(e.data)
}

// ReplaceAll replaces the whole document. It accepts up to MaxEditorBytes and
// exists for loading a document and for the renderer's own text control; the
// ABI's chunked methods use Replace and Append.
func (e *EditorState) ReplaceAll(text string) error {
	if e == nil {
		return ErrEditorRange
	}
	if len(text) > MaxEditorBytes {
		return fmt.Errorf("%w: buffer of %d bytes exceeds %d",
			ErrEditorLimit, len(text), MaxEditorBytes)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(text) == len(e.data) && string(e.data) == text {
		return nil
	}
	old := uint32(len(e.data))
	e.data = append(e.data[:0], text...)
	e.version++
	e.remapLocked(0, old, uint32(len(text)), int64(len(text))-int64(old))
	if len(text) > 0 {
		e.addDirtyLocked(ByteRange{Start: 0, Length: uint32(len(text))})
	} else if old > 0 {
		e.addDirtyLocked(ByteRange{Start: 0, Length: 0})
	}
	return nil
}

// Clear empties the buffer.
func (e *EditorState) Clear() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.data = nil
	e.version++
	e.dirty = []ByteRange{{Start: 0, Length: 0}}
	e.spans = nil
	e.diagnostics = nil
	e.folds = nil
	e.completions = nil
	e.caret, e.selectionStart, e.selectionEnd = 0, 0, 0
}

// DirtyRanges returns a copy of the coalesced changed ranges.
func (e *EditorState) DirtyRanges() []ByteRange {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]ByteRange(nil), e.dirty...)
}

// ClearDirty marks every changed range as read by the plugin.
func (e *EditorState) ClearDirty() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dirty = nil
}

// SetSelection stores the caret and selection offsets, clamped to the buffer.
func (e *EditorState) SetSelection(caret, start, end uint32) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	limit := uint32(len(e.data))
	e.caret = min(caret, limit)
	e.selectionStart = min(start, limit)
	e.selectionEnd = min(end, limit)
	if e.selectionStart > e.selectionEnd {
		e.selectionStart, e.selectionEnd = e.selectionEnd, e.selectionStart
	}
}

// Selection returns the caret and half-open selection offsets.
func (e *EditorState) Selection() (caret, start, end uint32) {
	if e == nil {
		return 0, 0, 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.caret, e.selectionStart, e.selectionEnd
}

// SetSpans replaces the plugin-supplied highlighting spans. Offsets outside
// the buffer are clamped, and a span with no remaining bytes is dropped.
func (e *EditorState) SetSpans(spans []EditorSpan) error {
	if len(spans) > MaxEditorSpans {
		return fmt.Errorf("%w: %d spans exceed %d", ErrEditorLimit, len(spans), MaxEditorSpans)
	}
	if e == nil {
		return ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	limit := uint32(len(e.data))
	e.spans = e.spans[:0]
	for _, span := range spans {
		if !span.Token.Valid() {
			return fmt.Errorf("native ui: unknown syntax token %d", span.Token)
		}
		if span.Start >= limit {
			continue
		}
		length := min(span.Length, limit-span.Start)
		if length == 0 {
			continue
		}
		e.spans = append(e.spans, EditorSpan{Start: span.Start, Length: length, Token: span.Token})
	}
	return nil
}

// Spans returns a copy of the highlighting spans.
func (e *EditorState) Spans() []EditorSpan {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]EditorSpan(nil), e.spans...)
}

// SetDiagnostics replaces the diagnostics.
func (e *EditorState) SetDiagnostics(diagnostics []EditorDiagnostic) error {
	if len(diagnostics) > MaxEditorDiagnostics {
		return fmt.Errorf("%w: %d diagnostics exceed %d",
			ErrEditorLimit, len(diagnostics), MaxEditorDiagnostics)
	}
	if e == nil {
		return ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	limit := uint32(len(e.data))
	e.diagnostics = e.diagnostics[:0]
	for _, diagnostic := range diagnostics {
		if !diagnostic.Severity.Valid() {
			return fmt.Errorf("native ui: unknown diagnostic severity %d", diagnostic.Severity)
		}
		if len(diagnostic.Message) > MaxEditorMessageBytes {
			return fmt.Errorf("%w: diagnostic message exceeds %d bytes",
				ErrEditorLimit, MaxEditorMessageBytes)
		}
		if diagnostic.Start > limit {
			continue
		}
		length := min(diagnostic.Length, limit-diagnostic.Start)
		e.diagnostics = append(e.diagnostics, EditorDiagnostic{
			Start: diagnostic.Start, Length: length,
			Severity: diagnostic.Severity, Message: diagnostic.Message,
		})
	}
	return nil
}

// Diagnostics returns a copy of the diagnostics.
func (e *EditorState) Diagnostics() []EditorDiagnostic {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]EditorDiagnostic(nil), e.diagnostics...)
}

// SetFolds replaces the folded line ranges.
func (e *EditorState) SetFolds(folds []EditorFold) error {
	if len(folds) > MaxEditorFolds {
		return fmt.Errorf("%w: %d folds exceed %d", ErrEditorLimit, len(folds), MaxEditorFolds)
	}
	if e == nil {
		return ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, fold := range folds {
		if fold.EndLine < fold.StartLine {
			return fmt.Errorf("%w: fold ends before it starts", ErrEditorRange)
		}
	}
	e.folds = append(e.folds[:0], folds...)
	return nil
}

// Folds returns a copy of the folds.
func (e *EditorState) Folds() []EditorFold {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]EditorFold(nil), e.folds...)
}

// SetCompletions replaces the completion suggestions.
func (e *EditorState) SetCompletions(completions []EditorCompletion) error {
	if len(completions) > MaxEditorCompletions {
		return fmt.Errorf("%w: %d completions exceed %d",
			ErrEditorLimit, len(completions), MaxEditorCompletions)
	}
	if e == nil {
		return ErrEditorRange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.completions = e.completions[:0]
	for _, completion := range completions {
		if len(completion.Label) > MaxEditorLabelBytes {
			return fmt.Errorf("%w: completion label exceeds %d bytes",
				ErrEditorLimit, MaxEditorLabelBytes)
		}
		if len(completion.Insert) > MaxEditorInsertBytes {
			return fmt.Errorf("%w: completion insert exceeds %d bytes",
				ErrEditorLimit, MaxEditorInsertBytes)
		}
		if len(completion.Detail) > MaxEditorMessageBytes {
			return fmt.Errorf("%w: completion detail exceeds %d bytes",
				ErrEditorLimit, MaxEditorMessageBytes)
		}
		e.completions = append(e.completions, completion)
	}
	return nil
}

// Completions returns a copy of the completions.
func (e *EditorState) Completions() []EditorCompletion {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]EditorCompletion(nil), e.completions...)
}

// Find returns exact, case-sensitive matches of query in the buffer, bounded
// by MaxEditorFindMatches. An empty query returns nothing.
func (e *EditorState) Find(query string) []ByteRange {
	if e == nil || query == "" || len(query) > MaxEditorQueryBytes {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var matches []ByteRange
	for offset := 0; offset <= len(e.data)-len(query); {
		index := strings.Index(string(e.data[offset:]), query)
		if index < 0 {
			break
		}
		matches = append(matches, ByteRange{
			Start: uint32(offset + index), Length: uint32(len(query)),
		})
		if len(matches) >= MaxEditorFindMatches {
			break
		}
		offset += index + len(query)
	}
	return matches
}

// OffsetForLine returns the byte offset where line starts, and false when the
// line is past the end of the buffer.
func (e *EditorState) OffsetForLine(line uint32) (uint32, bool) {
	if e == nil {
		return 0, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if line == 0 {
		return 0, true
	}
	current := uint32(0)
	for offset, value := range e.data {
		if value == '\n' {
			current++
			if current == line {
				return uint32(offset + 1), true
			}
		}
	}
	return 0, false
}

// LineForOffset maps a byte offset to a zero-based line and byte column.
func (e *EditorState) LineForOffset(offset uint32) (line, column uint32) {
	if e == nil {
		return 0, 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if offset > uint32(len(e.data)) {
		offset = uint32(len(e.data))
	}
	line = 0
	column = 0
	for _, value := range e.data[:offset] {
		if value == '\n' {
			line++
			column = 0
		} else {
			column++
		}
	}
	return line, column
}

// LineCount returns the number of lines, counting a trailing line start.
func (e *EditorState) LineCount() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	count := 1
	for _, value := range e.data {
		if value == '\n' {
			count++
		}
	}
	return count
}

// addDirtyLocked merges one changed range into the coalesced dirty list.
func (e *EditorState) addDirtyLocked(changed ByteRange) {
	e.dirty = append(e.dirty, changed)
	sort.Slice(e.dirty, func(i, j int) bool {
		if e.dirty[i].Start != e.dirty[j].Start {
			return e.dirty[i].Start < e.dirty[j].Start
		}
		return e.dirty[i].Length < e.dirty[j].Length
	})
	merged := e.dirty[:0]
	for _, current := range e.dirty {
		if len(merged) == 0 {
			merged = append(merged, current)
			continue
		}
		last := &merged[len(merged)-1]
		// Adjacent and insertion-point ranges merge, so a series of small
		// edits reports one dirty block.
		if current.Start <= last.End() {
			end := max(last.End(), current.End())
			last.Length = end - last.Start
			continue
		}
		merged = append(merged, current)
	}
	e.dirty = merged
}

// remapLocked shifts decorations and the caret across one replacement.
func (e *EditorState) remapLocked(offset, remove, insert uint32, delta int64) {
	e.caret = remapOffset(e.caret, offset, remove, insert, delta)
	e.selectionStart = remapOffset(e.selectionStart, offset, remove, insert, delta)
	e.selectionEnd = remapOffset(e.selectionEnd, offset, remove, insert, delta)
	if e.selectionStart > e.selectionEnd {
		e.selectionStart, e.selectionEnd = e.selectionEnd, e.selectionStart
	}
	for i, span := range e.spans {
		start, length := remapRange(span.Start, span.Length, offset, remove, insert, delta)
		e.spans[i].Start, e.spans[i].Length = start, length
	}
	for i, diagnostic := range e.diagnostics {
		start, length := remapRange(diagnostic.Start, diagnostic.Length, offset, remove, insert, delta)
		e.diagnostics[i].Start, e.diagnostics[i].Length = start, length
	}
	// Dirty ranges address the buffer the plugin will read, so they follow
	// the text when a later edit shifts it. The new range joins them through
	// addDirtyLocked, which coalesces overlaps and adjacency.
	for i, dirty := range e.dirty {
		start, length := remapRange(dirty.Start, dirty.Length, offset, remove, insert, delta)
		e.dirty[i].Start, e.dirty[i].Length = start, length
	}
}

func remapOffset(value, offset, remove, insert uint32, delta int64) uint32 {
	end := offset + remove
	switch {
	case value <= offset:
		return value
	case value >= end:
		return uint32(int64(value) + delta)
	default:
		return offset + insert
	}
}

// remapRange maps one half-open range across a replacement. A range before the
// edit is unchanged; one after it shifts; one overlapping it keeps its visible
// part on either side of the replacement, clamped into the buffer.
func remapRange(start, length, offset, remove, insert uint32, delta int64) (uint32, uint32) {
	if length == 0 {
		return remapOffset(start, offset, remove, insert, delta), 0
	}
	end := start + length
	oldEnd := offset + remove
	switch {
	case end <= offset:
		return start, length
	case start >= oldEnd:
		return uint32(int64(start) + delta), length
	default:
		newStart := start
		if start > offset {
			newStart = offset
		}
		newEnd := end
		if end > oldEnd {
			newEnd = uint32(int64(end) + delta)
		} else {
			newEnd = offset + insert
		}
		if newEnd < newStart {
			newEnd = newStart
		}
		return newStart, newEnd - newStart
	}
}
