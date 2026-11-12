package pluginview_test

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	"github.com/mslxl/natcatty/ui/pluginview"
)

// editorSession adds the per-node editor buffers the code editor renders
// from to the recording session.
type editorSession struct {
	*fakeSession
	editors map[domainnativeui.NodeID]*domainnativeui.EditorState
}

func newEditorSession(t *testing.T, batch domainnativeui.Batch) *editorSession {
	t.Helper()
	return &editorSession{
		fakeSession: newFakeSession(buildTree(t, batch)),
		editors:     make(map[domainnativeui.NodeID]*domainnativeui.EditorState),
	}
}

func (s *editorSession) RenderEditor(id domainnativeui.NodeID) *domainnativeui.EditorState {
	state := s.editors[id]
	if state == nil {
		state = domainnativeui.NewEditorState()
		s.editors[id] = state
	}
	return state
}

// editorTree is a root column with one code editor labelled Source.
func editorTree(extra ...domainnativeui.Op) domainnativeui.Batch {
	ops := []domainnativeui.Op{
		create(1, domainnativeui.NodeContainer),
		create(2, domainnativeui.NodeCodeEditor),
		prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
		children(1, 2),
		text(2, "seed"),
		label(2, "Source"),
	}
	return domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops:  append(ops, extra...),
	}
}

// TestCodeEditorMirrorsUserAndPluginText drives one user edit through the
// session buffer, then replaces the plugin text and types again. The first
// frame must not round-trip the plugin buffer, and a plugin-side reset must
// not be reported as a user input.
func TestCodeEditorMirrorsUserAndPluginText(t *testing.T) {
	batch := editorTree(
		prop(2, domainnativeui.PropLanguage, domainnativeui.StringValue("plain")),
		prop(2, domainnativeui.PropTabSize, domainnativeui.IntValue(4)),
		prop(2, domainnativeui.PropCaret, domainnativeui.IntValue(5)),
	)
	session := newEditorSession(t, batch)
	editor := session.RenderEditor(2)
	if err := editor.ReplaceAll("alpha\nbeta\n"); err != nil {
		t.Fatalf("seed editor: %v", err)
	}
	editor.ClearDirty()
	seeded := editor.Version()

	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 480, 400)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("Source") {
		t.Fatalf("the editor is not in the frame: %v", tt.Texts())
	}
	if got, want := editor.Version(), seeded; got != want {
		t.Fatalf("the first frame rewrote the plugin buffer: version %d, want %d", got, want)
	}
	if got := editor.Text(); got != "alpha\nbeta\n" {
		t.Fatalf("text after the first frame = %q", got)
	}
	if dirty := editor.DirtyRanges(); len(dirty) != 0 {
		t.Fatalf("the first frame dirtied the plugin buffer: %+v", dirty)
	}

	// The declared caret sits between "alpha" and the newline.
	tt.Type("y")
	tt.Frame()
	inputs := session.eventsOf(domainnativeui.EventInput)
	if len(inputs) != 1 || inputs[0].Node != domainnativeui.IDFromNode(2) ||
		inputs[0].Index != 5 || inputs[0].Text != "y" {
		t.Fatalf("typing queued %+v", inputs)
	}
	if got := editor.Text(); got != "alphay\nbeta\n" {
		t.Fatalf("typed text = %q", got)
	}
	if dirty := editor.DirtyRanges(); len(dirty) != 1 || dirty[0].Start != 5 || dirty[0].Length != 1 {
		t.Fatalf("typed dirty ranges = %+v", dirty)
	}

	// A plugin-side reset replaces the buffer without reporting an input.
	if err := editor.ReplaceAll("restored\n"); err != nil {
		t.Fatalf("reset editor: %v", err)
	}
	editor.ClearDirty()
	tt.Frame()
	if inputs := session.eventsOf(domainnativeui.EventInput); len(inputs) != 1 {
		t.Fatalf("a plugin-side reset queued %+v", inputs)
	}
	if got := editor.Text(); got != "restored\n" {
		t.Fatalf("text after the reset = %q", got)
	}

	// The declared caret was re-applied to the reset buffer, so typing lands
	// at the same byte offset.
	tt.Type("z")
	tt.Frame()
	inputs = session.eventsOf(domainnativeui.EventInput)
	if len(inputs) != 2 || inputs[1].Index != 5 || inputs[1].Text != "z" {
		t.Fatalf("typing after the reset queued %+v", inputs)
	}
	if got := editor.Text(); got != "restozred\n" {
		t.Fatalf("text after typing on the reset buffer = %q", got)
	}
}

// TestCodeEditorForwardsEditorChords focuses the editor and checks that the
// standard find and copy chords reach the plugin as typed events.
func TestCodeEditorForwardsEditorChords(t *testing.T) {
	session := newEditorSession(t, editorTree(
		prop(2, domainnativeui.PropCaret, domainnativeui.IntValue(0)),
	))
	if err := session.RenderEditor(2).ReplaceAll("alpha beta"); err != nil {
		t.Fatalf("seed editor: %v", err)
	}
	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 480, 400)
	tt.Frame()
	tt.Frame()

	if err := tt.Click("Source"); err != nil {
		t.Fatalf("focus the editor: %v", err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	copies := session.eventsOf(domainnativeui.EventCopy)
	if len(copies) != 1 || copies[0].Node != domainnativeui.IDFromNode(2) {
		t.Fatalf("copy chord events = %+v", copies)
	}

	// The find chord carries the key and modifiers; the editor's find bar
	// follows with the query it seeded from the buffer.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	finds := session.eventsOf(domainnativeui.EventFind)
	if len(finds) == 0 || finds[0].Node != domainnativeui.IDFromNode(2) ||
		finds[0].Key == 0 || finds[0].Mods == 0 {
		t.Fatalf("find chord events = %+v", finds)
	}
}

// TestCodeEditorRoundTripsOneMiBAndRejectsOverflow fills the full editor
// buffer, replaces the selected first byte, and then attempts an insertion
// past the cap. The over-limit edit must be dropped, and a plugin-side reset
// must shrink the buffer back.
func TestCodeEditorRoundTripsOneMiBAndRejectsOverflow(t *testing.T) {
	batch := editorTree(
		prop(2, domainnativeui.PropSelectionFrom, domainnativeui.IntValue(0)),
		prop(2, domainnativeui.PropSelectionTo, domainnativeui.IntValue(1)),
	)
	session := newEditorSession(t, batch)
	editor := session.RenderEditor(2)
	content := strings.Repeat(strings.Repeat("a", 63)+"\n", domainnativeui.MaxEditorBytes/64)
	if len(content) != domainnativeui.MaxEditorBytes {
		t.Fatalf("fixture is %d bytes, want %d", len(content), domainnativeui.MaxEditorBytes)
	}
	if err := editor.ReplaceAll(content); err != nil {
		t.Fatalf("fill editor: %v", err)
	}
	editor.ClearDirty()
	seeded := editor.Version()

	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 640, 480)
	tt.Frame()
	tt.Frame()

	if got := editor.Version(); got != seeded {
		t.Fatalf("the first frame rewrote the 1 MiB buffer: version %d, want %d", got, seeded)
	}
	if dirty := editor.DirtyRanges(); len(dirty) != 0 {
		t.Fatalf("the first frame dirtied the 1 MiB buffer: %+v", dirty)
	}
	if inputs := session.eventsOf(domainnativeui.EventInput); len(inputs) != 0 {
		t.Fatalf("the first frame reported inputs: %+v", inputs)
	}

	// Replacing the selected byte keeps the buffer at exactly the cap, so the
	// edit is accepted and reported.
	tt.Type("b")
	tt.Frame()
	inputs := session.eventsOf(domainnativeui.EventInput)
	if len(inputs) != 1 || inputs[0].Index != 0 || inputs[0].Text != "b" {
		t.Fatalf("the length-neutral edit queued %+v", inputs)
	}
	if got := editor.Len(); got != domainnativeui.MaxEditorBytes {
		t.Fatalf("buffer length after the edit = %d", got)
	}
	text := editor.Text()
	if text[0] != 'b' {
		t.Fatalf("the first byte after the edit = %q", text[:1])
	}
	if dirty := editor.DirtyRanges(); len(dirty) != 1 || dirty[0].Start != 0 || dirty[0].Length != 1 {
		t.Fatalf("dirty ranges after the edit = %+v", dirty)
	}

	// Moving the caret to the end and typing there would exceed the cap. The
	// renderer puts its buffer back instead of corrupting the plugin's copy,
	// and reports nothing.
	tree := session.Tree()
	if _, err := tree.Apply(domainnativeui.Batch{Ops: []domainnativeui.Op{
		prop(2, domainnativeui.PropCaret, domainnativeui.IntValue(domainnativeui.MaxEditorBytes)),
		prop(2, domainnativeui.PropSelectionFrom, domainnativeui.IntValue(domainnativeui.MaxEditorBytes)),
		prop(2, domainnativeui.PropSelectionTo, domainnativeui.IntValue(domainnativeui.MaxEditorBytes)),
	}}, &resolver{}); err != nil {
		t.Fatalf("caret patch: %v", err)
	}
	editor.ClearDirty()
	tt.Frame()
	tt.Type("z")
	tt.Frame()
	if inputs := session.eventsOf(domainnativeui.EventInput); len(inputs) != 1 {
		t.Fatalf("the over-limit edit was reported: %+v", inputs)
	}
	if got := editor.Len(); got != domainnativeui.MaxEditorBytes {
		t.Fatalf("buffer length after the over-limit edit = %d", got)
	}
	if text := editor.Text(); strings.Contains(text, "z") || text[0] != 'b' {
		t.Fatalf("the over-limit edit changed the plugin buffer")
	}

	// A plugin-side reset replaces the oversized buffer without reporting an
	// input and stays put across frames.
	if err := editor.ReplaceAll("restored\n"); err != nil {
		t.Fatalf("reset editor: %v", err)
	}
	editor.ClearDirty()
	tt.Frame()
	tt.Frame()
	if got := editor.Text(); got != "restored\n" {
		t.Fatalf("text after the reset = %q", got)
	}
	if inputs := session.eventsOf(domainnativeui.EventInput); len(inputs) != 1 {
		t.Fatalf("the reset reported an input: %+v", inputs)
	}
}

// TestCodeEditorRejectsAnOversizedPasteAtomically proves a user edit that
// would overflow the buffer over several chunks is refused before the first
// chunk lands, so the plugin never sees a partial paste.
func TestCodeEditorRejectsAnOversizedPasteAtomically(t *testing.T) {
	session := newEditorSession(t, editorTree())
	editor := session.RenderEditor(2)
	base := strings.Repeat("a", domainnativeui.MaxEditorBytes-3*domainnativeui.EditorChunkBytes)
	if err := editor.ReplaceAll(base); err != nil {
		t.Fatalf("fill editor: %v", err)
	}
	editor.ClearDirty()

	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 640, 480)
	tt.Frame()
	tt.Frame()

	paste := strings.Repeat("b", 4*domainnativeui.EditorChunkBytes)
	tt.Type(paste)
	tt.Frame()
	if inputs := session.eventsOf(domainnativeui.EventInput); len(inputs) != 0 {
		t.Fatalf("the oversized paste was reported: %+v", inputs)
	}
	if text := editor.Text(); text != base {
		t.Fatalf("the oversized paste changed the plugin buffer: %d bytes", len(text))
	}

	// The renderer put its own text back, so an ordinary edit after the
	// refusal still reaches the plugin.
	tt.Type("c")
	tt.Frame()
	inputs := session.eventsOf(domainnativeui.EventInput)
	if len(inputs) != 1 || inputs[0].Text != "c" {
		t.Fatalf("the edit after the refusal queued %+v", inputs)
	}
	if got := editor.Len(); got != len(base)+1 {
		t.Fatalf("buffer length after the follow-up edit = %d, want %d", got, len(base)+1)
	}
}

// richTabsTree is a root column with rich tabs over two items.
func richTabsTree() domainnativeui.Batch {
	return domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops: []domainnativeui.Op{
			create(1, domainnativeui.NodeContainer),
			create(2, domainnativeui.NodeTabs),
			create(3, domainnativeui.NodeTabItem),
			create(4, domainnativeui.NodeTabItem),
			prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
			children(1, 2),
			label(2, "Pages"),
			prop(2, domainnativeui.PropSelected, domainnativeui.IntValue(0)),
			children(2, 3, 4),
			text(3, "Alpha"),
			prop(3, domainnativeui.PropDirty, domainnativeui.BoolValue(true)),
			prop(3, domainnativeui.PropClosable, domainnativeui.BoolValue(true)),
			text(4, "Beta"),
		},
	}
}

// TestRichTabsReportChangeCloseAndReorder covers labels, the dirty marker,
// the close affordance, tab changes, and drag reordering.
func TestRichTabsReportChangeCloseAndReorder(t *testing.T) {
	session := newFakeSession(buildTree(t, richTabsTree()))
	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 480, 200)
	tt.Frame()

	for _, want := range []string{"Alpha", "Beta", "•", "Close Tab"} {
		if !tt.HasText(want) {
			t.Fatalf("missing tab text %q in %v", want, tt.Texts())
		}
	}

	if err := tt.Click("Beta"); err != nil {
		t.Fatalf("click Beta: %v", err)
	}
	tt.Frame()
	changes := session.eventsOf(domainnativeui.EventChange)
	if len(changes) != 1 || changes[0].Node != domainnativeui.IDFromNode(2) || changes[0].Index != 1 {
		t.Fatalf("tab change events = %+v", changes)
	}

	// Only Alpha is closable, so the single close affordance belongs to it.
	if err := tt.Click("Close Tab"); err != nil {
		t.Fatalf("click close: %v", err)
	}
	tt.Frame()
	closes := session.eventsOf(domainnativeui.EventClose)
	if len(closes) != 1 || closes[0].Node != domainnativeui.IDFromNode(2) ||
		closes[0].Index != 0 || closes[0].Text != "Alpha" {
		t.Fatalf("tab close events = %+v", closes)
	}

	// Dragging Beta onto Alpha reports the source index and the target tab.
	alpha, ok := tt.Find("Alpha")
	if !ok {
		t.Fatalf("Alpha is not in the frame: %v", tt.Texts())
	}
	beta, ok := tt.Find("Beta")
	if !ok {
		t.Fatalf("Beta is not in the frame: %v", tt.Texts())
	}
	startX, startY := beta.X+beta.W/2, beta.Y+beta.H/2
	endX, endY := alpha.X+alpha.W/2, alpha.Y+alpha.H/2
	tt.Press(startX, startY)
	tt.Move(startX-10, startY)
	tt.Move(endX, endY)
	tt.Frame()
	tt.Release(endX, endY)
	tt.Frame()
	reorders := session.eventsOf(domainnativeui.EventReorder)
	if len(reorders) != 1 || reorders[0].Node != domainnativeui.IDFromNode(2) ||
		reorders[0].Index != 1 || reorders[0].Width != 0 ||
		reorders[0].Text != "Alpha" ||
		reorders[0].Related != domainnativeui.IDFromNode(3) {
		t.Fatalf("tab reorder events = %+v", reorders)
	}
}

// TestRichTabsScrollToOverflowedTabs puts more tabs in the row than fit and
// scrolls sideways to choose the last one.
func TestRichTabsScrollToOverflowedTabs(t *testing.T) {
	ops := []domainnativeui.Op{
		create(1, domainnativeui.NodeContainer),
		create(2, domainnativeui.NodeTabs),
		prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
		children(1, 2),
		label(2, "Pages"),
		prop(2, domainnativeui.PropSelected, domainnativeui.IntValue(0)),
	}
	var items []domainnativeui.NodeID
	for index := 0; index < 8; index++ {
		id := domainnativeui.NodeID(3 + index)
		items = append(items, id)
		ops = append(ops,
			create(id, domainnativeui.NodeTabItem),
			text(id, "Tab "+string(rune('1'+index))),
		)
	}
	ops = append(ops, children(2, items...))
	batch := domainnativeui.Batch{Root: domainnativeui.IDFromNode(1), Ops: ops}

	session := newFakeSession(buildTree(t, batch))
	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 240, 120)
	tt.Frame()

	first, ok := tt.Find("Tab 1")
	if !ok {
		t.Fatalf("the first tab is not in the frame: %v", tt.Texts())
	}
	tt.Scroll(first.X+first.W/2, first.Y+first.H/2, 600, 0)
	tt.Frame()

	last, ok := tt.Find("Tab 8")
	if !ok {
		t.Fatalf("the last tab is not in the frame: %v", tt.Texts())
	}
	if last.X < 0 || last.X+last.W > 240 {
		t.Fatalf("the last tab is still outside the viewport: %+v", last)
	}
	if err := tt.Click("Tab 8"); err != nil {
		t.Fatalf("click the overflowed tab: %v", err)
	}
	tt.Frame()
	changes := session.eventsOf(domainnativeui.EventChange)
	if len(changes) != 1 || changes[0].Node != domainnativeui.IDFromNode(2) || changes[0].Index != 7 {
		t.Fatalf("overflowed tab change events = %+v", changes)
	}
}

// popupTree is a root column with an Actions button, one popup anchored to
// it (or modal), and Copy, a separator, Paste, and a disabled Delete.
func popupTree(modal bool) domainnativeui.Batch {
	ops := []domainnativeui.Op{
		create(1, domainnativeui.NodeContainer),
		create(2, domainnativeui.NodeButton),
		create(3, domainnativeui.NodePopup),
		create(4, domainnativeui.NodePopupItem),
		create(5, domainnativeui.NodePopupItem),
		create(6, domainnativeui.NodePopupItem),
		create(7, domainnativeui.NodePopupItem),
		prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
		children(1, 2, 3),
		label(2, "Actions"),
		label(3, "Actions menu"),
		children(3, 4, 5, 6, 7),
		text(4, "Copy"),
		text(6, "Paste"),
		text(7, "Delete"),
		prop(7, domainnativeui.PropDisabled, domainnativeui.BoolValue(true)),
	}
	if modal {
		ops = append(ops, prop(3, domainnativeui.PropModal, domainnativeui.BoolValue(true)))
	} else {
		ops = append(ops,
			prop(3, domainnativeui.PropAnchor, domainnativeui.RefValue(domainnativeui.IDFromNode(2))))
	}
	return domainnativeui.Batch{Root: domainnativeui.IDFromNode(1), Ops: ops}
}

// TestPopupTrapsFocusAndCommitsItems opens an anchored popup, moves between
// its enabled items with the keys without leaving the panel, ignores a
// disabled item, and reports the committed item.
func TestPopupTrapsFocusAndCommitsItems(t *testing.T) {
	session := newFakeSession(buildTree(t, popupTree(false)))
	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 480, 400)
	tt.Frame()

	if !tt.HasText("Copy") || !tt.HasText("Paste") || !tt.HasText("Delete") {
		t.Fatalf("the popup items are not in the frame: %v", tt.Texts())
	}
	if !tt.Focused("Copy") {
		t.Fatal("the first enabled item did not take the focus")
	}
	if tt.Focused("Actions") {
		t.Fatal("the anchor kept the focus over the popup")
	}

	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if !tt.Focused("Paste") {
		t.Fatal("Down did not move to the next enabled item")
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !tt.Focused("Copy") {
		t.Fatal("Tab did not wrap inside the popup")
	}
	tt.Key(ui.Shift, ui.KeyTab)
	tt.Frame()
	if !tt.Focused("Paste") {
		t.Fatal("Shift+Tab did not wrap backwards inside the popup")
	}
	tt.Key(0, ui.KeyHome)
	tt.Frame()
	if !tt.Focused("Copy") {
		t.Fatal("Home did not move to the first item")
	}
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	if !tt.Focused("Paste") {
		t.Fatal("End did not move to the last item")
	}

	// A disabled item takes no click and leaves the popup open.
	if err := tt.Click("Delete"); err != nil {
		t.Fatalf("click the disabled item: %v", err)
	}
	tt.Frame()
	if commits := session.eventsOf(domainnativeui.EventCommit); len(commits) != 0 {
		t.Fatalf("the disabled item committed: %+v", commits)
	}
	if !tt.HasText("Paste") {
		t.Fatal("clicking the disabled item closed the popup")
	}

	// The raw child index includes the separator.
	if err := tt.Click("Paste"); err != nil {
		t.Fatalf("click Paste: %v", err)
	}
	tt.Frame()
	commits := session.eventsOf(domainnativeui.EventCommit)
	if len(commits) != 1 || commits[0].Node != domainnativeui.IDFromNode(3) ||
		commits[0].Index != 2 || commits[0].Text != "Paste" {
		t.Fatalf("popup commit events = %+v", commits)
	}
	if tt.HasText("Paste") {
		t.Fatal("the committed popup stayed open")
	}
}

// TestPopupDismissalReportsCancel covers Escape, a press outside the panel,
// and the modal backdrop.
func TestPopupDismissalReportsCancel(t *testing.T) {
	cases := []struct {
		name    string
		batch   domainnativeui.Batch
		dismiss func(*ui.Tester)
	}{
		{"anchored escape", popupTree(false), func(tt *ui.Tester) { tt.Key(0, ui.KeyEscape) }},
		{"anchored outside", popupTree(false), func(tt *ui.Tester) { tt.ClickAt(10, 380) }},
		{"modal escape", popupTree(true), func(tt *ui.Tester) { tt.Key(0, ui.KeyEscape) }},
		{"modal backdrop", popupTree(true), func(tt *ui.Tester) { tt.ClickAt(10, 380) }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			session := newFakeSession(buildTree(t, testCase.batch))
			surface := pluginview.New(session)
			defer surface.Close()
			tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 480, 400)
			tt.Frame()
			if !tt.HasText("Copy") {
				t.Fatalf("the popup did not open: %v", tt.Texts())
			}
			testCase.dismiss(tt)
			tt.Frame()
			cancels := session.eventsOf(domainnativeui.EventCancel)
			if len(cancels) != 1 || cancels[0].Node != domainnativeui.IDFromNode(3) {
				t.Fatalf("popup cancel events = %+v", cancels)
			}
			if tt.HasText("Copy") {
				t.Fatal("the dismissed popup stayed open")
			}
		})
	}
}

// splitTree is a split over two empty labelled children.
func splitTree(orientation domainnativeui.Orientation, ratio, width, height float64) domainnativeui.Batch {
	return domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops: []domainnativeui.Op{
			create(1, domainnativeui.NodeContainer),
			create(2, domainnativeui.NodeSplit),
			create(3, domainnativeui.NodeContainer),
			create(4, domainnativeui.NodeContainer),
			prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
			children(1, 2),
			prop(2, domainnativeui.PropOrientation, domainnativeui.IntValue(int64(orientation))),
			prop(2, domainnativeui.PropRatio, domainnativeui.FloatValue(ratio)),
			prop(2, domainnativeui.PropWidth, domainnativeui.FloatValue(width)),
			prop(2, domainnativeui.PropHeight, domainnativeui.FloatValue(height)),
			children(2, 3, 4),
			label(3, "First"),
			label(4, "Second"),
		},
	}
}

// TestSplitSharesRoomByRatio lays the two children out horizontally and
// vertically by the declared ratio.
func TestSplitSharesRoomByRatio(t *testing.T) {
	horizontal := newFakeSession(buildTree(t, splitTree(domainnativeui.OrientationHorizontal, 0.7, 600, 200)))
	surface := pluginview.New(horizontal)
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 600, 200)
	tt.Frame()
	first, ok := tt.Find("First")
	if !ok {
		t.Fatalf("the first pane is not in the frame: %v", tt.Texts())
	}
	second, ok := tt.Find("Second")
	if !ok {
		t.Fatalf("the second pane is not in the frame: %v", tt.Texts())
	}
	// The panes are empty, so their labels mark the pane origins: the second
	// pane starts where the first, 70 percent of 600, ends.
	if first.X != 0 || math.Abs(float64(second.X)-420) > 3 {
		t.Fatalf("horizontal pane origins = %v and %v, want the split at 420", first, second)
	}
	surface.Close()

	vertical := newFakeSession(buildTree(t, splitTree(domainnativeui.OrientationVertical, 0.7, 400, 300)))
	surface = pluginview.New(vertical)
	defer surface.Close()
	tt = ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 400, 300)
	tt.Frame()
	first, ok = tt.Find("First")
	if !ok {
		t.Fatalf("the first pane is not in the frame: %v", tt.Texts())
	}
	second, ok = tt.Find("Second")
	if !ok {
		t.Fatalf("the second pane is not in the frame: %v", tt.Texts())
	}
	if first.Y != 0 || math.Abs(float64(second.Y)-210) > 3 {
		t.Fatalf("vertical pane origins = %v and %v, want the split at 210", first, second)
	}
}

// TestStatusAndToastShow renders a status row with progress and children and
// a toast beside it.
func TestStatusAndToastShow(t *testing.T) {
	batch := domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops: []domainnativeui.Op{
			create(1, domainnativeui.NodeContainer),
			create(2, domainnativeui.NodeStatus),
			create(3, domainnativeui.NodeText),
			create(4, domainnativeui.NodeToast),
			prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
			children(1, 2, 4),
			text(2, "Ready"),
			label(2, "Build status"),
			prop(2, domainnativeui.PropValue, domainnativeui.StringValue("40")),
			prop(2, domainnativeui.PropMin, domainnativeui.FloatValue(0)),
			prop(2, domainnativeui.PropMax, domainnativeui.FloatValue(100)),
			children(2, 3),
			text(3, "3 items"),
			text(4, "Saved"),
		},
	}
	session := newFakeSession(buildTree(t, batch))
	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 480, 200)
	tt.Frame()

	for _, want := range []string{"Ready", "Build status", "3 items", "Saved"} {
		if !tt.HasText(want) {
			t.Fatalf("missing status text %q in %v", want, tt.Texts())
		}
	}
}

// fixtureGridTree is a three-column grid over three rows. All columns sort and
// carry a width so their labelled headers expose their full boxes.
func fixtureGridTree(extra ...domainnativeui.Op) domainnativeui.Batch {
	ops := []domainnativeui.Op{
		create(1, domainnativeui.NodeContainer),
		create(2, domainnativeui.NodeDataGrid),
		create(3, domainnativeui.NodeDataColumn),
		create(4, domainnativeui.NodeDataColumn),
		create(5, domainnativeui.NodeDataColumn),
		create(6, domainnativeui.NodeDataRow),
		create(7, domainnativeui.NodeDataRow),
		create(8, domainnativeui.NodeDataRow),
		create(9, domainnativeui.NodeText),
		create(10, domainnativeui.NodeText),
		create(11, domainnativeui.NodeText),
		create(12, domainnativeui.NodeText),
		create(13, domainnativeui.NodeText),
		create(14, domainnativeui.NodeText),
		create(15, domainnativeui.NodeText),
		create(16, domainnativeui.NodeText),
		create(17, domainnativeui.NodeText),
		prop(1, domainnativeui.PropLayout, domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))),
		children(1, 2),
		label(2, "Files"),
		prop(2, domainnativeui.PropRowCount, domainnativeui.IntValue(3)),
		prop(2, domainnativeui.PropHeight, domainnativeui.FloatValue(240)),
		children(2, 3, 4, 5, 6, 7, 8),
		label(3, "Name"),
		prop(3, domainnativeui.PropWidth, domainnativeui.FloatValue(200)),
		prop(3, domainnativeui.PropSortable, domainnativeui.BoolValue(true)),
		label(4, "Size"),
		prop(4, domainnativeui.PropWidth, domainnativeui.FloatValue(100)),
		prop(4, domainnativeui.PropSortable, domainnativeui.BoolValue(true)),
		label(5, "Kind"),
		prop(5, domainnativeui.PropWidth, domainnativeui.FloatValue(80)),
		prop(5, domainnativeui.PropSortable, domainnativeui.BoolValue(true)),
		prop(6, domainnativeui.PropRowIndex, domainnativeui.IntValue(0)),
		children(6, 9, 10, 11),
		text(9, "alpha.txt"),
		text(10, "1200"),
		text(11, "k1"),
		prop(7, domainnativeui.PropRowIndex, domainnativeui.IntValue(1)),
		children(7, 12, 13, 14),
		text(12, "beta.log"),
		text(13, "940"),
		text(14, "k2"),
		prop(8, domainnativeui.PropRowIndex, domainnativeui.IntValue(2)),
		children(8, 15, 16, 17),
		text(15, "gamma.bin"),
		text(16, "64000"),
		text(17, "k3"),
	}
	return domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops:  append(ops, extra...),
	}
}

// columnEvents keeps the events a grid emitted for its own node, dropping the
// session-wide viewport resize.
func columnEvents(events []domainnativeui.Event) []domainnativeui.Event {
	grid := domainnativeui.IDFromNode(2)
	var kept []domainnativeui.Event
	for _, event := range events {
		if event.Node == grid {
			kept = append(kept, event)
		}
	}
	return kept
}

// TestDataGridSelectionModes covers adding rows to a multiple selection and
// extending a cell range with Shift.
func TestDataGridSelectionModes(t *testing.T) {
	multiple := newFakeSession(buildTree(t, fixtureGridTree(
		prop(2, domainnativeui.PropSelectionMode, domainnativeui.IntValue(int64(domainnativeui.SelectionMultiple))),
	)))
	surface := pluginview.New(multiple)
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
	tt.Frame()
	if err := tt.Click("alpha.txt"); err != nil {
		t.Fatalf("click alpha.txt: %v", err)
	}
	tt.Frame()
	if err := tt.ClickWith(ui.Cmd, "gamma.bin"); err != nil {
		t.Fatalf("cmd-click gamma.bin: %v", err)
	}
	tt.Frame()
	selections := multiple.eventsOf(domainnativeui.EventSelection)
	if len(selections) < 2 {
		t.Fatalf("multiple selection events = %+v", selections)
	}
	last := selections[len(selections)-1]
	if last.Node != domainnativeui.IDFromNode(2) || last.Index != 2 || last.Y != 2 {
		t.Fatalf("last multiple selection = %+v", last)
	}
	surface.Close()

	ranged := newFakeSession(buildTree(t, fixtureGridTree(
		prop(2, domainnativeui.PropSelectionMode, domainnativeui.IntValue(int64(domainnativeui.SelectionRange))),
	)))
	surface = pluginview.New(ranged)
	defer surface.Close()
	tt = ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
	tt.Frame()
	if err := tt.Click("alpha.txt"); err != nil {
		t.Fatalf("click alpha.txt: %v", err)
	}
	tt.Frame()
	if err := tt.ClickWith(ui.Shift, "940"); err != nil {
		t.Fatalf("shift-click 940: %v", err)
	}
	tt.Frame()
	selections = ranged.eventsOf(domainnativeui.EventSelection)
	if len(selections) < 2 {
		t.Fatalf("range selection events = %+v", selections)
	}
	last = selections[len(selections)-1]
	if last.Node != domainnativeui.IDFromNode(2) || last.Index != 1 ||
		last.X != 0 || last.Width != 2 || last.Y != 0 || last.Height != 2 {
		t.Fatalf("range selection = %+v, want one row by two columns over two rows", last)
	}
}

// TestDataGridEditsCommitAndCancel starts an in-place edit on a chosen row,
// commits typed text with Enter, and cancels another edit with Escape.
func TestDataGridEditsCommitAndCancel(t *testing.T) {
	session := newFakeSession(buildTree(t, fixtureGridTree(
		prop(2, domainnativeui.PropEditable, domainnativeui.BoolValue(true)),
	)))
	surface := pluginview.New(session)
	defer surface.Close()
	tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
	tt.Frame()

	if err := tt.Click("beta.log"); err != nil {
		t.Fatalf("choose beta.log: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	submits := session.eventsOf(domainnativeui.EventSubmit)
	if len(submits) != 1 || submits[0].Node != domainnativeui.IDFromNode(2) ||
		submits[0].Index != 1 || submits[0].Y != 1 {
		t.Fatalf("grid submit events = %+v", submits)
	}

	// Enter began the edit of the first editable column, row 1.
	tt.Type("!")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	commits := session.eventsOf(domainnativeui.EventCommit)
	if len(commits) != 1 || commits[0].Node != domainnativeui.IDFromNode(2) ||
		commits[0].Index != 0 || commits[0].X != 0 || commits[0].Y != 1 ||
		!strings.Contains(commits[0].Text, "!") || !strings.Contains(commits[0].Text, "beta.log") {
		t.Fatalf("grid commit events = %+v", commits)
	}

	// A second edit ends with Escape, which cancels instead of committing.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Type("?")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	cancels := session.eventsOf(domainnativeui.EventCancel)
	if len(cancels) != 1 || cancels[0].Node != domainnativeui.IDFromNode(2) ||
		cancels[0].Index != 0 || cancels[0].X != 0 || cancels[0].Y != 1 {
		t.Fatalf("grid cancel events = %+v", cancels)
	}
	if commits := session.eventsOf(domainnativeui.EventCommit); len(commits) != 1 {
		t.Fatalf("the cancelled edit also committed: %+v", commits)
	}
}

// TestDataGridColumnLayoutEvents covers header sorting, resizing, reordering,
// hiding, and freezing.
func TestDataGridColumnLayoutEvents(t *testing.T) {
	t.Run("sort", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree()))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		if err := tt.Click("Name"); err != nil {
			t.Fatalf("click Name: %v", err)
		}
		tt.Frame()
		changes := session.eventsOf(domainnativeui.EventChange)
		if len(changes) != 1 || changes[0].Node != domainnativeui.IDFromNode(2) ||
			changes[0].Index != 0 || changes[0].Text != "asc" {
			t.Fatalf("sort change events = %+v", changes)
		}
		if err := tt.Click("Name"); err != nil {
			t.Fatalf("click Name again: %v", err)
		}
		tt.Frame()
		changes = session.eventsOf(domainnativeui.EventChange)
		if len(changes) != 2 || changes[1].Text != "desc" {
			t.Fatalf("second sort change events = %+v", changes)
		}
	})

	t.Run("resize", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree()))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		size, ok := tt.Find("Size")
		if !ok {
			t.Fatalf("the Size header is not in the frame: %v", tt.Texts())
		}
		edgeX := size.X + size.W - 2
		centerY := size.Y + size.H/2
		tt.Press(edgeX, centerY)
		tt.Move(edgeX+30, centerY)
		tt.Release(edgeX+30, centerY)
		tt.Frame()
		resizes := columnEvents(session.eventsOf(domainnativeui.EventResize))
		if len(resizes) != 1 ||
			resizes[0].Index != 1 || resizes[0].Text != "Size" ||
			resizes[0].Width <= 100 ||
			resizes[0].Related != domainnativeui.IDFromNode(4) {
			t.Fatalf("column resize events = %+v", resizes)
		}
	})

	t.Run("reorder", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree()))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		kind, ok := tt.Find("Kind")
		if !ok {
			t.Fatalf("the Kind header is not in the frame: %v", tt.Texts())
		}
		x := kind.X + kind.W/2
		y := kind.Y + kind.H/2
		tt.Press(x, y)
		tt.Move(x-20, y)
		tt.Move(x-70, y)
		tt.Release(x-70, y)
		tt.Frame()
		reorders := session.eventsOf(domainnativeui.EventReorder)
		if len(reorders) != 1 || reorders[0].Node != domainnativeui.IDFromNode(2) ||
			reorders[0].Index != 2 || reorders[0].Width != 1 ||
			reorders[0].Text != "Kind" ||
			reorders[0].Related != domainnativeui.IDFromNode(5) {
			t.Fatalf("column reorder events = %+v", reorders)
		}
	})

	t.Run("hidden", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree(
			prop(5, domainnativeui.PropHidden, domainnativeui.BoolValue(true)),
		)))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		for _, want := range []string{"Name", "Size", "alpha.txt", "1200"} {
			if !tt.HasText(want) {
				t.Fatalf("missing visible text %q in %v", want, tt.Texts())
			}
		}
		for _, hidden := range []string{"Kind", "k1", "k2", "k3"} {
			if tt.HasText(hidden) {
				t.Fatalf("hidden column text %q was rendered: %v", hidden, tt.Texts())
			}
		}
	})

	t.Run("frozen", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree(
			prop(2, domainnativeui.PropFreezeColumns, domainnativeui.IntValue(1)),
		)))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		name, ok := tt.Find("Name")
		if !ok {
			t.Fatalf("the Name header is not in the frame: %v", tt.Texts())
		}
		x := name.X + name.W/2
		y := name.Y + name.H/2
		tt.Press(x, y)
		tt.Move(x-40, y)
		tt.Move(x-90, y)
		tt.Release(x-90, y)
		tt.Frame()
		if reorders := session.eventsOf(domainnativeui.EventReorder); len(reorders) != 0 {
			t.Fatalf("a frozen column reordered: %+v", reorders)
		}
		if resizes := columnEvents(session.eventsOf(domainnativeui.EventResize)); len(resizes) != 0 {
			t.Fatalf("a frozen column resized: %+v", resizes)
		}
		stillName, ok := tt.Find("Name")
		if !ok {
			t.Fatalf("the Name header left the frame: %v", tt.Texts())
		}
		size, ok := tt.Find("Size")
		if !ok {
			t.Fatalf("the Size header left the frame: %v", tt.Texts())
		}
		if stillName.X > size.X {
			t.Fatalf("the frozen column moved after Size: Name %v, Size %v", stillName, size)
		}
	})
}

// TestDataGridFilterPagingAndClipboard covers the filter field's clear
// affordance, page changes, and the cell copy and paste menu.
func TestDataGridFilterPagingAndClipboard(t *testing.T) {
	t.Run("filter", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree(
			prop(2, domainnativeui.PropFilter, domainnativeui.StringValue("alp")),
		)))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		if err := tt.Click("Clear"); err != nil {
			t.Fatalf("click Clear: %v", err)
		}
		tt.Frame()
		finds := session.eventsOf(domainnativeui.EventFind)
		if len(finds) != 1 || finds[0].Node != domainnativeui.IDFromNode(2) || finds[0].Text != "" {
			t.Fatalf("filter events = %+v", finds)
		}
	})

	t.Run("paging", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree(
			prop(2, domainnativeui.PropRowCount, domainnativeui.IntValue(4)),
			prop(2, domainnativeui.PropPageSize, domainnativeui.IntValue(2)),
		)))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()
		if !tt.HasText("1/2") || !tt.HasText("alpha.txt") || tt.HasText("gamma.bin") {
			t.Fatalf("the first page shows %v", tt.Texts())
		}
		if err := tt.Click("›"); err != nil {
			t.Fatalf("click next: %v", err)
		}
		tt.Frame()
		changes := session.eventsOf(domainnativeui.EventChange)
		foundPage := false
		for _, event := range changes {
			if event.Node == domainnativeui.IDFromNode(2) && event.Index == 1 && event.Text == "page" {
				foundPage = true
			}
		}
		if !foundPage {
			t.Fatalf("page change events = %+v", changes)
		}
		if !tt.HasText("2/2") || !tt.HasText("gamma.bin") || tt.HasText("alpha.txt") {
			t.Fatalf("the second page shows %v", tt.Texts())
		}
		if err := tt.Click("‹"); err != nil {
			t.Fatalf("click previous: %v", err)
		}
		tt.Frame()
		changes = session.eventsOf(domainnativeui.EventChange)
		last := changes[len(changes)-1]
		if last.Node != domainnativeui.IDFromNode(2) || last.Index != 0 || last.Text != "page" {
			t.Fatalf("previous page change = %+v", last)
		}
		if !tt.HasText("1/2") || !tt.HasText("alpha.txt") {
			t.Fatalf("the first page again shows %v", tt.Texts())
		}
	})

	t.Run("clipboard", func(t *testing.T) {
		session := newFakeSession(buildTree(t, fixtureGridTree()))
		surface := pluginview.New(session)
		defer surface.Close()
		tt := ui.NewTester(func(c *ui.Context) { surface.ViewFocused(c, true) }, 720, 400)
		tt.Frame()

		if err := tt.RightClick("beta.log"); err != nil {
			t.Fatalf("right click beta.log: %v", err)
		}
		if got := tt.Menu(); len(got) != 3 || got[0] != "Copy" || got[1] != "-" || got[2] != "Paste" {
			t.Fatalf("cell menu = %v", got)
		}
		if err := tt.ChooseMenuItem("Copy"); err != nil {
			t.Fatalf("choose Copy: %v", err)
		}
		if got := tt.Clipboard(); got != "beta.log" {
			t.Fatalf("clipboard after copy = %q", got)
		}
		copies := session.eventsOf(domainnativeui.EventCopy)
		if len(copies) != 1 || copies[0].Node != domainnativeui.IDFromNode(2) ||
			copies[0].X != 0 || copies[0].Y != 1 || copies[0].Text != "beta.log" {
			t.Fatalf("cell copy events = %+v", copies)
		}

		if err := tt.RightClick("alpha.txt"); err != nil {
			t.Fatalf("right click alpha.txt: %v", err)
		}
		tt.SetClipboard("pasted!")
		if err := tt.ChooseMenuItem("Paste"); err != nil {
			t.Fatalf("choose Paste: %v", err)
		}
		pastes := session.eventsOf(domainnativeui.EventPaste)
		if len(pastes) != 1 || pastes[0].Node != domainnativeui.IDFromNode(2) ||
			pastes[0].X != 0 || pastes[0].Y != 0 || pastes[0].Text != "pasted!" {
			t.Fatalf("cell paste events = %+v", pastes)
		}
	})
}
