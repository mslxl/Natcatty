package trigger

import (
	"regexp"
	"testing"
	"time"
)

func pattern(t *testing.T, id, expression string) Pattern {
	t.Helper()
	compiled, err := regexp.Compile(expression)
	if err != nil {
		t.Fatalf("compile %q: %v", expression, err)
	}
	return Pattern{ScriptID: id, Regex: compiled}
}

func fixedClock() func() time.Time {
	now := time.Unix(1000, 0)
	return func() time.Time { return now }
}

func advancingClock() func() time.Time {
	base := time.Unix(1000, 0)
	calls := 0
	return func() time.Time {
		calls++
		return base.Add(time.Duration(calls) * time.Millisecond)
	}
}

func feedString(s *Scanner, value string) {
	s.Feed([]byte(value))
}

func TestScannerReportsFreshMatchOnce(t *testing.T) {
	scanner := New(Config{})
	ready := pattern(t, "script-1", "READY")

	feedString(scanner, "READY\n")
	matches := scanner.Flush([]Pattern{ready}, fixedClock())
	if len(matches) != 1 {
		t.Fatalf("matches = %#v; want one", matches)
	}
	if matches[0].ScriptID != "script-1" || matches[0].Start != 0 || matches[0].End != 5 {
		t.Fatalf("match = %#v", matches[0])
	}
	scanner.Commit(matches[0].ScriptID, matches[0].End)

	if again := scanner.Flush([]Pattern{ready}, fixedClock()); len(again) != 0 {
		t.Fatalf("a second flush without output matched %#v", again)
	}

	feedString(scanner, "xREADY")
	next := scanner.Flush([]Pattern{ready}, fixedClock())
	if len(next) != 1 || next[0].End != 12 {
		t.Fatalf("fresh occurrence = %#v; want one ending at 12", next)
	}
}

func TestScannerOverlapFindsMatchSplitAcrossChunks(t *testing.T) {
	scanner := New(Config{ChunkSize: 8, Overlap: 4, Budget: time.Hour})
	ready := pattern(t, "script-1", "READY")

	feedString(scanner, "1234567READY\n")
	matches := scanner.Flush([]Pattern{ready}, fixedClock())
	if len(matches) != 1 {
		t.Fatalf("matches = %#v; want one", matches)
	}
	if matches[0].Start != 7 || matches[0].End != 12 {
		t.Fatalf("match = %#v; want offsets 7..12", matches[0])
	}
}

func TestScannerDoesNotRefireMatchSeenInOverlap(t *testing.T) {
	scanner := New(Config{ChunkSize: 8, Overlap: 8, Budget: time.Hour})
	ready := pattern(t, "script-1", "READY")

	feedString(scanner, "READY")
	first := scanner.Flush([]Pattern{ready}, fixedClock())
	if len(first) != 1 {
		t.Fatalf("first flush = %#v", first)
	}
	scanner.Commit(first[0].ScriptID, first[0].End)

	feedString(scanner, "X")
	if repeated := scanner.Flush([]Pattern{ready}, fixedClock()); len(repeated) != 0 {
		t.Fatalf("overlap re-fired %#v", repeated)
	}
}

func TestScannerBudgetLeavesWorkForLater(t *testing.T) {
	scanner := New(Config{ChunkSize: 4, Overlap: 1, Budget: 4 * time.Millisecond})
	ready := pattern(t, "script-1", "NEVER")

	feedString(scanner, "0123456789abcdef0123456789abcdef")
	now := advancingClock()
	if matches := scanner.Flush([]Pattern{ready}, now); len(matches) != 0 {
		t.Fatalf("unexpected matches %#v", matches)
	}
	if !scanner.HasUnscanned() {
		t.Fatal("a 4 ms budget consumed the whole pending window")
	}
	for attempts := 0; scanner.HasUnscanned(); attempts++ {
		if attempts > 100 {
			t.Fatal("scanner never drained its pending window")
		}
		scanner.Flush([]Pattern{ready}, now)
	}
}

func TestScannerPendingCapSuppressesThenRecovers(t *testing.T) {
	exact := New(Config{PendingCap: 16, Overlap: 4, ChunkSize: 8, Budget: time.Hour})
	feedString(exact, "0123456789abcdef")
	if exact.overflowed() {
		t.Fatal("filling exactly to the cap reported overflow")
	}

	scanner := New(Config{PendingCap: 16, Overlap: 4, ChunkSize: 8, Budget: time.Hour})
	ready := pattern(t, "script-1", "READY")
	feedString(scanner, "0123456789abcdefg")
	if !scanner.overflowed() {
		t.Fatal("exceeding the pending cap did not suppress scanning")
	}
	if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 0 {
		t.Fatalf("overflow window matched %#v", matches)
	}
	if scanner.overflowed() {
		t.Fatal("overflow outside the alternate screen did not clear")
	}

	feedString(scanner, "READY")
	matches := scanner.Flush([]Pattern{ready}, fixedClock())
	if len(matches) != 1 {
		t.Fatalf("after overflow matches = %#v; want one", matches)
	}
}

func TestScannerSuppressesAlternateScreen(t *testing.T) {
	for _, mode := range []string{"47", "1047", "1049"} {
		t.Run(mode, func(t *testing.T) {
			scanner := New(Config{})
			ready := pattern(t, "script-1", "READY")
			feedString(scanner, "\x1b[?"+mode+"hREADY")
			if !scanner.altScreen() {
				t.Fatalf("mode %s did not enter the alternate screen", mode)
			}
			if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 0 {
				t.Fatalf("alternate-screen output matched %#v", matches)
			}
			feedString(scanner, "\x1b[?"+mode+"l")
			if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 0 {
				t.Fatalf("exit chunk matched %#v", matches)
			}
			feedString(scanner, "READY")
			if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 1 {
				t.Fatalf("post-exit matches = %#v; want one", matches)
			}
		})
	}
}

func TestScannerTracksAlternateScreenAcrossChunks(t *testing.T) {
	scanner := New(Config{})
	ready := pattern(t, "script-1", "READY")
	feedString(scanner, "\x1b[?10")
	feedString(scanner, "49h")
	feedString(scanner, "READY")
	if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 0 {
		t.Fatalf("split enter sequence matched %#v", matches)
	}
	feedString(scanner, "\x1b[?1049l")
	feedString(scanner, "READY")
	if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 1 {
		t.Fatalf("after split exit matches = %#v; want one", matches)
	}
}

func TestScannerStripsLocalKeystrokeEcho(t *testing.T) {
	scanner := New(Config{})
	ready := pattern(t, "script-1", "READY")

	scanner.NoteInput([]byte("READY\r"))
	feedString(scanner, "READY\r\n")
	if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 0 {
		t.Fatalf("keystroke echo matched %#v", matches)
	}

	feedString(scanner, "READY\n")
	if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 1 {
		t.Fatalf("server output matches = %#v; want one", matches)
	}
}

func TestScannerStripsEchoSplitAcrossOutputChunks(t *testing.T) {
	scanner := New(Config{})
	ready := pattern(t, "script-1", "READY")

	scanner.NoteInput([]byte("READY"))
	feedString(scanner, "REA")
	feedString(scanner, "DY")
	if matches := scanner.Flush([]Pattern{ready}, fixedClock()); len(matches) != 0 {
		t.Fatalf("split echo matched %#v", matches)
	}
}

func TestScannerIgnoresNilPatterns(t *testing.T) {
	scanner := New(Config{})
	feedString(scanner, "READY")
	if matches := scanner.Flush([]Pattern{{ScriptID: "script-1"}}, fixedClock()); len(matches) != 0 {
		t.Fatalf("nil regex matched %#v", matches)
	}
}
