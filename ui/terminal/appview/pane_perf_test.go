package appview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/terminal"
)

func perfTerminal(b *testing.B, lines int) *terminal.Terminal {
	b.Helper()
	term, err := terminal.New(terminal.Options{Conn: newNopConn(), Scrollback: 10 << 20})
	if err != nil {
		b.Skip(err)
	}
	var sb strings.Builder
	for i := range lines {
		fmt.Fprintf(&sb, "\x1b[32m%6d\x1b[0m  the quick brown fox jumps over the lazy dog %s\r\n", i, strings.Repeat("=", i%40))
	}
	term.Feed([]byte(sb.String()))
	return term
}

// BenchmarkScreenFrameLongScrollback measures a steady replay of a pane whose
// scrollback holds 200k lines. The tail replay must not depend on that length.
func BenchmarkScreenFrameLongScrollback(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	size := Size{Cols: 200, Rows: 50}
	b.ResetTimer()
	for b.Loop() {
		_ = ScreenFrame(term, size, false)
	}
}

// BenchmarkFrameCacheSteady measures the Pane's cached path: no terminal
// change, so the last replay is returned as-is.
func BenchmarkFrameCacheSteady(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	size := Size{Cols: 200, Rows: 50}
	var cache FrameCache
	_ = cache.Frame(term, size, false, Cursor{}, nil)
	b.ResetTimer()
	for b.Loop() {
		_ = cache.Frame(term, size, false, Cursor{}, nil)
	}
}

// BenchmarkFrameCacheSteadyFreshTheme is the real Pane key: every frame gets a
// newly allocated theme pointer, so the cache must compare the theme by value.
func BenchmarkFrameCacheSteadyFreshTheme(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	size := Size{Cols: 200, Rows: 50}
	var cache FrameCache
	base := terminal.Theme{Background: ui.Hex("#101010")}
	_ = cache.Frame(term, size, false, Cursor{}, &base)
	b.ResetTimer()
	for b.Loop() {
		theme := base
		_ = cache.Frame(term, size, false, Cursor{}, &theme)
	}
}

// BenchmarkFrameCacheAfterOutput measures the Pane's cached path after a
// write, which is what a streaming program causes every frame.
func BenchmarkFrameCacheAfterOutput(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	size := Size{Cols: 200, Rows: 50}
	var cache FrameCache
	b.ResetTimer()
	for b.Loop() {
		term.Feed([]byte("x"))
		_ = cache.Frame(term, size, false, Cursor{}, nil)
	}
}

// BenchmarkFrameCacheResize measures the cached path at two sizes.
func BenchmarkFrameCacheResize(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	sizes := []Size{{Cols: 200, Rows: 50}, {Cols: 120, Rows: 40}}
	var cache FrameCache
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		_ = cache.Frame(term, sizes[i%2], false, Cursor{}, nil)
	}
}

// BenchmarkScreenFrameAfterOutput measures the replay after a write, which is
// what a streaming program causes every frame.
func BenchmarkScreenFrameAfterOutput(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	size := Size{Cols: 200, Rows: 50}
	b.ResetTimer()
	for b.Loop() {
		term.Feed([]byte("x"))
		_ = ScreenFrame(term, size, false)
	}
}

// BenchmarkScreenFrameResize measures the replay at two sizes. It does not
// include the terminal's own reflow of its scrollback, which Resize performs.
func BenchmarkScreenFrameResize(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	sizes := []Size{{Cols: 200, Rows: 50}, {Cols: 120, Rows: 40}}
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		_ = ScreenFrame(term, sizes[i%2], false)
	}
}

// BenchmarkTerminalResizeLongScrollback measures the emulator's reflow, the
// cost a live resize pays before the pane replays its tail.
func BenchmarkTerminalResizeLongScrollback(b *testing.B) {
	term := perfTerminal(b, 200_000)
	defer term.Close()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			term.Resize(120, 40)
		} else {
			term.Resize(200, 50)
		}
	}
}
