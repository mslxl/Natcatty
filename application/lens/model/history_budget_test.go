package model

import (
	"strings"
	"testing"
)

func budgetStore(t *testing.T, budget int64) *Store {
	t.Helper()
	s := NewStore(nil)
	s.SetHistoryBudget(budget)
	return s
}

func addBlock(s *Store, out string) int {
	id := s.Begin(Cmd{})
	s.Append([]byte(out))
	s.End(0)
	return id
}

// The budget evicts the oldest finished block's oldest lines first, keeps
// surviving lines' indices stable, and removes a block once its lines are gone.
func TestHistoryBudgetEvictsOldestLinesFirst(t *testing.T) {
	s := budgetStore(t, 8)
	b0 := addBlock(s, "\naaaa\nbbbb\ncccc\n")
	if got := strings.Join(s.RawLines(b0), "|"); got != "bbbb|cccc" {
		t.Fatalf("block 0 lines = %q, want bbbb|cccc", got)
	}
	if got := s.Block(b0).EvictedLines; got != 1 {
		t.Fatalf("block 0 evicted lines = %d, want 1", got)
	}
	if got := s.RawText(b0); got != "bbbb\ncccc" {
		t.Fatalf("block 0 raw text = %q", got)
	}
	if got := s.RetainedBytes(); got != 8 {
		t.Fatalf("retained = %d, want 8", got)
	}

	b1 := addBlock(s, "\ndddd\n")
	if got := strings.Join(s.RawLines(b0), "|"); got != "cccc" {
		t.Fatalf("block 0 lines after block 1 = %q, want cccc", got)
	}
	if got := strings.Join(s.RawLines(b1), "|"); got != "dddd" {
		t.Fatalf("block 1 lines = %q, want dddd", got)
	}
	if got := s.RetainedBytes(); got != 8 {
		t.Fatalf("retained after block 1 = %d, want 8", got)
	}

	// Dropping block 0's last line removes the block from the transcript;
	// block 1 keeps its lines and its row index.
	s.SetHistoryBudget(4)
	if !s.Block(b0).Evicted {
		t.Fatal("block 0 was not evicted after its last line went")
	}
	if s.RawText(b0) != "" || s.RawLines(b0) != nil {
		t.Fatalf("an evicted block still has text: %q %q", s.RawText(b0), s.RawLines(b0))
	}
	if got := strings.Join(s.RawLines(b1), "|"); got != "dddd" {
		t.Fatalf("block 1 lines = %q, want dddd", got)
	}
	if got := s.Block(b1).EvictedLines; got != 0 {
		t.Fatalf("block 1 evicted lines = %d, want 0", got)
	}

	s.SetHistoryBudget(0)
	if !s.Block(b1).Evicted || s.RetainedBytes() != 0 {
		t.Fatalf("budget 0 left block 1 retained=%d evicted=%v", s.RetainedBytes(), s.Block(b1).Evicted)
	}
}

// A single line larger than the remaining budget is truncated from its end,
// keeping its prefix; repeated lowering can shorten it further or drop it.
func TestHistoryBudgetTruncatesLongLine(t *testing.T) {
	s := budgetStore(t, 5)
	id := addBlock(s, "\nabcdefghij\n")
	if got := s.RawLines(id); len(got) != 1 || got[0] != "abcde" {
		t.Fatalf("lines = %q, want [abcde]", got)
	}
	if got := s.RetainedBytes(); got != 5 {
		t.Fatalf("retained = %d, want 5", got)
	}
	if s.Block(id).EvictedLines != 0 {
		t.Fatal("a truncated line must keep its index")
	}

	s.SetHistoryBudget(2)
	if got := s.RawText(id); got != "ab" {
		t.Fatalf("raw text = %q, want ab", got)
	}
	s.SetHistoryBudget(0)
	if !s.Block(id).Evicted || s.RawText(id) != "" {
		t.Fatalf("block not evicted at budget 0: evicted=%v raw=%q", s.Block(id).Evicted, s.RawText(id))
	}
}

// A block's canonical text round-trips through rawFromCanonicalLines even
// when it starts with blank lines, and an inner blank line stays after trim.
func TestHistoryBudgetKeepsBlankLines(t *testing.T) {
	if got := CanonicalText(rawFromCanonicalLines([]string{"", "", "foo", "bar"})); got != "\n\nfoo\nbar" {
		t.Fatalf("round trip = %q, want \\n\\nfoo\\nbar", got)
	}
	s := budgetStore(t, 100)
	id := addBlock(s, "\nfoo\n\nbar\n")
	if got := strings.Join(s.RawLines(id), "|"); got != "foo||bar" {
		t.Fatalf("lines = %q, want foo||bar", got)
	}
	// Shorten the first line; the inner blank line and row indices stay.
	s.SetHistoryBudget(int64(len("fo") + len("bar")))
	if got := strings.Join(s.RawLines(id), "|"); got != "fo||bar" {
		t.Fatalf("lines after trim = %q, want fo||bar", got)
	}
	if got := s.RawText(id); got != "fo\n\nbar" {
		t.Fatalf("raw text after trim = %q", got)
	}
}

// Pictures count against the budget: a block with lines keeps its pictures
// while any line remains; once its lines are gone the whole block goes.
func TestHistoryBudgetCountsAndEvictsImages(t *testing.T) {
	s := budgetStore(t, 100)
	id := s.Begin(Cmd{})
	s.Append([]byte("\naaaa\nbbbb\n"))
	s.AddImage(id, Image{Data: []byte("123456")})
	s.End(0)
	if got := s.RetainedBytes(); got != 4+4+6 {
		t.Fatalf("retained = %d, want 14", got)
	}
	// Drop only the first line: the block keeps its second line and picture.
	s.SetHistoryBudget(10)
	if got := s.RetainedBytes(); got != 10 {
		t.Fatalf("retained = %d, want 10", got)
	}
	if len(s.Block(id).Images) != 1 {
		t.Fatal("picture was evicted while a line remained")
	}
	if got := strings.Join(s.RawLines(id), "|"); got != "bbbb" {
		t.Fatalf("lines = %q, want bbbb", got)
	}
	// Dropping the last line removes the whole block, picture included.
	s.SetHistoryBudget(4)
	if !s.Block(id).Evicted || len(s.Block(id).Images) != 0 || s.RetainedBytes() != 0 {
		t.Fatalf("block not fully evicted: evicted=%v images=%d retained=%d",
			s.Block(id).Evicted, len(s.Block(id).Images), s.RetainedBytes())
	}
}

// A binary block counts its payload until formatted, then its canonical text;
// eviction truncates it the same way.
func TestHistoryBudgetBinaryBlock(t *testing.T) {
	s := budgetStore(t, 100)
	id := s.Begin(Cmd{})
	s.MarkBinary(id)
	s.Append([]byte("abcdefghij"))
	s.End(0)
	if got := s.RetainedBytes(); got != 10 {
		t.Fatalf("binary retained = %d, want 10", got)
	}
	s.SetHistoryBudget(4)
	if got := s.RawText(id); got != "abcd" {
		t.Fatalf("binary raw text = %q, want abcd", got)
	}
	if got := s.RetainedBytes(); got != 4 {
		t.Fatalf("binary retained after trim = %d, want 4", got)
	}
}

// The running block is not counted or evicted; it is charged when it ends.
func TestHistoryBudgetLeavesRunningBlockAlone(t *testing.T) {
	s := budgetStore(t, 4)
	id := addBlock(s, "\nzzzz\n")
	if s.Block(id).Evicted {
		t.Fatal("old block was evicted before it had to be")
	}
	s.Begin(Cmd{})
	s.Append([]byte("\nrunning output that is long\n"))
	if strings.Join(s.RawLines(s.LastID()), "|") == "" {
		t.Fatal("running block output disappeared")
	}
	if got := s.RetainedBytes(); got != 4 {
		t.Fatalf("running output was charged to the budget: retained=%d", got)
	}
	if s.Block(id).Evicted {
		t.Fatal("old block was evicted while the new one was still running")
	}
	s.End(0)
	if !s.Block(id).Evicted {
		t.Fatal("old block was not evicted when the new block ended")
	}
	if got := s.RetainedBytes(); got != 4 {
		t.Fatalf("retained after End = %d, want 4", got)
	}
	if got := s.RawText(s.LastID()); got != "runn" {
		t.Fatalf("truncated running block text = %q, want runn", got)
	}
}

// Clear drops the blocks and the retained byte count immediately; the budget
// setting itself survives.
func TestHistoryBudgetClearFreesRetainedBytes(t *testing.T) {
	s := budgetStore(t, 1<<20)
	addBlock(s, "\n"+strings.Repeat("x", 1000)+"\n")
	if s.RetainedBytes() == 0 {
		t.Fatal("nothing was retained before Clear")
	}
	s.Clear()
	if s.RetainedBytes() != 0 || len(s.blocks) != 0 {
		t.Fatalf("Clear left retained=%d blocks=%d", s.RetainedBytes(), len(s.blocks))
	}
	if s.HistoryBudget() != 1<<20 {
		t.Fatalf("budget changed to %d after Clear", s.HistoryBudget())
	}
}

// A transcript of a million lines stays within the configured budget even
// while it is produced.
func TestHistoryBudgetMillionLinesStaysUnderBudget(t *testing.T) {
	const budget = 1 << 20 // 1 MiB
	s := budgetStore(t, budget)
	line := "0123456789abcdefghijklmnopqrstuvwxyz 0123456789\n"
	var out strings.Builder
	for block := 0; block < 1000; block++ {
		out.Reset()
		out.WriteString("\n")
		for i := 0; i < 1000; i++ {
			out.WriteString(line)
		}
		s.Begin(Cmd{})
		s.Append([]byte(out.String()))
		s.End(0)
		if got := s.RetainedBytes(); got > budget {
			t.Fatalf("after %d blocks retained = %d, over budget %d", block+1, got, budget)
		}
	}
	if got := s.RetainedBytes(); got == 0 || got > budget {
		t.Fatalf("final retained = %d, budget %d", got, budget)
	}
}

func BenchmarkHistoryBudgetMillionLines(b *testing.B) {
	line := "0123456789abcdefghijklmnopqrstuvwxyz 0123456789\n"
	var out strings.Builder
	out.Grow(len(line)*1000 + 1)
	for {
		out.WriteString("\n")
		for i := 0; i < 1000; i++ {
			out.WriteString(line)
		}
		break
	}
	block := []byte(out.String())
	b.ReportAllocs()
	for b.Loop() {
		s := NewStore(nil)
		s.SetHistoryBudget(8 << 20)
		for i := 0; i < 1000; i++ {
			s.Begin(Cmd{})
			s.Append(block)
			s.End(0)
		}
		if got := s.RetainedBytes(); got > 8<<20 {
			b.Fatalf("retained %d over budget", got)
		}
		b.ReportMetric(float64(s.RetainedBytes()), "retained-B")
	}
}
