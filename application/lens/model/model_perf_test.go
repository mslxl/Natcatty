package model

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func captureText(t *testing.T, chunks ...string) *Store {
	t.Helper()
	s := NewStore(nil)
	s.Begin(Cmd{})
	for _, chunk := range chunks {
		s.Append([]byte(chunk))
	}
	s.End(0)
	return s
}

func TestRawLinesSplitAcrossChunks(t *testing.T) {
	s := captureText(t, "first\r", "\nsecond\r\n\r\nthird")
	if got, want := strings.Join(s.RawLines(0), "|"), "first|second||third"; got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestRawLinesDropPromptBreakAndTrailingBlanks(t *testing.T) {
	s := captureText(t, "\nfoo\n", "\nbar\n\n")
	if got, want := strings.Join(s.RawLines(0), "|"), "foo||bar"; got != want {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

func TestRawLinesKeepALongOpenLine(t *testing.T) {
	var sb strings.Builder
	for range 1000 {
		sb.WriteString("0123456789")
	}
	s := captureText(t, sb.String()[:4000], sb.String()[4000:])
	lines := s.RawLines(0)
	if len(lines) != 1 || lines[0] != sb.String() {
		t.Fatalf("got %d lines, first length %d", len(lines), len(lines[0]))
	}
}

func TestRetractAfterChunkedLine(t *testing.T) {
	s := NewStore(nil)
	s.Begin(Cmd{})
	s.Append([]byte("a\nb\nc\n"))
	if !s.RetractLines(1) {
		t.Fatal("retract failed")
	}
	if got, want := strings.Join(s.RawLines(0), "|"), "a|b"; got != want {
		t.Fatalf("running lines = %q, want %q", got, want)
	}
	s.Append([]byte("d"))
	if !s.RetractLines(1) {
		t.Fatal("retract open line failed")
	}
	s.End(0)
	if got, want := strings.Join(s.RawLines(0), "|"), "a|b"; got != want {
		t.Fatalf("finished lines = %q, want %q", got, want)
	}
}

func BenchmarkCaptureShortLines(b *testing.B) {
	chunk := captureChunk(200, 80)
	b.SetBytes(int64(len(chunk)))
	for b.Loop() {
		s := NewStore(nil)
		s.Begin(Cmd{})
		s.Append(chunk)
	}
}

func BenchmarkCaptureLongLine(b *testing.B) {
	const chunkSize = 4 << 10
	const total = 4 << 20
	chunk := bytes.Repeat([]byte("x"), chunkSize)
	b.SetBytes(total)
	for b.Loop() {
		s := NewStore(nil)
		s.Begin(Cmd{})
		for range total / chunkSize {
			s.Append(chunk)
		}
		s.End(0)
	}
}

func captureChunk(lines, width int) []byte {
	var b bytes.Buffer
	for i := range lines {
		fmt.Fprintf(&b, "\x1b[32m%6d\x1b[0m  %-*s\r\n", i, width, "the quick brown fox")
	}
	return b.Bytes()
}

// BenchmarkEndOnly measures the finish step alone for a large plain output.
func BenchmarkEndOnly(b *testing.B) {
	const lines = 500_000
	chunk := plainCaptureChunk(lines)
	b.SetBytes(int64(len(chunk)))
	for b.Loop() {
		b.StopTimer()
		s := NewStore(nil)
		s.Begin(Cmd{})
		s.Append(chunk)
		b.StartTimer()
		s.End(0)
	}
}

// BenchmarkFirstRawLines measures the first draw's line lookup after End.
func BenchmarkFirstRawLines(b *testing.B) {
	const lines = 500_000
	chunk := plainCaptureChunk(lines)
	b.SetBytes(int64(len(chunk)))
	for b.Loop() {
		b.StopTimer()
		s := NewStore(nil)
		s.Begin(Cmd{})
		s.Append(chunk)
		s.End(0)
		b.StartTimer()
		if got := len(s.RawLines(0)); got != lines {
			b.Fatalf("lines = %d, want %d", got, lines)
		}
	}
}

// BenchmarkEndAndFirstLines measures the hitch when a large command finishes:
// finalizing the line cache and the first draw that asks for it.
func BenchmarkEndAndFirstLines(b *testing.B) {
	const lines = 500_000
	chunk := plainCaptureChunk(lines)
	b.SetBytes(int64(len(chunk)))
	for b.Loop() {
		b.StopTimer()
		s := NewStore(nil)
		s.Begin(Cmd{})
		s.Append(chunk)
		b.StartTimer()
		s.End(0)
		if got := len(s.RawLines(0)); got != lines {
			b.Fatalf("lines = %d, want %d", got, lines)
		}
	}
}

func plainCaptureChunk(lines int) []byte {
	var b bytes.Buffer
	for i := range lines {
		fmt.Fprintf(&b, "%6d  the quick brown fox jumps over the lazy dog %s\n", i, strings.Repeat("=", i%40))
	}
	return b.Bytes()
}
