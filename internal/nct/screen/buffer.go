// Package screen holds the nct screen state: a bounded per-Session output
// buffer and the wait rules the original Electron runtime applied to it.
//
// The buffer is independent of the visible terminal scrollback. Every wait
// scans only text after the consumed offset and only accepts matches in fresh
// output (the newest FRESH_MATCH_TAIL_SLACK bytes), except while a startup
// viewport seed is still unscanned. The package is pure Go and deterministic:
// callers supply the clock used for wait timeouts, so tests advance time
// explicitly instead of sleeping.
package screen

import (
	"regexp"
	"strings"
	"sync"
)

const (
	// DefaultBufferSize is the per-Session output bound, matching upstream's
	// 1 MiB session buffer.
	DefaultBufferSize = 1024 * 1024
	// freshMatchTailSlack is how many bytes from the end of the buffer count
	// as live terminal output.
	freshMatchTailSlack = 512
)

// MatchMode selects how a wait pattern is interpreted.
type MatchMode int

const (
	// MatchLiteralEnd treats Source as literal text and checks freshness by
	// the match end.
	MatchLiteralEnd MatchMode = iota
	// MatchRegexEnd treats Source as a regular expression and checks freshness
	// by the match end. This is the path a slash-delimited string or any
	// waitForAny element takes.
	MatchRegexEnd
	// MatchRegexStart checks freshness by the match start, after stripping
	// edge .* / .+ tokens. A RegExp near the end of a long match can still be
	// fresh.
	MatchRegexStart
)

// Pattern is one compiled-on-demand wait pattern.
type Pattern struct {
	Mode   MatchMode
	Source string
	Flags  string
}

// State is the screen size and cursor row a script sees.
type State struct {
	Rows       int
	Cols       int
	CurrentRow int
}

// Text is a getText screen read together with the refreshed screen state.
type Text struct {
	Text       string
	Rows       int
	Cols       int
	CurrentRow int
}

// preparedPattern compiles a Pattern once for a wait attempt.
type preparedPattern struct {
	mode  MatchMode
	regex *regexp.Regexp
	fresh *regexp.Regexp
}

func preparePattern(pattern Pattern) (preparedPattern, error) {
	prepared := preparedPattern{mode: pattern.Mode}
	source := pattern.Source
	if pattern.Mode == MatchLiteralEnd {
		source = regexp.QuoteMeta(pattern.Source)
	}
	compiled, err := compileRegex(source, pattern.Flags)
	if err != nil {
		return preparedPattern{}, err
	}
	prepared.regex = compiled
	if pattern.Mode == MatchRegexStart {
		prepared.fresh = freshnessRegex(pattern)
	}
	return prepared, nil
}

func preparePatterns(patterns []Pattern) ([]preparedPattern, error) {
	prepared := make([]preparedPattern, len(patterns))
	for index, pattern := range patterns {
		value, err := preparePattern(pattern)
		if err != nil {
			return nil, err
		}
		prepared[index] = value
	}
	return prepared, nil
}

// compileRegex compiles source with the JavaScript flags Go understands. The
// global and sticky flags only affect repeated matching and are ignored.
func compileRegex(source, flags string) (*regexp.Regexp, error) {
	inline := make([]byte, 0, 3)
	for _, flag := range []byte{'i', 'm', 's'} {
		if strings.IndexByte(flags, flag) >= 0 {
			inline = append(inline, flag)
		}
	}
	if len(inline) > 0 {
		source = "(?" + string(inline) + ")" + source
	}
	return regexp.Compile(source)
}

// freshnessRegex compiles the pattern with leading and trailing .* / .+
// tokens removed. It reports nil when stripping changes nothing, which means
// the whole match is the freshness unit.
func freshnessRegex(pattern Pattern) *regexp.Regexp {
	stripped := stripEdgeDotRepeats(pattern.Source)
	if stripped == "" || stripped == pattern.Source {
		return nil
	}
	compiled, err := compileRegex(stripped, pattern.Flags)
	if err != nil {
		return nil
	}
	return compiled
}

func hasUnescapedCharAt(source string, index int, char byte) bool {
	if index < 0 || index >= len(source) || source[index] != char {
		return false
	}
	backslashes := 0
	for cursor := index - 1; cursor >= 0 && source[cursor] == '\\'; cursor-- {
		backslashes++
	}
	return backslashes%2 == 0
}

// edgeDotRepeatTokenLengthAt returns the length of a .* / .+ / .*? / .+?
// token at index, or zero when there is none.
func edgeDotRepeatTokenLengthAt(source string, index int) int {
	if index < 0 || index+1 >= len(source) || source[index] != '.' {
		return 0
	}
	quantifier := source[index+1]
	if quantifier != '*' && quantifier != '+' {
		return 0
	}
	if !hasUnescapedCharAt(source, index, '.') {
		return 0
	}
	if index+2 < len(source) && source[index+2] == '?' {
		return 3
	}
	return 2
}

// stripEdgeDotRepeats mirrors the upstream freshness heuristic: edge wildcard
// repeats do not make an otherwise stale old line fresh.
func stripEdgeDotRepeats(source string) string {
	start, end := 0, len(source)
	if hasUnescapedCharAt(source, start, '^') {
		start++
	}
	if end > start && hasUnescapedCharAt(source, end-1, '$') {
		end--
	}
	for start < end {
		token := edgeDotRepeatTokenLengthAt(source, start)
		if token == 0 {
			break
		}
		start += token
	}
	for end-start >= 2 {
		if end-start >= 3 {
			if token := edgeDotRepeatTokenLengthAt(source, end-3); token == 3 {
				end -= 3
				continue
			}
		}
		if token := edgeDotRepeatTokenLengthAt(source, end-2); token == 2 {
			end -= 2
			continue
		}
		break
	}
	return source[start:end]
}

// preservedMatch is a startup-viewport shell prompt kept waitable for
// waitForPrompt until live output arrives.
type preservedMatch struct {
	textLength int
	value      string
	endOffset  int
}

// waiter is a pending wait. The buffer adjusts its boundary when a trim drops
// old bytes, so a wait started before the trim still uses an offset into the
// remaining buffer.
type waiter struct {
	boundary int
}

// Buffer is one Session's bounded output buffer. It is safe for concurrent
// use; wait loops hold the internal lock only while scanning.
type Buffer struct {
	mu      sync.Mutex
	maxSize int

	chunks      []string
	totalLength int
	scanOffset  int

	seededLength int
	hasSeeded    bool
	preserved    *preservedMatch

	changed chan struct{}
	dead    chan struct{}
	closed  bool

	waiters map[*waiter]struct{}
}

func newBuffer(maxSize int) *Buffer {
	if maxSize <= 0 {
		maxSize = DefaultBufferSize
	}
	return &Buffer{
		maxSize: maxSize,
		changed: make(chan struct{}),
		dead:    make(chan struct{}),
		waiters: map[*waiter]struct{}{},
	}
}

// Append adds live Session output. It clears any preserved startup prompt and
// wakes waiting scripts.
func (b *Buffer) Append(data string) {
	if data == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.appendLocked(data)
	b.notifyLocked()
}

// Text returns the whole retained buffer.
func (b *Buffer) Text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.textLocked()
}

// Len returns the retained byte count.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalLength
}

// Seed replaces the buffer with a startup viewport. The whole viewport stays
// waitable until consumed, while trailingFresh (bytes that arrived during the
// snapshot) stays outside the seed. A shell prompt at the viewport tail is
// preserved for waitForPrompt.
func (b *Buffer) Seed(screenText, trailingFresh, syncStartText string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	normalized := screenText
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	trailing := trimOverlappingTrailingFresh(normalized, trailingFresh, syncStartText)
	b.clearLocked()
	b.appendLocked(normalized)
	b.seededLength = b.totalLength
	b.hasSeeded = true
	b.scanOffset = 0
	for pending := range b.waiters {
		pending.boundary = 0
	}
	b.preserved = nil
	viewportText := b.textLocked()
	_, value, endOffset, matched, err := findFreshTailMatchAny(viewportText, promptPatterns())
	if trailing != "" {
		b.appendLocked(trailing)
	}
	if err == nil && matched {
		b.preserved = &preservedMatch{
			textLength: b.totalLength,
			value:      value,
			endOffset:  endOffset,
		}
	}
	b.notifyLocked()
}

// InvalidateStartupSeed consumes everything currently buffered. An automated
// send uses this so the pre-command screen cannot satisfy the next wait.
func (b *Buffer) InvalidateStartupSeed() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hasSeeded = false
	b.preserved = nil
	b.scanOffset = b.totalLength
}

// ConsumeThroughAbsolute marks output through absolute as seen without
// consuming output that arrived afterwards. sendLine uses it so a prompt that
// lands between the body and Enter stays waitable.
func (b *Buffer) ConsumeThroughAbsolute(absolute int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.hasSeeded = false
	b.preserved = nil
	capped := max(0, min(b.totalLength, absolute))
	b.scanOffset = max(b.scanOffset, capped)
}

func (b *Buffer) appendLocked(data string) {
	if data == "" {
		return
	}
	b.preserved = nil
	b.chunks = append(b.chunks, data)
	b.totalLength += len(data)
	for b.totalLength > b.maxSize && len(b.chunks) > 1 {
		removed := b.chunks[0]
		b.chunks = b.chunks[1:]
		removedLength := len(removed)
		b.totalLength -= removedLength
		b.scanOffset = max(0, b.scanOffset-removedLength)
		if b.hasSeeded {
			b.seededLength = max(0, b.seededLength-removedLength)
		}
		for pending := range b.waiters {
			pending.boundary = max(0, pending.boundary-removedLength)
		}
	}
}

func (b *Buffer) clearLocked() {
	b.chunks = nil
	b.totalLength = 0
	b.scanOffset = 0
	b.preserved = nil
	b.seededLength = 0
	b.hasSeeded = false
}

func (b *Buffer) textLocked() string {
	if len(b.chunks) == 0 {
		return ""
	}
	if len(b.chunks) == 1 {
		return b.chunks[0]
	}
	return strings.Join(b.chunks, "")
}

func (b *Buffer) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// dispose settles every pending wait and refuses future appends.
func (b *Buffer) dispose() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	close(b.dead)
	b.clearLocked()
	b.mu.Unlock()
}

func (b *Buffer) addWaiter(pending *waiter) {
	b.mu.Lock()
	b.waiters[pending] = struct{}{}
	b.mu.Unlock()
}

func (b *Buffer) removeWaiter(pending *waiter) {
	b.mu.Lock()
	delete(b.waiters, pending)
	b.mu.Unlock()
}

func (b *Buffer) changeChannel() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.changed
}

func (b *Buffer) deadChannel() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dead
}

// currentFreshBoundaryLocked is the first byte that counts as fresh for a
// generic wait. While a startup viewport is still unscanned the whole seed is
// fresh, so long bastion menus remain waitable.
func (b *Buffer) currentFreshBoundaryLocked() int {
	normal := max(b.scanOffset, b.totalLength-freshMatchTailSlack)
	if b.hasSeeded {
		if b.scanOffset < b.seededLength {
			return b.scanOffset
		}
		b.hasSeeded = false
	}
	return normal
}

// currentTailFreshBoundaryLocked is the live-tail boundary waitForPrompt uses.
// It never re-opens the still-unconsumed seeded viewport by way of the normal
// 512-byte window.
func (b *Buffer) currentTailFreshBoundaryLocked() int {
	boundary := max(b.scanOffset, b.totalLength-freshMatchTailSlack)
	if b.hasSeeded {
		if b.scanOffset >= b.seededLength {
			b.hasSeeded = false
		} else {
			boundary = max(boundary, b.seededLength)
		}
	}
	return boundary
}

func (b *Buffer) advanceLocked(amount int) {
	if amount < 0 {
		amount = 0
	}
	b.scanOffset = min(b.scanOffset+amount, b.totalLength)
	if b.preserved != nil && b.scanOffset > b.preserved.endOffset {
		b.preserved = nil
	}
	if b.hasSeeded && b.scanOffset >= b.seededLength {
		b.hasSeeded = false
	}
}

// consumeEndLocked finds the first match whose end is at or past boundary.
// Stale matches are consumed so the scan moves forward.
func (b *Buffer) consumeEndLocked(pattern preparedPattern, boundary int) *WaitResult {
	for {
		pending := b.textLocked()[b.scanOffset:]
		location := pattern.regex.FindStringIndex(pending)
		if location == nil {
			return nil
		}
		absoluteEnd := b.scanOffset + location[1]
		value := pending[location[0]:location[1]]
		if absoluteEnd >= boundary {
			b.advanceLocked(location[1])
			return &WaitResult{Value: value}
		}
		b.advanceLocked(max(location[1], 1))
	}
}

// consumeStartLocked finds the first match whose freshness start is at or past
// boundary. A match that begins before the boundary but whose stripped
// wildcard tail is fresh is returned from the fresh line boundary.
func (b *Buffer) consumeStartLocked(pattern preparedPattern, boundary int) *WaitResult {
	text := b.textLocked()
	base := b.scanOffset
	pending := text[base:]
	relative := 0
	for relative <= len(pending) {
		matched := tryRegexMatchWithEnd(pending[relative:], pattern.regex, pattern.fresh)
		if matched == nil {
			if relative > 0 {
				b.scanOffset = min(base+relative, len(text))
			}
			return nil
		}
		absoluteStart := base + relative + matched.freshStart
		matchStartAbsolute := base + relative + matched.start
		if absoluteStart >= boundary {
			value := matched.value
			if matchStartAbsolute < boundary {
				freshStart := matched.freshStart - matched.start
				lineStart := strings.LastIndex(value[:freshStart], "\n")
				valueStart := 0
				if lineStart >= 0 {
					valueStart = lineStart
				} else {
					valueStart = max(0, freshStart)
				}
				value = value[valueStart:]
			}
			b.advanceLocked(relative + matched.end)
			return &WaitResult{Value: value}
		}
		relative += max(matched.start+1, 1)
	}
	b.scanOffset = min(base+relative, len(text))
	return nil
}

// consumeAnyLocked checks each pattern in order and returns the first fresh
// match's index.
func (b *Buffer) consumeAnyLocked(patterns []preparedPattern, boundary int) *WaitResult {
	for index, pattern := range patterns {
		for {
			pending := b.textLocked()[b.scanOffset:]
			location := pattern.regex.FindStringIndex(pending)
			if location == nil {
				break
			}
			absoluteEnd := b.scanOffset + location[1]
			if absoluteEnd >= boundary {
				value := pending[location[0]:location[1]]
				b.advanceLocked(location[1])
				return &WaitResult{Index: index, Value: value}
			}
			b.advanceLocked(max(location[1], 1))
		}
	}
	return nil
}

// consumePreservedLocked consumes the startup prompt preserved by Seed. It
// also consumes the whole seeded viewport from that snapshot.
func (b *Buffer) consumePreservedLocked(patterns []Pattern) (int, bool, error) {
	if b.preserved == nil {
		return 0, false, nil
	}
	text := b.textLocked()
	if len(text) != b.preserved.textLength {
		b.preserved = nil
		return 0, false, nil
	}
	prepared, err := preparePatterns(patterns)
	if err != nil {
		return 0, false, err
	}
	index, matched, err := findMatchingPreservedTailMatch(text, prepared, *b.preserved)
	if err != nil || !matched {
		return 0, false, err
	}
	consumed := *b.preserved
	b.preserved = nil
	consumeThrough := consumed.endOffset
	if b.hasSeeded {
		consumeThrough = max(consumeThrough, b.seededLength)
	} else {
		consumeThrough = max(consumeThrough, consumed.textLength)
	}
	b.scanOffset = max(b.scanOffset, consumeThrough)
	if b.totalLength > b.scanOffset {
		b.seededLength = b.totalLength
		b.hasSeeded = true
	} else {
		b.hasSeeded = false
	}
	return index, true, nil
}

type regexMatch struct {
	value      string
	start      int
	end        int
	freshStart int
}

// tryRegexMatchWithEnd returns the first regexp match and, when a freshness
// pattern exists, the offsets of the latest stripped match inside it.
func tryRegexMatchWithEnd(text string, pattern, fresh *regexp.Regexp) *regexMatch {
	location := pattern.FindStringIndex(text)
	if location == nil {
		return nil
	}
	matched := &regexMatch{
		value:      text[location[0]:location[1]],
		start:      location[0],
		end:        location[1],
		freshStart: location[0],
	}
	if fresh != nil {
		matches := fresh.FindAllStringIndex(matched.value, -1)
		if len(matches) > 0 {
			latest := matches[len(matches)-1]
			matched.freshStart = location[0] + latest[0]
		}
	}
	return matched
}

// findFreshTailMatchAny finds the first pattern matching within the tail slack.
// It is used to preserve a startup prompt, not to satisfy a regular wait.
func findFreshTailMatchAny(text string, patterns []Pattern) (int, string, int, bool, error) {
	prepared, err := preparePatterns(patterns)
	if err != nil {
		return 0, "", 0, false, err
	}
	for index, pattern := range prepared {
		offset := 0
		for offset <= len(text) {
			location := pattern.regex.FindStringIndex(text[offset:])
			if location == nil {
				break
			}
			absoluteEnd := offset + location[1]
			if absoluteEnd >= len(text)-freshMatchTailSlack {
				return index, text[offset+location[0] : offset+location[1]], absoluteEnd, true, nil
			}
			offset = max(absoluteEnd, offset+1)
		}
	}
	return 0, "", 0, false, nil
}

// findMatchingPreservedTailMatch looks for the preserved prompt at the same
// end offset with the same text, as the upstream preserved-tail check does.
func findMatchingPreservedTailMatch(text string, patterns []preparedPattern, preserved preservedMatch) (int, bool, error) {
	for index, pattern := range patterns {
		offset := 0
		for offset <= len(text) {
			location := pattern.regex.FindStringIndex(text[offset:])
			if location == nil {
				break
			}
			absoluteEnd := offset + location[1]
			value := text[offset+location[0] : offset+location[1]]
			if absoluteEnd == preserved.endOffset && value == preserved.value {
				return index, true, nil
			}
			offset = max(absoluteEnd, offset+1)
		}
	}
	return 0, false, nil
}

// promptPatterns are the shell prompts waitForPrompt recognizes.
func promptPatterns() []Pattern {
	return []Pattern{
		{Mode: MatchLiteralEnd, Source: "# "},
		{Mode: MatchLiteralEnd, Source: "$ "},
		{Mode: MatchLiteralEnd, Source: "~# "},
		{Mode: MatchLiteralEnd, Source: "~$ "},
		{Mode: MatchLiteralEnd, Source: "% "},
		{Mode: MatchRegexEnd, Source: `(?:~[#$]\s*|@[^\n]{0,120}:[^\n]{0,120}[#$%]\s*)$`, Flags: "m"},
	}
}

var trailingBlankLines = regexp.MustCompile(`(?:[ \t]*\r?\n)*$`)

func stripTrailingBlankLines(text string) string {
	return trailingBlankLines.ReplaceAllString(text, "")
}

// trimOverlappingTrailingFresh drops any prefix of trailingFresh the startup
// viewport already shows, including partial overlapped snapshots.
func trimOverlappingTrailingFresh(viewportText, trailingFresh, syncStartText string) string {
	trailing := trailingFresh
	if trailing == "" {
		return ""
	}
	viewportCore := stripTrailingBlankLines(viewportText)
	trailingCore := stripTrailingBlankLines(trailing)
	syncCore := stripTrailingBlankLines(syncStartText)

	if syncCore != "" && viewportCore != "" &&
		(viewportCore == syncCore ||
			(len(syncCore) > len(viewportCore) && strings.HasSuffix(syncCore, viewportCore))) {
		return trailing
	}
	if strings.HasSuffix(viewportText, trailing) ||
		(trailingCore != "" && strings.HasSuffix(viewportCore, trailingCore)) {
		return ""
	}
	candidates := []string{viewportCore, viewportText}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		limit := min(len(candidate), len(trailing))
		for length := limit; length > 0; length-- {
			if !strings.HasSuffix(candidate, trailing[:length]) {
				continue
			}
			remainder := trailing[length:]
			for strings.HasPrefix(remainder, "\n") && strings.HasSuffix(viewportText, "\n") {
				remainder = remainder[1:]
			}
			return remainder
		}
	}
	return trailing
}
