package nativeui

import (
	"errors"
	"strings"
	"testing"
)

// fillEditor appends text in contract-sized chunks.
func fillEditor(t *testing.T, editor *EditorState, text string) {
	t.Helper()
	for offset := 0; offset < len(text); offset += EditorChunkBytes {
		end := min(offset+EditorChunkBytes, len(text))
		if _, err := editor.Append(text[offset:end]); err != nil {
			t.Fatalf("append chunk at %d: %v", offset, err)
		}
	}
}

func TestEditorChunkedRoundTripAtOneMiB(t *testing.T) {
	editor := NewEditorState()
	original := strings.Repeat("0123456789abcdef", MaxEditorBytes/16)
	if len(original) != MaxEditorBytes {
		t.Fatalf("fixture is %d bytes, want %d", len(original), MaxEditorBytes)
	}
	fillEditor(t, editor, original)
	if editor.Len() != MaxEditorBytes {
		t.Fatalf("editor holds %d bytes, want %d", editor.Len(), MaxEditorBytes)
	}

	// Read the whole document back through bounded chunks and verify the
	// offsets address the full 1 MiB buffer, not individual chunks.
	var rebuilt strings.Builder
	for offset := 0; offset < MaxEditorBytes; offset += EditorChunkBytes {
		chunk, err := editor.Read(uint32(offset), EditorChunkBytes)
		if err != nil {
			t.Fatalf("read chunk at %d: %v", offset, err)
		}
		rebuilt.WriteString(chunk)
	}
	if rebuilt.String() != original {
		t.Fatal("chunked read did not round-trip the 1 MiB document")
	}

	// Edit a chunk in the middle, verify the edit and then restore it.
	middle := uint32(MaxEditorBytes / 2)
	replacement := strings.Repeat("Z", EditorChunkBytes)
	if _, err := editor.Replace(middle, EditorChunkBytes, replacement); err != nil {
		t.Fatalf("replace middle chunk: %v", err)
	}
	if editor.Len() != MaxEditorBytes {
		t.Fatalf("editor holds %d bytes after equal-size edit", editor.Len())
	}
	chunk, err := editor.Read(middle, EditorChunkBytes)
	if err != nil || chunk != replacement {
		t.Fatalf("middle chunk = %q, err=%v", chunk, err)
	}
	if _, err := editor.Replace(middle, EditorChunkBytes, original[middle:middle+EditorChunkBytes]); err != nil {
		t.Fatalf("restore middle chunk: %v", err)
	}
	if editor.Text() != original {
		t.Fatal("restored document differs from the 1 MiB original")
	}

	// A document above the old 64 KiB node-text cap is still one buffer.
	if editor.Len() <= MaxTextBytes {
		t.Fatalf("fixture did not exceed the node text cap: %d", editor.Len())
	}
}

func TestEditorChunkAndBufferLimits(t *testing.T) {
	editor := NewEditorState()
	if _, err := editor.Append(strings.Repeat("a", EditorChunkBytes+1)); !errors.Is(err, ErrEditorLimit) {
		t.Fatalf("oversized append error = %v, want ErrEditorLimit", err)
	}
	fillEditor(t, editor, strings.Repeat("b", MaxEditorBytes))
	if _, err := editor.Append("x"); !errors.Is(err, ErrEditorLimit) {
		t.Fatalf("overflow error = %v, want ErrEditorLimit", err)
	}
	if _, err := editor.Read(0, MaxEditorBytes); !errors.Is(err, ErrEditorLimit) {
		t.Fatalf("oversized read error = %v, want ErrEditorLimit", err)
	}
	if _, err := editor.Read(MaxEditorBytes+1, 1); !errors.Is(err, ErrEditorRange) {
		t.Fatalf("out-of-range read error = %v, want ErrEditorRange", err)
	}
	if _, err := editor.Replace(MaxEditorBytes, 1, "x"); !errors.Is(err, ErrEditorRange) {
		t.Fatalf("out-of-range replace error = %v, want ErrEditorRange", err)
	}
	if err := editor.ReplaceAll(strings.Repeat("c", MaxEditorBytes+1)); !errors.Is(err, ErrEditorLimit) {
		t.Fatalf("oversized restore error = %v, want ErrEditorLimit", err)
	}
	if editor.Len() != MaxEditorBytes {
		t.Fatalf("rejected edits changed the buffer: %d", editor.Len())
	}
}

func TestEditorDirtyRangesAndCaretMapping(t *testing.T) {
	editor := NewEditorState()
	if err := editor.ReplaceAll("alpha\nbeta\ngamma\n"); err != nil {
		t.Fatal(err)
	}
	editor.ClearDirty()

	if _, err := editor.Replace(0, 0, "X"); err != nil {
		t.Fatal(err)
	}
	if _, err := editor.Replace(6, 1, "B"); err != nil {
		t.Fatal(err)
	}
	if _, err := editor.Replace(12, 0, "!"); err != nil {
		t.Fatal(err)
	}
	if got := editor.DirtyRanges(); len(got) != 3 {
		t.Fatalf("dirty ranges = %+v, want three separate edits", got)
	}
	editor.ClearDirty()
	if got := editor.DirtyRanges(); len(got) != 0 {
		t.Fatalf("cleared dirty ranges = %+v", got)
	}

	// Adjacent edits coalesce into one dirty block.
	if _, err := editor.Replace(0, 1, "Y"); err != nil {
		t.Fatal(err)
	}
	if _, err := editor.Replace(1, 0, "Z"); err != nil {
		t.Fatal(err)
	}
	if got := editor.DirtyRanges(); len(got) != 1 || got[0] != (ByteRange{Start: 0, Length: 2}) {
		t.Fatalf("adjacent dirty ranges = %+v, want [0,2)", got)
	}

	if err := editor.SetDiagnostics([]EditorDiagnostic{
		{Start: 6, Length: 4, Severity: DiagnosticWarning, Message: "check"},
	}); err != nil {
		t.Fatal(err)
	}
	editor.SetSelection(10, 8, 10)
	if _, err := editor.Replace(0, 0, "0123456789"); err != nil {
		t.Fatal(err)
	}
	caret, from, to := editor.Selection()
	if caret != 20 || from != 18 || to != 20 {
		t.Fatalf("caret/selection after insert = %d [%d,%d), want 20 [18,20)", caret, from, to)
	}
	diagnostics := editor.Diagnostics()
	if len(diagnostics) != 1 || diagnostics[0].Start != 16 {
		t.Fatalf("diagnostics after insert = %+v, want start 16", diagnostics)
	}

	if _, err := editor.Replace(16, 4, "BETA"); err != nil {
		t.Fatal(err)
	}
	diagnostics = editor.Diagnostics()
	if len(diagnostics) != 1 || diagnostics[0].Start != 16 || diagnostics[0].Length != 4 {
		t.Fatalf("diagnostics after equal-size edit = %+v", diagnostics)
	}
}

// TestEditorDirtyRangesFollowLaterEdits proves a reported dirty range still
// addresses the same text after an earlier edit shifts it.
func TestEditorDirtyRangesFollowLaterEdits(t *testing.T) {
	editor := NewEditorState()
	if err := editor.ReplaceAll("alpha\nbeta\ngamma\n"); err != nil {
		t.Fatal(err)
	}
	editor.ClearDirty()

	if _, err := editor.Replace(6, 1, "B"); err != nil {
		t.Fatal(err)
	}
	if _, err := editor.Replace(0, 0, "HEAD "); err != nil {
		t.Fatal(err)
	}
	got := editor.DirtyRanges()
	if len(got) != 2 || got[0] != (ByteRange{Start: 0, Length: 5}) ||
		got[1] != (ByteRange{Start: 11, Length: 1}) {
		t.Fatalf("dirty ranges after a leading insert = %+v, want [0,5) [11,1)", got)
	}

	if _, err := editor.Replace(0, 2, ""); err != nil {
		t.Fatal(err)
	}
	got = editor.DirtyRanges()
	if len(got) != 2 || got[0] != (ByteRange{Start: 0, Length: 3}) ||
		got[1] != (ByteRange{Start: 9, Length: 1}) {
		t.Fatalf("dirty ranges after a leading delete = %+v, want [0,3) [9,1)", got)
	}
}

func TestEditorSpansFindAndLineMapping(t *testing.T) {
	editor := NewEditorState()
	if err := editor.ReplaceAll("first\nsecond\nthird\n"); err != nil {
		t.Fatal(err)
	}
	if err := editor.SetSpans([]EditorSpan{
		{Start: 0, Length: 5, Token: TokenSyntaxKeyword},
		{Start: 6, Length: 6, Token: TokenSyntaxString},
		{Start: 13, Length: 5, Token: TokenSyntaxError},
	}); err != nil {
		t.Fatal(err)
	}
	if got := editor.Spans(); len(got) != 3 || got[1].Token != TokenSyntaxString {
		t.Fatalf("spans = %+v", got)
	}
	if err := editor.SetSpans([]EditorSpan{{Start: 0, Length: 1, Token: Token(99)}}); err == nil {
		t.Fatal("an unknown syntax token was accepted")
	}
	if err := editor.SetFolds([]EditorFold{{StartLine: 1, EndLine: 2}}); err != nil {
		t.Fatal(err)
	}
	if got := editor.Folds(); len(got) != 1 {
		t.Fatalf("folds = %+v", got)
	}
	if err := editor.SetCompletions([]EditorCompletion{
		{Label: "hello", Insert: "hello()", Detail: "function"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := editor.Completions(); len(got) != 1 || got[0].Label != "hello" {
		t.Fatalf("completions = %+v", got)
	}

	matches := editor.Find("ir")
	if len(matches) != 2 || matches[0] != (ByteRange{Start: 1, Length: 2}) ||
		matches[1] != (ByteRange{Start: 15, Length: 2}) {
		t.Fatalf("find matches = %+v", matches)
	}
	if len(editor.Find("")) != 0 {
		t.Fatal("empty query returned matches")
	}
	if offset, ok := editor.OffsetForLine(1); !ok || offset != 6 {
		t.Fatalf("offset for line 1 = %d, %v", offset, ok)
	}
	if line, column := editor.LineForOffset(7); line != 1 || column != 1 {
		t.Fatalf("line for offset 7 = %d:%d", line, column)
	}
	if editor.LineCount() != 4 {
		t.Fatalf("line count = %d, want 4", editor.LineCount())
	}
}

func TestEditorWireRoundTrip(t *testing.T) {
	text := EncodeEditorTextRequest(EditorTextRequest{
		Node: HandleFromNode(7), Offset: 3, Remove: 2, Text: "hello",
	})
	textRequest, err := DecodeEditorTextRequest(text)
	if err != nil || textRequest.Node != HandleFromNode(7) ||
		textRequest.Offset != 3 || textRequest.Remove != 2 || textRequest.Text != "hello" {
		t.Fatalf("editor text request = %+v, err=%v", textRequest, err)
	}
	read := EncodeEditorReadRequest(EditorReadRequest{Node: IDFromNode(1), Offset: 4, Length: 8})
	readRequest, err := DecodeEditorReadRequest(read)
	if err != nil || readRequest.Offset != 4 || readRequest.Length != 8 {
		t.Fatalf("editor read request = %+v, err=%v", readRequest, err)
	}

	spans := EncodeEditorSpansRequest(EditorSpansRequest{
		Node:  IDFromNode(2),
		Spans: []EditorSpan{{Start: 0, Length: 3, Token: TokenSyntaxType}},
	})
	spanRequest, err := DecodeEditorSpansRequest(spans)
	if err != nil || len(spanRequest.Spans) != 1 || spanRequest.Spans[0].Token != TokenSyntaxType {
		t.Fatalf("spans request = %+v, err=%v", spanRequest, err)
	}
	diagnostics := EncodeEditorDiagnosticsRequest(EditorDiagnosticsRequest{
		Node: IDFromNode(2),
		Diagnostics: []EditorDiagnostic{
			{Start: 1, Length: 2, Severity: DiagnosticError, Message: "bad"},
		},
	})
	diagnosticRequest, err := DecodeEditorDiagnosticsRequest(diagnostics)
	if err != nil || len(diagnosticRequest.Diagnostics) != 1 ||
		diagnosticRequest.Diagnostics[0].Severity != DiagnosticError {
		t.Fatalf("diagnostics request = %+v, err=%v", diagnosticRequest, err)
	}
	folds := EncodeEditorFoldsRequest(EditorFoldsRequest{
		Node: IDFromNode(2), Folds: []EditorFold{{StartLine: 2, EndLine: 4}},
	})
	foldRequest, err := DecodeEditorFoldsRequest(folds)
	if err != nil || len(foldRequest.Folds) != 1 || foldRequest.Folds[0].EndLine != 4 {
		t.Fatalf("folds request = %+v, err=%v", foldRequest, err)
	}
	completions := EncodeEditorCompletionsRequest(EditorCompletionsRequest{
		Node: IDFromNode(2), Completions: []EditorCompletion{{Label: "f", Insert: "f()", Detail: "function"}},
	})
	completionRequest, err := DecodeEditorCompletionsRequest(completions)
	if err != nil || len(completionRequest.Completions) != 1 ||
		completionRequest.Completions[0].Insert != "f()" {
		t.Fatalf("completions request = %+v, err=%v", completionRequest, err)
	}

	textResponse, err := DecodeEditorTextResponse(EncodeEditorTextResponse(EditorTextResponse{
		Status: StatusOK, Offset: 2, Total: 100, Text: "chunk",
	}))
	if err != nil || textResponse.Total != 100 || textResponse.Text != "chunk" {
		t.Fatalf("text response = %+v, err=%v", textResponse, err)
	}
	dirtyResponse, err := DecodeEditorDirtyResponse(EncodeEditorDirtyResponse(EditorDirtyResponse{
		Status: StatusOK, Total: 9, Ranges: []ByteRange{{Start: 1, Length: 2}},
	}))
	if err != nil || len(dirtyResponse.Ranges) != 1 || dirtyResponse.Ranges[0].Start != 1 {
		t.Fatalf("dirty response = %+v, err=%v", dirtyResponse, err)
	}
}

func TestFilePickWireRoundTrip(t *testing.T) {
	for _, request := range []FilePickRequest{
		{Access: "read"},
		{Access: "write", Remote: true, Host: "example.test"},
	} {
		decoded, err := DecodeFilePickRequest(EncodeFilePickRequest(request))
		if err != nil || decoded != request {
			t.Fatalf("file pick request = %+v, err=%v, want %+v", decoded, err, request)
		}
	}
	if _, err := DecodeFilePickRequest(EncodeFilePickRequest(FilePickRequest{Access: "append"})); err == nil {
		t.Fatal("unknown file access was accepted")
	}
	if _, err := DecodeFilePickRequest(EncodeFilePickRequest(FilePickRequest{Access: "read", Remote: true})); err == nil {
		t.Fatal("remote pick without a host was accepted")
	}
	response, err := DecodeFilePickResponse(EncodeFilePickResponse(FilePickResponse{
		Status: StatusOK, Path: "/canonical/file", Access: "read",
	}))
	if err != nil || response.Path != "/canonical/file" || response.Access != "read" {
		t.Fatalf("file pick response = %+v, err=%v", response, err)
	}
}
