package pluginview

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
)

// editorWriteSession is the minimal session syncEditorText needs: it records
// the events the renderer would enqueue against the guest.
type editorWriteSession struct{ events []domainnativeui.Event }

func (s *editorWriteSession) Tree() *domainnativeui.Tree { return nil }
func (s *editorWriteSession) Closed() bool               { return false }
func (s *editorWriteSession) Reset()                     {}

func (s *editorWriteSession) Enqueue(event domainnativeui.Event) bool {
	s.events = append(s.events, event)
	return true
}

func (s *editorWriteSession) EnqueueNode(_ domainnativeui.NodeID, event domainnativeui.Event) bool {
	return s.Enqueue(event)
}

func (s *editorWriteSession) SetFocus(domainnativeui.NodeID) bool                { return true }
func (s *editorWriteSession) Focus() domainnativeui.NodeID                       { return 0 }
func (s *editorWriteSession) FocusOrder() []domainnativeui.NodeID                { return nil }
func (s *editorWriteSession) CapturesKeys() bool                                 { return false }
func (s *editorWriteSession) Environment() appplugin.UIEnvironment               { return appplugin.UIEnvironment{} }
func (s *editorWriteSession) SetEnvironment(appplugin.UIEnvironment)             {}
func (s *editorWriteSession) PendingEvents() int                                 { return len(s.events) }
func (s *editorWriteSession) SubscribeUpdates(func(*domainnativeui.Tree)) func() { return func() {} }

func (s *editorWriteSession) Key(domainnativeui.Modifiers, domainnativeui.Key, bool) (string, bool) {
	return "", false
}

// TestEditorWriteRollsBackAMidStreamChunkFailure covers the write-back error
// path through the one seam a production path cannot reach: a chunk fails
// after an earlier chunk already landed. The plugin text must come back and no
// input may be reported.
func TestEditorWriteRollsBackAMidStreamChunkFailure(t *testing.T) {
	domain := domainnativeui.NewEditorState()
	original := "alpha\nbeta\n"
	if err := domain.ReplaceAll(original); err != nil {
		t.Fatal(err)
	}
	domain.ClearDirty()
	buffer := editor.NewBuffer(original)
	node := &domainnativeui.Node{ID: 2, Kind: domainnativeui.NodeCodeEditor}
	view := &editorView{
		state:         &editor.State{Buffer: buffer},
		buffer:        buffer,
		domain:        domain,
		domainVersion: domain.Version(),
		widgetVersion: buffer.Version(),
		lastText:      original,
	}
	surface := &Surface{session: &editorWriteSession{}}

	// One user edit spanning more than two chunks, so the second chunk fails
	// with the first already written.
	paste := strings.Repeat("b", 2*domainnativeui.EditorChunkBytes+1)
	buffer.Set(original + paste)

	previous := editorWriteChunk
	t.Cleanup(func() { editorWriteChunk = previous })
	calls := 0
	partialLanded := false
	editorWriteChunk = func(domain *domainnativeui.EditorState,
		offset, remove uint32, text string) (domainnativeui.ByteRange, error) {
		calls++
		if calls == 2 {
			partialLanded = domain.Len() > len(original)
			return domainnativeui.ByteRange{}, errors.New("injected chunk failure")
		}
		return previous(domain, offset, remove, text)
	}

	surface.syncEditorText(node, view)

	if calls < 2 || !partialLanded {
		t.Fatalf("chunks applied = %d, first chunk landed = %v", calls, partialLanded)
	}
	if text := domain.Text(); text != original {
		t.Fatalf("plugin text after the failure = %q, want the original", text)
	}
	if text := buffer.String(); text != original {
		t.Fatalf("widget text after the failure = %q, want the original", text)
	}
	if events := surface.session.(*editorWriteSession).events; len(events) != 0 {
		t.Fatalf("the failed write reported events: %+v", events)
	}
	if view.lastText != original || view.domainVersion != domain.Version() ||
		view.widgetVersion != buffer.Version() {
		t.Fatalf("state after the failure = lastText %q, versions domain %d/%d widget %d/%d",
			view.lastText, view.domainVersion, domain.Version(), view.widgetVersion, buffer.Version())
	}
}
