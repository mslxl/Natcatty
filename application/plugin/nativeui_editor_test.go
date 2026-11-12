package plugin_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

// editorFixture applies a tree with one code_editor node and returns the
// session and the editor's generation-tagged handle.
func editorFixture(t *testing.T) (*serviceFixture, domainnativeui.NodeRef) {
	t.Helper()
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	batch := domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops: []domainnativeui.Op{
			{Kind: domainnativeui.OpCreate, ID: 1, NodeKind: domainnativeui.NodeContainer},
			{Kind: domainnativeui.OpCreate, ID: 2, NodeKind: domainnativeui.NodeCodeEditor},
			{Kind: domainnativeui.OpSetText, Node: domainnativeui.IDFromNode(2), Text: "seed"},
			{Kind: domainnativeui.OpSetProp, Node: domainnativeui.IDFromNode(2),
				Prop: domainnativeui.PropLabel, Value: domainnativeui.StringValue("Source")},
			{Kind: domainnativeui.OpSetChildren, Node: domainnativeui.IDFromNode(1),
				Children: []domainnativeui.NodeRef{domainnativeui.IDFromNode(2)}},
		},
	}
	response := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(batch)))
	if response.Status != domainnativeui.StatusOK {
		t.Fatalf("apply editor tree = %+v", response)
	}
	for _, created := range response.Created {
		if created.ID == 2 {
			return fixture, domainnativeui.HandleFromNode(created.Handle)
		}
	}
	t.Fatal("apply issued no handle for the editor node")
	return nil, 0
}

func editorTextResponse(t *testing.T, payload []byte) domainnativeui.EditorTextResponse {
	t.Helper()
	response, err := domainnativeui.DecodeEditorTextResponse(payload)
	if err != nil {
		t.Fatalf("DecodeEditorTextResponse: %v", err)
	}
	return response
}

func editorStatus(t *testing.T, fixture *serviceFixture, method uint32, request []byte) domainnativeui.Status {
	t.Helper()
	return decodeUIStatus(t, dispatchUI(t, fixture, method, request)).Status
}

// TestNativeUIChunkedEditorRoundTripAtOneMiB drives the guest-facing chunked
// editor methods through the real dispatch path: sixteen 64 KiB appends fill
// the full buffer, reads page it back, and every overflow is typed.
func TestNativeUIChunkedEditorRoundTripAtOneMiB(t *testing.T) {
	fixture, editor := editorFixture(t)
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextClear,
		encodeEditorNodeRequest(editor)); status != domainnativeui.StatusOK {
		t.Fatalf("text clear status = %v", status)
	}

	chunk := strings.Repeat("a", domainnativeui.EditorChunkBytes)
	for index := 0; index < domainnativeui.MaxEditorBytes/domainnativeui.EditorChunkBytes; index++ {
		request := domainnativeui.EncodeEditorTextRequest(domainnativeui.EditorTextRequest{
			Node: editor, Text: chunk,
		})
		if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextAppend, request); status != domainnativeui.StatusOK {
			t.Fatalf("append chunk %d status = %v", index, status)
		}
	}

	// A zero-length read returns exactly one chunk and the full size.
	read := editorTextResponse(t, dispatchUI(t, fixture, domainpluginabi.UiMethodTextRead,
		domainnativeui.EncodeEditorReadRequest(domainnativeui.EditorReadRequest{Node: editor})))
	if read.Status != domainnativeui.StatusOK || read.Total != domainnativeui.MaxEditorBytes {
		t.Fatalf("full read = %+v", read)
	}
	if len(read.Text) != domainnativeui.EditorChunkBytes || strings.Trim(read.Text, "a") != "" {
		t.Fatalf("first chunk length = %d", len(read.Text))
	}
	lastOffset := uint32(domainnativeui.MaxEditorBytes - 16)
	read = editorTextResponse(t, dispatchUI(t, fixture, domainpluginabi.UiMethodTextRead,
		domainnativeui.EncodeEditorReadRequest(domainnativeui.EditorReadRequest{
			Node: editor, Offset: lastOffset, Length: 16,
		})))
	if read.Status != domainnativeui.StatusOK || read.Offset != lastOffset ||
		read.Total != domainnativeui.MaxEditorBytes || read.Text != strings.Repeat("a", 16) {
		t.Fatalf("tail read = %+v", read)
	}

	// One more byte would exceed the 1 MiB buffer.
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextAppend,
		domainnativeui.EncodeEditorTextRequest(domainnativeui.EditorTextRequest{
			Node: editor, Text: "b",
		})); status != domainnativeui.StatusLimit {
		t.Fatalf("append past the buffer cap status = %v", status)
	}
	// A chunk and a read above the 64 KiB chunk limit are invalid requests.
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextSet,
		domainnativeui.EncodeEditorTextRequest(domainnativeui.EditorTextRequest{
			Node: editor, Text: strings.Repeat("c", domainnativeui.EditorChunkBytes+1),
		})); status != domainnativeui.StatusInvalid {
		t.Fatalf("oversized set chunk status = %v", status)
	}
	oversizedRead := editorTextResponse(t, dispatchUI(t, fixture, domainpluginabi.UiMethodTextRead,
		domainnativeui.EncodeEditorReadRequest(domainnativeui.EditorReadRequest{
			Node: editor, Length: domainnativeui.EditorChunkBytes + 1,
		})))
	if oversizedRead.Status != domainnativeui.StatusInvalid {
		t.Fatalf("oversized read status = %v", oversizedRead.Status)
	}

	// The sixteen appends coalesce into one dirty range that covers the whole
	// buffer. Reading it clears it, so the second read has no ranges.
	dirty, err := domainnativeui.DecodeEditorDirtyResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodTextDirty, encodeEditorNodeRequest(editor)))
	if err != nil {
		t.Fatalf("DecodeEditorDirtyResponse: %v", err)
	}
	if dirty.Status != domainnativeui.StatusOK || dirty.Total != domainnativeui.MaxEditorBytes {
		t.Fatalf("dirty = %+v", dirty)
	}
	if len(dirty.Ranges) != 1 || dirty.Ranges[0].Start != 0 ||
		dirty.Ranges[0].Length != domainnativeui.MaxEditorBytes {
		t.Fatalf("dirty ranges = %+v, want one full-buffer range", dirty.Ranges)
	}
	second, err := domainnativeui.DecodeEditorDirtyResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodTextDirty, encodeEditorNodeRequest(editor)))
	if err != nil {
		t.Fatalf("second DecodeEditorDirtyResponse: %v", err)
	}
	if second.Status != domainnativeui.StatusOK || len(second.Ranges) != 0 {
		t.Fatalf("second dirty = %+v, want the ranges cleared by the first read", second)
	}
}

// TestNativeUIEditorReadsSeedBeforeFirstWrite proves reading an editor the
// plugin has not written yet returns the node's seed text and no dirty range,
// so a plugin can inspect an editor before it edits it.
func TestNativeUIEditorReadsSeedBeforeFirstWrite(t *testing.T) {
	fixture, editor := editorFixture(t)
	read := editorTextResponse(t, dispatchUI(t, fixture, domainpluginabi.UiMethodTextRead,
		domainnativeui.EncodeEditorReadRequest(domainnativeui.EditorReadRequest{Node: editor})))
	if read.Status != domainnativeui.StatusOK || read.Text != "seed" || read.Total != 4 {
		t.Fatalf("read before first write = %+v", read)
	}
	dirty, err := domainnativeui.DecodeEditorDirtyResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodTextDirty, encodeEditorNodeRequest(editor)))
	if err != nil {
		t.Fatalf("DecodeEditorDirtyResponse: %v", err)
	}
	if dirty.Status != domainnativeui.StatusOK || dirty.Total != 4 || len(dirty.Ranges) != 0 {
		t.Fatalf("dirty before first write = %+v", dirty)
	}
}

// TestNativeUIChunkedEditorDecorationsAndDirty drives the decoration and
// dirty-range methods, including their typed validation failures.
func TestNativeUIChunkedEditorDecorationsAndDirty(t *testing.T) {
	fixture, editor := editorFixture(t)
	session := fixture.session.NativeUI()

	spans := domainnativeui.EncodeEditorSpansRequest(domainnativeui.EditorSpansRequest{
		Node: editor,
		Spans: []domainnativeui.EditorSpan{
			{Start: 0, Length: 4, Token: domainnativeui.TokenSyntaxKeyword},
			{Start: 2, Length: 100, Token: domainnativeui.TokenSyntaxString},
		},
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextSpans, spans); status != domainnativeui.StatusOK {
		t.Fatalf("spans status = %v", status)
	}
	stored := session.Editor(2)
	if stored == nil {
		t.Fatal("the editor buffer was not allocated")
	}
	got := stored.Spans()
	if len(got) != 2 || got[0].Token != domainnativeui.TokenSyntaxKeyword ||
		got[1].Length != 2 {
		t.Fatalf("stored spans = %+v, want the declared spans with the tail clamped", got)
	}

	invalidSpan := domainnativeui.EncodeEditorSpansRequest(domainnativeui.EditorSpansRequest{
		Node:  editor,
		Spans: []domainnativeui.EditorSpan{{Start: 0, Length: 1, Token: domainnativeui.Token(99)}},
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextSpans, invalidSpan); status != domainnativeui.StatusInvalid {
		t.Fatalf("unknown token status = %v", status)
	}

	diagnostics := domainnativeui.EncodeEditorDiagnosticsRequest(domainnativeui.EditorDiagnosticsRequest{
		Node: editor,
		Diagnostics: []domainnativeui.EditorDiagnostic{
			{Start: 1, Length: 2, Severity: domainnativeui.DiagnosticError, Message: "boom"},
		},
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextDiagnostics, diagnostics); status != domainnativeui.StatusOK {
		t.Fatalf("diagnostics status = %v", status)
	}
	if got := stored.Diagnostics(); len(got) != 1 || got[0].Message != "boom" || got[0].Severity != domainnativeui.DiagnosticError {
		t.Fatalf("stored diagnostics = %+v", got)
	}
	invalidDiagnostic := domainnativeui.EncodeEditorDiagnosticsRequest(domainnativeui.EditorDiagnosticsRequest{
		Node: editor,
		Diagnostics: []domainnativeui.EditorDiagnostic{
			{Start: 0, Length: 0, Severity: domainnativeui.DiagnosticSeverity(9)},
		},
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextDiagnostics, invalidDiagnostic); status != domainnativeui.StatusInvalid {
		t.Fatalf("unknown severity status = %v", status)
	}

	folds := domainnativeui.EncodeEditorFoldsRequest(domainnativeui.EditorFoldsRequest{
		Node:  editor,
		Folds: []domainnativeui.EditorFold{{StartLine: 0, EndLine: 0}},
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextFolds, folds); status != domainnativeui.StatusOK {
		t.Fatalf("folds status = %v", status)
	}
	if got := stored.Folds(); len(got) != 1 {
		t.Fatalf("stored folds = %+v", got)
	}

	completions := domainnativeui.EncodeEditorCompletionsRequest(domainnativeui.EditorCompletionsRequest{
		Node: editor,
		Completions: []domainnativeui.EditorCompletion{
			{Label: "print", Insert: "print()", Detail: "function"},
		},
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextCompletions, completions); status != domainnativeui.StatusOK {
		t.Fatalf("completions status = %v", status)
	}
	if got := stored.Completions(); len(got) != 1 || got[0].Insert != "print()" {
		t.Fatalf("stored completions = %+v", got)
	}

	// The last set dirtied the whole buffer. Reading repots the coalesced
	// range and clears it; the second read is empty.
	request := domainnativeui.EncodeEditorTextRequest(domainnativeui.EditorTextRequest{
		Node: editor, Offset: 0, Remove: 4, Text: "hello",
	})
	if status := editorStatus(t, fixture, domainpluginabi.UiMethodTextSet, request); status != domainnativeui.StatusOK {
		t.Fatalf("text set status = %v", status)
	}
	dirty, err := domainnativeui.DecodeEditorDirtyResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodTextDirty, encodeEditorNodeRequest(editor)))
	if err != nil {
		t.Fatalf("DecodeEditorDirtyResponse: %v", err)
	}
	if dirty.Status != domainnativeui.StatusOK || dirty.Total != 5 || len(dirty.Ranges) == 0 {
		t.Fatalf("dirty = %+v", dirty)
	}
	second, err := domainnativeui.DecodeEditorDirtyResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodTextDirty, encodeEditorNodeRequest(editor)))
	if err != nil {
		t.Fatalf("second DecodeEditorDirtyResponse: %v", err)
	}
	if second.Status != domainnativeui.StatusOK || len(second.Ranges) != 0 {
		t.Fatalf("second dirty = %+v, want the ranges cleared by the first read", second)
	}
}

// TestNativeUIFilePickersReturnCanonicalPathsAndAccess drives both picker
// methods through the dispatcher with a host picker and consent surface.
func TestNativeUIFilePickersReturnCanonicalPathsAndAccess(t *testing.T) {
	local := filepath.Join(t.TempDir(), "sub", "..", "notes.txt")
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	picker := &pickerStub{picked: []domainplugin.PickedResource{
		{Path: local, Exact: true},
		{Host: "host-1", Path: "/srv/data/../data/report.csv", Exact: true},
	}}
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.Picker = picker
		deps.Consent = &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
	})

	read := decodeFilePick(t, dispatchUI(t, fixture, domainpluginabi.UiMethodPickFile,
		domainnativeui.EncodeFilePickRequest(domainnativeui.FilePickRequest{Access: "read"})))
	if read.Status != domainnativeui.StatusOK || read.Access != "read" {
		t.Fatalf("local pick = %+v", read)
	}
	if read.Path != filepath.Clean(local) {
		t.Fatalf("local picked path = %q, want %q", read.Path, filepath.Clean(local))
	}

	remote := decodeFilePick(t, dispatchUI(t, fixture, domainpluginabi.UiMethodPickRemoteFile,
		domainnativeui.EncodeFilePickRequest(domainnativeui.FilePickRequest{
			Access: "read", Remote: true, Host: "host-1",
		})))
	if remote.Status != domainnativeui.StatusOK || remote.Access != "read" ||
		remote.Host != "host-1" || remote.Path != "/srv/data/report.csv" {
		t.Fatalf("remote pick = %+v", remote)
	}

	// The method and the request's remote flag must agree.
	mismatch := decodeFilePick(t, dispatchUI(t, fixture, domainpluginabi.UiMethodPickFile,
		domainnativeui.EncodeFilePickRequest(domainnativeui.FilePickRequest{
			Access: "read", Remote: true, Host: "host-1",
		})))
	if mismatch.Status != domainnativeui.StatusInvalid {
		t.Fatalf("mismatched picker = %+v", mismatch)
	}
}

// encodeEditorNodeRequest encodes the one-node request shape of text_clear
// and text_dirty.
func encodeEditorNodeRequest(node domainnativeui.NodeRef) []byte {
	var out [8]byte
	for index := 0; index < 8; index++ {
		out[index] = byte(uint64(node) >> (8 * index))
	}
	return out[:]
}

func decodeFilePick(t *testing.T, payload []byte) domainnativeui.FilePickResponse {
	t.Helper()
	response, err := domainnativeui.DecodeFilePickResponse(payload)
	if err != nil {
		t.Fatalf("DecodeFilePickResponse: %v", err)
	}
	return response
}
