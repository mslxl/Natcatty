package vt

import (
	"testing"

	"github.com/mslxl/natcatty/application/lens/model"
)

// lineIndexHooks records the lines the tap hands the lens.
type lineIndexHooks struct{ lines []model.Line }

func (h *lineIndexHooks) Begin(model.Cmd)      {}
func (h *lineIndexHooks) Line(l model.Line)    { h.lines = append(h.lines, l) }
func (h *lineIndexHooks) End(int)              {}
func (h *lineIndexHooks) OSC(string, []string) {}

// A lens names the output lines it built a node from by canonical index, so
// the index the tap gives each line must be its position in the block's
// canonical text — the lines RawLines returns and Copy reads. The empty row the
// prompt row's break leaves is cut from that text, so every later line's index
// is one less than the row's drained position.
func TestTapIndexesLinesAgainstTheCanonicalText(t *testing.T) {
	cases := []struct {
		name string
		out  string
		text []string // the non-empty lines handed to the lens
		idx  []int
	}{
		{"prompt break first", "\r\nred\r\nplain\r\n", []string{"red", "plain"}, []int{0, 1}},
		{"no prompt break", "red\r\nplain\r\n", []string{"red", "plain"}, []int{0, 1}},
		{"blank line kept inside", "head\r\n\r\ntail\r\n", []string{"head", "tail"}, []int{0, 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hooks := &lineIndexHooks{}
			store := model.NewStore(hooks)
			tap := New(store).WithCols(80)
			tap.Feed([]byte("\x1b]133;C;cmdline=ls\x07"))
			tap.Feed([]byte(tc.out))
			tap.Feed([]byte("\x1b]133;D;0\x07"))

			blocks := store.Snapshot()
			if len(blocks) != 1 {
				t.Fatalf("blocks = %d, want 1", len(blocks))
			}
			canonical := store.RawLines(blocks[0].ID)
			if len(hooks.lines) != len(tc.text) {
				t.Fatalf("lens lines = %d, want %d", len(hooks.lines), len(tc.text))
			}
			for i, l := range hooks.lines {
				if l.Text != tc.text[i] {
					t.Fatalf("line %d text = %q, want %q", i, l.Text, tc.text[i])
				}
				if l.Index != tc.idx[i] {
					t.Fatalf("line %q index = %d, want %d", l.Text, l.Index, tc.idx[i])
				}
				if l.Index < 0 || l.Index >= len(canonical) || canonical[l.Index] != l.Text {
					t.Fatalf("line %q index %d is out of the canonical text %q", l.Text, l.Index, canonical)
				}
			}
		})
	}
}
