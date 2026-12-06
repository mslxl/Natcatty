package vt

import (
	"testing"

	"github.com/mslxl/natcatty/application/lens/model"
)

// lineHooks records the lines the tap hands the lens.
type lineHooks struct{ lines []model.Line }

func (h *lineHooks) Begin(model.Cmd)      {}
func (h *lineHooks) Line(l model.Line)    { h.lines = append(h.lines, l) }
func (h *lineHooks) End(int)              {}
func (h *lineHooks) OSC(string, []string) {}

// The tap hands the lens the block's canonical lines: the empty row the prompt
// row's break leaves is not one, and inner blank lines are skipped rather than
// handed over empty.
func TestTapHandsLensCanonicalLines(t *testing.T) {
	cases := []struct {
		name string
		out  string
		text []string // the non-empty lines handed to the lens
	}{
		{"prompt break first", "\r\nred\r\nplain\r\n", []string{"red", "plain"}},
		{"no prompt break", "red\r\nplain\r\n", []string{"red", "plain"}},
		{"blank line kept inside", "head\r\n\r\ntail\r\n", []string{"head", "tail"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hooks := &lineHooks{}
			store := model.NewStore(hooks)
			tap := New(store).WithCols(80)
			tap.Feed([]byte("\x1b]133;C;cmdline=ls\x07"))
			tap.Feed([]byte(tc.out))
			tap.Feed([]byte("\x1b]133;D;0\x07"))

			blocks := store.Snapshot()
			if len(blocks) != 1 {
				t.Fatalf("blocks = %d, want 1", len(blocks))
			}
			if len(hooks.lines) != len(tc.text) {
				t.Fatalf("lens lines = %d, want %d", len(hooks.lines), len(tc.text))
			}
			for i, l := range hooks.lines {
				if l.Text != tc.text[i] {
					t.Fatalf("line %d text = %q, want %q", i, l.Text, tc.text[i])
				}
			}
		})
	}
}
