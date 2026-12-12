package appview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
	"github.com/mslxl/natcatty/ui/terminal/transcript"
)

// A press on anything inside the Pane — a block's Copy button, its footer, a
// link — is reported to the caller before the handlers decide what it does.
// The Session reads that on the next frame and hands the keyboard back when the
// press left it on something that takes no text, so typing never dies in a
// block. The controls here take the keyboard when pressed, so the report is the
// only thing the caller has to go on.
func TestAPressInsideThePaneIsReportedToTheCaller(t *testing.T) {
	for _, tc := range []struct {
		name   string
		native lens.Node
		click  string
		hover  bool
	}{
		{name: "copy", native: lens.T("beta rendered"), click: "Copy the raw output", hover: true},
		{name: "footer", native: lens.T("beta rendered"), click: "exit 0"},
		{name: "link", native: lens.Markdown{Text: "see [label](https://example.com) here"}, click: "label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := model.NewStore(nil)
			id := store.Begin(model.Cmd{Line: "lens", Typed: "lens"})
			store.Append([]byte("\nbeta-one\n"))
			store.End(0)
			store.SetNative(id, "test", nil, tc.native, nil)

			_, term := newProbeTerm(t, "PS> ", false)
			eng := lens.NewEngine()
			eng.Attach(store)
			var scroll ui.ScrollState
			var follow Follow
			var tr transcript.Selection
			pressed := false
			tester := ui.NewTester(func(c *ui.Context) {
				Pane(c, store, eng, term, Size{Cols: 40, Rows: 8}, nil, &scroll, &follow,
					nil, Bell{Col: -1, Row: -1}, Tail{PromptRowKnown: true}, Cursor{}, nil,
					Hooks{Key: "probe", Focus: true, Transcript: &tr,
						Pressed: &pressed}, func(string) {})
			}, 900, 400)
			tester.Frame()

			if tc.hover {
				if el, ok := tester.Find("beta rendered"); ok {
					tester.Move(el.X+el.W/2, el.Y+el.H/2)
					tester.Frame()
				}
			}
			el, ok := tester.Find(tc.click)
			if !ok {
				t.Fatalf("%q is not drawn: %q", tc.click, tester.Texts())
			}
			pressed = false
			tester.ClickAt(el.X+el.W/2, el.Y+el.H/2)
			tester.Frame()
			if !pressed {
				t.Fatalf("the press on %q was not reported", tc.click)
			}
		})
	}
}
