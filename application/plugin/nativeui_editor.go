package plugin

import (
	"fmt"

	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
)

// Editor returns the host-owned buffer of one code_editor node. The renderer
// reads and edits it directly; guest calls go through the session methods so
// their limits and status mapping stay in one place. A node that has never
// been written returns nil and renders as empty.
func (u *UISession) Editor(id domainnativeui.NodeID) *domainnativeui.EditorState {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	return u.editors[id]
}

// RenderEditor returns the buffer of one code_editor node for drawing,
// allocating and seeding it from the node's ordinary text on first use. It
// does not notify subscribers: the caller is already building a frame from the
// committed tree, and an allocation here must not look like a plugin commit.
func (u *UISession) RenderEditor(id domainnativeui.NodeID) *domainnativeui.EditorState {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	if editor := u.editors[id]; editor != nil {
		return editor
	}
	node, ok := u.tree.Node(id)
	if !ok || node.Kind != domainnativeui.NodeCodeEditor {
		return nil
	}
	editor, err := u.newEditorBufferLocked(id, node)
	if err != nil {
		return nil
	}
	return editor
}

// newEditorBufferLocked allocates and registers the buffer of one code_editor
// node, seeded from the node's ordinary text, which remains capped at 64 KiB.
// Later edits use the chunked methods. The caller holds the session lock.
func (u *UISession) newEditorBufferLocked(id domainnativeui.NodeID, node *domainnativeui.Node) (*domainnativeui.EditorState, error) {
	if len(u.editors) >= domainnativeui.MaxEditorBuffers {
		return nil, &LimitError{
			Resource: "native ui editor buffers",
			Limit:    domainnativeui.MaxEditorBuffers,
		}
	}
	editor := domainnativeui.NewEditorState()
	if node.Text != "" {
		if err := editor.ReplaceAll(node.Text); err != nil {
			return nil, err
		}
	}
	editor.ClearDirty()
	u.editors[id] = editor
	return editor, nil
}

// editorStateLocked resolves one node reference to its editor buffer,
// allocating the buffer on first use. Reading a buffer the plugin has not
// written still sees the node's seed text, so a plugin can inspect an editor
// before it edits it. The caller holds the session lock.
func (u *UISession) editorStateLocked(ref domainnativeui.NodeRef) (*domainnativeui.EditorState, error) {
	id, ok := u.nodeIDForRefLocked(ref)
	if !ok {
		return nil, &UIUnknownNodeError{Node: ref}
	}
	node, _ := u.tree.Node(id)
	if node.Kind != domainnativeui.NodeCodeEditor {
		return nil, fmt.Errorf("plugin native ui: node %d is %s, not a code_editor", id, node.Kind)
	}
	editor := u.editors[id]
	if editor == nil {
		return u.newEditorBufferLocked(id, node)
	}
	return editor, nil
}

// notifyTreeLocked snapshots the committed tree and subscribers so a caller
// can notify after releasing the lock. The caller holds the session lock.
func (u *UISession) notifyTreeLocked() (*domainnativeui.Tree, []func(*domainnativeui.Tree)) {
	return u.tree, u.subscriberListLocked()
}

// SetEditorText replaces remove bytes at offset with one text chunk.
func (u *UISession) SetEditorText(ref domainnativeui.NodeRef, offset, remove uint32, text string) (domainnativeui.ByteRange, error) {
	if u == nil {
		return domainnativeui.ByteRange{}, ErrUINativeClosed
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return domainnativeui.ByteRange{}, ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err != nil {
		u.mu.Unlock()
		return domainnativeui.ByteRange{}, err
	}
	changed, err := editor.Replace(offset, remove, text)
	tree, subscribers := u.notifyTreeLocked()
	u.mu.Unlock()
	if err == nil {
		notifyTree(subscribers, tree)
	}
	return changed, err
}

// AppendEditorText appends one text chunk to an editor buffer.
func (u *UISession) AppendEditorText(ref domainnativeui.NodeRef, text string) (domainnativeui.ByteRange, error) {
	if u == nil {
		return domainnativeui.ByteRange{}, ErrUINativeClosed
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return domainnativeui.ByteRange{}, ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err != nil {
		u.mu.Unlock()
		return domainnativeui.ByteRange{}, err
	}
	changed, err := editor.Append(text)
	tree, subscribers := u.notifyTreeLocked()
	u.mu.Unlock()
	if err == nil {
		notifyTree(subscribers, tree)
	}
	return changed, err
}

// ReadEditorText returns one bounded chunk and the full buffer size.
func (u *UISession) ReadEditorText(ref domainnativeui.NodeRef, offset, length uint32) (string, uint32, error) {
	if u == nil {
		return "", 0, ErrUINativeClosed
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return "", 0, ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err != nil {
		return "", 0, err
	}
	text, err := editor.Read(offset, length)
	return text, uint32(editor.Len()), err
}

// ClearEditorText empties one editor buffer.
func (u *UISession) ClearEditorText(ref domainnativeui.NodeRef) error {
	if u == nil {
		return ErrUINativeClosed
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err == nil {
		editor.Clear()
	}
	tree, subscribers := u.notifyTreeLocked()
	u.mu.Unlock()
	if err == nil {
		notifyTree(subscribers, tree)
	}
	return err
}

// SetEditorSpans replaces the plugin-supplied highlighting spans.
func (u *UISession) SetEditorSpans(ref domainnativeui.NodeRef, spans []domainnativeui.EditorSpan) error {
	return u.mutateEditor(ref, func(editor *domainnativeui.EditorState) error {
		return editor.SetSpans(spans)
	})
}

// SetEditorDiagnostics replaces the diagnostics.
func (u *UISession) SetEditorDiagnostics(ref domainnativeui.NodeRef, diagnostics []domainnativeui.EditorDiagnostic) error {
	return u.mutateEditor(ref, func(editor *domainnativeui.EditorState) error {
		return editor.SetDiagnostics(diagnostics)
	})
}

// SetEditorFolds replaces the folded line ranges.
func (u *UISession) SetEditorFolds(ref domainnativeui.NodeRef, folds []domainnativeui.EditorFold) error {
	return u.mutateEditor(ref, func(editor *domainnativeui.EditorState) error {
		return editor.SetFolds(folds)
	})
}

// SetEditorCompletions replaces the completion suggestions.
func (u *UISession) SetEditorCompletions(ref domainnativeui.NodeRef, completions []domainnativeui.EditorCompletion) error {
	return u.mutateEditor(ref, func(editor *domainnativeui.EditorState) error {
		return editor.SetCompletions(completions)
	})
}

func (u *UISession) mutateEditor(ref domainnativeui.NodeRef, mutate func(*domainnativeui.EditorState) error) error {
	if u == nil {
		return ErrUINativeClosed
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err == nil {
		err = mutate(editor)
	}
	tree, subscribers := u.notifyTreeLocked()
	u.mu.Unlock()
	if err == nil {
		notifyTree(subscribers, tree)
	}
	return err
}

// EditorDirty returns the coalesced dirty ranges and the full buffer size.
// Reading does not clear the ranges; ClearEditorDirty does.
func (u *UISession) EditorDirty(ref domainnativeui.NodeRef) ([]domainnativeui.ByteRange, uint32, error) {
	if u == nil {
		return nil, 0, ErrUINativeClosed
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil, 0, ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err != nil {
		return nil, 0, err
	}
	return editor.DirtyRanges(), uint32(editor.Len()), nil
}

// ClearEditorDirty marks every changed range of one editor as read.
func (u *UISession) ClearEditorDirty(ref domainnativeui.NodeRef) error {
	if u == nil {
		return ErrUINativeClosed
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return ErrUINativeClosed
	}
	editor, err := u.editorStateLocked(ref)
	if err == nil {
		editor.ClearDirty()
	}
	u.mu.Unlock()
	return err
}

func notifyTree(subscribers []func(*domainnativeui.Tree), tree *domainnativeui.Tree) {
	for _, notify := range subscribers {
		notify(tree)
	}
}
