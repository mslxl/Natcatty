// Package trigger scans a Session's terminal output for onOutput automation
// patterns.
//
// The scanner is deliberately independent of the script runtime and of the
// wait buffer: it consumes a scripted output feed, filters it the way the
// original Electron app did, windows it so a large burst cannot stall the read
// loop, and reports only matches on fresh text. Callers commit a chosen match
// so the same output never fires twice.
package trigger

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Defaults mirror the original output-trigger windowing rules.
const (
	// DefaultChunkSize is how many new bytes one matching step consumes.
	DefaultChunkSize = 32 << 10
	// DefaultBudget bounds the time one Flush may spend matching. Leftover
	// bytes stay pending for the next flush.
	DefaultBudget = 4 * time.Millisecond
	// DefaultOverlap keeps the last bytes of a scanned chunk in the next scan
	// window, so a pattern split across a chunk boundary still matches.
	DefaultOverlap = 64
	// DefaultPendingCap bounds unscanned output. Older bytes are dropped; a
	// drop suppresses matching for that window.
	DefaultPendingCap = 512 << 10
)

// Config overrides scanner limits. Zero values take the defaults.
type Config struct {
	ChunkSize  int
	Budget     time.Duration
	Overlap    int
	PendingCap int
}

func (c Config) normalized() Config {
	if c.ChunkSize <= 0 {
		c.ChunkSize = DefaultChunkSize
	}
	if c.Budget <= 0 {
		c.Budget = DefaultBudget
	}
	if c.Overlap <= 0 {
		c.Overlap = DefaultOverlap
	}
	if c.PendingCap <= 0 {
		c.PendingCap = DefaultPendingCap
	}
	return c
}

// Pattern is one applicable script: its stable id and compiled trigger
// expression.
type Pattern struct {
	ScriptID string
	Regex    *regexp.Regexp
}

// Match is one fresh pattern occurrence. Start and End are absolute offsets in
// the post-filter output stream, so a caller can remember End.
type Match struct {
	ScriptID string
	Start    int64
	End      int64
}

// Scanner filters and windows one Session's output. It is not safe for
// concurrent use; the coordinator guards it.
type Scanner struct {
	cfg     Config
	screen  screenModes
	echo    echoSuppressor
	pending []byte
	// base is the absolute offset of pending[0].
	base int64
	// scanned is how many leading pending bytes were already scanned. The
	// remainder is fresh for the next Flush.
	scanned int
	// overflow suppresses matching after bytes were dropped from the pending
	// buffer. In an alternate-screen app it lasts until the app leaves it.
	overflow bool
	lastEnd  map[string]int64
}

// New returns a Scanner with cfg applied.
func New(cfg Config) *Scanner {
	return &Scanner{cfg: cfg.normalized(), lastEnd: map[string]int64{}}
}

// NoteInput records local keystrokes so their echo can be stripped from the
// output before matching. It is the only way the scanner distinguishes a
// user's own keypress echo from server output.
func (s *Scanner) NoteInput(data []byte) {
	s.echo.note(data)
}

// Feed adds one server output chunk. The chunk is filtered and either queued
// for matching or consumed when an alternate-screen app or an overflow window
// suppresses scanning.
func (s *Scanner) Feed(data []byte) {
	if len(data) == 0 {
		return
	}
	wasAlt := s.screen.alt
	s.screen.feed(data)
	clean := s.echo.strip(data)
	if wasAlt || s.screen.alt {
		// The chunk that enters or leaves the alternate screen is treated as
		// suppressed output; only the rolling overlap survives.
		s.overflow = false
		s.append(clean)
		s.consumeToOverlap()
		return
	}
	s.append(clean)
	if s.overflow {
		s.consumeToOverlap()
	}
}

// Flush scans at most cfg.Budget worth of pending output and returns fresh
// matches in pattern order. It does not consume a match; the caller commits the
// one it launches with Commit.
func (s *Scanner) Flush(patterns []Pattern, now func() time.Time) []Match {
	if s.screen.alt || s.overflow {
		s.consumeToOverlap()
		if !s.screen.alt {
			s.overflow = false
		}
		return nil
	}
	if now == nil {
		now = time.Now
	}
	start := now()
	var matches []Match
	reported := map[string]int64{}
	for s.scanned < len(s.pending) {
		if now().Sub(start) >= s.cfg.Budget {
			break
		}
		end := s.scanned + s.cfg.ChunkSize
		if end > len(s.pending) {
			end = len(s.pending)
		}
		window := s.pending[:end]
		// Anything ending at or before minEnd was visible to an earlier scan;
		// only matches that end in the fresh part are new.
		minEnd := s.base + int64(s.scanned)
		for _, pattern := range patterns {
			if pattern.Regex == nil {
				continue
			}
			for _, loc := range pattern.Regex.FindAllIndex(window, -1) {
				matchEnd := s.base + int64(loc[1])
				if matchEnd <= minEnd {
					continue
				}
				if last, ok := reported[pattern.ScriptID]; ok && matchEnd <= last {
					continue
				}
				if last, ok := s.lastEnd[pattern.ScriptID]; ok && matchEnd <= last {
					continue
				}
				reported[pattern.ScriptID] = matchEnd
				matches = append(matches, Match{
					ScriptID: pattern.ScriptID,
					Start:    s.base + int64(loc[0]),
					End:      matchEnd,
				})
			}
		}
		s.scanned = end
		s.dropScanned()
	}
	return matches
}

// Commit records a launched match so overlapping scans never report it again.
func (s *Scanner) Commit(scriptID string, end int64) {
	if end <= s.lastEnd[scriptID] {
		return
	}
	s.lastEnd[scriptID] = end
}

// ResetMatches forgets every script's last match end. The coordinator calls it
// when the Session's Host or applicable script set changes.
func (s *Scanner) ResetMatches() {
	s.lastEnd = map[string]int64{}
}

// HasUnscanned reports whether fresh bytes remain for a later flush.
func (s *Scanner) HasUnscanned() bool {
	return s.scanned < len(s.pending)
}

// altScreen reports whether the output stream is inside an alternate-screen
// application.
func (s *Scanner) altScreen() bool { return s.screen.alt }

// overflowed reports whether an overflow window is suppressing matching.
func (s *Scanner) overflowed() bool { return s.overflow }

func (s *Scanner) append(data []byte) {
	if len(data) == 0 {
		return
	}
	s.pending = append(s.pending, data...)
	if len(s.pending) <= s.cfg.PendingCap {
		return
	}
	drop := len(s.pending) - s.cfg.PendingCap
	if drop > s.scanned {
		// Bytes that never reached a scan window were lost.
		s.overflow = true
	}
	s.pending = s.pending[drop:]
	s.base += int64(drop)
	s.scanned -= drop
	if s.scanned < 0 {
		s.scanned = 0
	}
}

// consumeToOverlap discards suppressed output but keeps the rolling overlap,
// exactly as the original did so a later fresh match can still straddle the
// suppression boundary.
func (s *Scanner) consumeToOverlap() {
	if len(s.pending) <= s.cfg.Overlap {
		s.scanned = len(s.pending)
		return
	}
	drop := len(s.pending) - s.cfg.Overlap
	s.pending = s.pending[drop:]
	s.base += int64(drop)
	s.scanned = len(s.pending)
}

// dropScanned trims everything except the overlap after a matching step.
func (s *Scanner) dropScanned() {
	drop := s.scanned - s.cfg.Overlap
	if drop <= 0 {
		return
	}
	s.pending = s.pending[drop:]
	s.base += int64(drop)
	s.scanned -= drop
}

// screenModes tracks DEC private modes 47, 1047, and 1049. The parser is a
// small state machine so a sequence split across output chunks still works.
type screenModes struct {
	state  int
	params []byte
	alt    bool
}

const (
	screenGround = iota
	screenEsc
	screenCSI
	screenOSC
	screenOSCEsc
	screenString
	screenStringEsc
)

func (m *screenModes) feed(data []byte) {
	for _, b := range data {
		switch m.state {
		case screenGround:
			if b == 0x1b {
				m.state = screenEsc
			}
		case screenEsc:
			switch b {
			case '[':
				m.state = screenCSI
				m.params = m.params[:0]
			case ']':
				m.state = screenOSC
			case 'P', '^', '_':
				m.state = screenString
			default:
				m.state = screenGround
			}
		case screenCSI:
			if b >= 0x40 && b <= 0x7e {
				if b == 'h' || b == 'l' {
					m.setAlt(m.params, b == 'h')
				}
				m.state = screenGround
			} else if len(m.params) < 32 {
				m.params = append(m.params, b)
			}
		case screenOSC:
			if b == 0x07 {
				m.state = screenGround
			} else if b == 0x1b {
				m.state = screenOSCEsc
			}
		case screenOSCEsc:
			if b == '\\' {
				m.state = screenGround
			} else {
				m.state = screenOSC
			}
		case screenString:
			if b == 0x1b {
				m.state = screenStringEsc
			}
		case screenStringEsc:
			if b == '\\' {
				m.state = screenGround
			} else {
				m.state = screenString
			}
		}
	}
}

func (m *screenModes) setAlt(params []byte, on bool) {
	value := strings.TrimPrefix(string(params), "?")
	if value == "" {
		return
	}
	for _, field := range strings.Split(value, ";") {
		mode, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil {
			continue
		}
		switch mode {
		case 47, 1047, 1049:
			m.alt = on
		}
	}
}

// echoSuppressor removes recently typed keystrokes from the head of the output
// stream. Remote echoes arrive immediately after input, so a prefix match is
// enough and avoids mistaking unrelated server output for echo.
type echoSuppressor struct {
	pending []byte
}

const echoPendingLimit = 4 << 10

func (e *echoSuppressor) note(data []byte) {
	if len(data) == 0 {
		return
	}
	e.pending = append(e.pending, data...)
	if len(e.pending) > echoPendingLimit {
		copied := append([]byte(nil), e.pending[len(e.pending)-echoPendingLimit:]...)
		e.pending = copied
	}
}

func (e *echoSuppressor) strip(out []byte) []byte {
	for len(e.pending) > 0 && len(out) > 0 {
		inputUsed, outputUsed, complete := echoPrefix(e.pending, out)
		if outputUsed == 0 {
			break
		}
		if !complete && outputUsed < len(out) {
			// The echo diverged before either side ended: leave real output
			// alone rather than eating it.
			break
		}
		e.pending = e.pending[inputUsed:]
		out = out[outputUsed:]
		if !complete {
			break
		}
	}
	return out
}

// echoPrefix compares a pending input prefix with output, treating CR and LF as
// interchangeable line endings. It returns consumed input and output bytes and
// whether the whole pending buffer was consumed.
func echoPrefix(pending, out []byte) (int, int, bool) {
	inputIndex, outputIndex := 0, 0
	for inputIndex < len(pending) && outputIndex < len(out) {
		input, output := pending[inputIndex], out[outputIndex]
		switch {
		case input == output:
			inputIndex++
			outputIndex++
		case input == '\r' && output == '\n':
			inputIndex++
			outputIndex++
		case input == '\n' && output == '\r':
			inputIndex++
			if outputIndex+1 < len(out) && out[outputIndex+1] == '\n' {
				outputIndex += 2
			} else {
				outputIndex++
			}
		case input == '\r' && output == '\r' && outputIndex+1 < len(out) &&
			out[outputIndex+1] == '\n' && (inputIndex+1 >= len(pending) ||
			pending[inputIndex+1] != '\n'):
			inputIndex++
			outputIndex += 2
		default:
			return inputIndex, outputIndex, false
		}
	}
	return inputIndex, outputIndex, inputIndex == len(pending)
}
