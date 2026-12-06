package blockview

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/application/lens/lens"
	"github.com/mslxl/natcatty/application/lens/model"
)

// focusBlockStore builds one finished block with a native view, the shape
// that carries both the Copy button and the Native/Raw switch.
func focusBlockStore(t *testing.T) (*model.Store, *model.Block) {
	t.Helper()
	store := model.NewStore(nil)
	store.Begin(model.Cmd{Line: "cmd", Typed: "cmd"})
	store.Append([]byte("\nline1\n"))
	store.End(0)
	blocks := store.Snapshot()
	b := &blocks[0]
	b.LensID = "test"
	b.Native = lens.T("rendered view")
	return store, b
}

// Only an input takes the keyboard: the block's Copy button and Native/Raw
// switch are pointer and assistive-technology controls, so Tab passes over
// them while they stay in the accessibility tree as a button and radios.
func TestBlockControlsAreNotInTheFocusOrder(t *testing.T) {
	store, b := focusBlockStore(t)
	render := func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			ui.Button(c, "before").AutoFocus()
			RenderCommand(c, store, nil, b, ui.Rect{}, func(string) {}, nil)
			ui.Button(c, "after")
		})
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()
	if !tester.Focused("before") {
		t.Fatalf("the frame's first control did not take focus: %q", tester.Texts())
	}
	// The hover bar is only interactive while the card is hovered, so put the
	// pointer on the block first: with its controls focusable it would become
	// a run of Tab stops right there.
	body, ok := tester.Find("rendered view")
	if !ok {
		t.Fatalf("the native view is not drawn: %q", tester.Texts())
	}
	tester.Move(body.X+body.W/2, body.Y+body.H/2)
	tester.Frame()
	tester.Frame()

	tester.Key(0, ui.KeyTab)
	tester.Frame()
	if !tester.Focused("after") {
		t.Fatalf("Tab stopped in the block instead of reaching the next control: %q", tester.Texts())
	}
	if tester.Focused("Native") || tester.Focused("Raw") {
		t.Fatal("the Native/Raw switch took keyboard focus")
	}

	copyNode, ok := tester.AccessByRole(ui.RoleButton, "Copy the raw output")
	if !ok {
		t.Fatalf("the Copy button is not in the accessibility tree: %+v", tester.AccessAll())
	}
	if copyNode.Focusable {
		t.Error("the Copy button is focusable")
	}
	for _, name := range []string{"Native", "Raw"} {
		node, ok := tester.AccessByRole(ui.RoleRadio, name)
		if !ok {
			t.Fatalf("the %s switch is not in the accessibility tree: %+v", name, tester.AccessAll())
		}
		if node.Focusable {
			t.Errorf("the %s switch is focusable", name)
		}
		if want := name == "Native"; node.Checked != want {
			t.Errorf("the %s switch says checked=%v, want %v", name, node.Checked, want)
		}
	}
}

// The controls take no keyboard focus, but a pointer press still switches the
// view and copies the raw output. Their press action for assistive technology
// comes from the click handler, not from focus (ui.Element's accessibility
// API adds ActionPress to any clickable element).
func TestBlockControlsPressByPointerWithoutFocus(t *testing.T) {
	store, b := focusBlockStore(t)
	var copied string
	render := func(c *ui.Context) {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			RenderCommand(c, store, nil, b, ui.Rect{}, func(s string) { copied = s }, nil)
		})
	}
	tester := ui.NewTester(render, 600, 400)
	tester.Frame()
	tester.Frame()

	body, ok := tester.Find("rendered view")
	if !ok {
		t.Fatalf("the native view is not drawn: %q", tester.Texts())
	}
	// The hover bar is mounted on every frame but takes the pointer only while
	// the card is hovered.
	tester.Move(body.X+body.W/2, body.Y+body.H/2)
	tester.Frame()
	tester.Frame()

	raw, ok := tester.Find("Raw")
	if !ok {
		t.Fatalf("the Raw switch is not drawn: %q", tester.Texts())
	}
	tester.Move(raw.X+raw.W/2, raw.Y+raw.H/2)
	tester.Frame()
	tester.ClickAt(raw.X+raw.W/2, raw.Y+raw.H/2)
	tester.Frame()
	tester.Frame()
	blocks := store.Snapshot()
	if got := store.EffectiveView(&blocks[0]); got != model.ViewRaw {
		t.Fatalf("a press on Raw left the view %v, want ViewRaw", got)
	}

	native, ok := tester.Find("Native")
	if !ok {
		t.Fatalf("the Native switch is not drawn after the switch to Raw: %q", tester.Texts())
	}
	tester.Move(native.X+native.W/2, native.Y+native.H/2)
	tester.Frame()
	tester.ClickAt(native.X+native.W/2, native.Y+native.H/2)
	tester.Frame()
	tester.Frame()
	blocks = store.Snapshot()
	if got := store.EffectiveView(&blocks[0]); got != model.ViewNative {
		t.Fatalf("a press on Native left the view %v, want ViewNative", got)
	}

	copyNode, ok := tester.AccessByRole(ui.RoleButton, "Copy the raw output")
	if !ok {
		t.Fatalf("the Copy button is not in the accessibility tree: %+v", tester.AccessAll())
	}
	tester.Move(copyNode.Bounds.X+copyNode.Bounds.W/2, copyNode.Bounds.Y+copyNode.Bounds.H/2)
	tester.Frame()
	tester.ClickAt(copyNode.Bounds.X+copyNode.Bounds.W/2, copyNode.Bounds.Y+copyNode.Bounds.H/2)
	tester.Frame()
	if copied != "line1" {
		t.Fatalf("a press on Copy copied %q, want %q", copied, "line1")
	}
}
