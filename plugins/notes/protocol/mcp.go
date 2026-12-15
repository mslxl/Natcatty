package protocol

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/mslxl/natcatty/plugins/notes/engine"
)

const (
	mcpToolPrefix            = "plugin.natcatty.notes."
	mcpInlineContentLimit    = 128 << 10
	mcpInlineStageLimit      = 32 << 10
	mcpImportMaxDocuments    = 50
	mcpImportMaxContentBytes = 64 << 10
	mcpDefaultReadBytes      = 8 << 10
	mcpMaxReadBytes          = engine.MaxServiceBodyChunk
	mcpDefaultPageLimit      = 50
	mcpMaxPageLimit          = 200
)

type mcpError struct {
	code       string
	message    string
	structured any
}

func (e *mcpError) Error() string { return e.message }

type mcpErrorEnvelope struct {
	IsError           bool   `json:"isError"`
	Code              string `json:"code"`
	Message           string `json:"message"`
	StructuredContent any    `json:"structuredContent,omitempty"`
}

type mcpNoteSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	GroupID   string `json:"group_id"`
	GroupPath string `json:"group_path"`
	OrderKey  int64  `json:"order_key"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	BodyBytes int    `json:"body_bytes"`
}

type mcpNoteMeta struct {
	mcpNoteSummary
	BodySHA256 string `json:"body_sha256"`
}

func summarizeMCPNote(summary engine.NoteSummary) mcpNoteSummary {
	return mcpNoteSummary{
		ID: summary.ID, Title: summary.Title,
		GroupID: summary.GroupID, GroupPath: summary.GroupPath,
		OrderKey: summary.OrderKey, Revision: summary.Revision,
		CreatedAt: summary.CreatedAt, UpdatedAt: summary.UpdatedAt,
		BodyBytes: summary.BodyBytes,
	}
}

func metaMCPNote(summary engine.NoteSummary, sha256 string) mcpNoteMeta {
	return mcpNoteMeta{mcpNoteSummary: summarizeMCPNote(summary), BodySHA256: sha256}
}

func MCP(note *engine.Engine, tool string, raw []byte) []byte {
	if note == nil {
		return mcpFailure(fails(engine.KindUnavailable, "Note engine is unavailable"))
	}
	local, ok := mcpLocalTool(tool)
	if !ok {
		return mcpFailure(failInput("unknown Note MCP tool"))
	}
	adapter := mcpAdapter{note: note}
	var result any
	var err error
	switch local {
	case "list":
		result, err = adapter.list(raw)
	case "get":
		result, err = adapter.get(raw)
	case "create":
		result, err = adapter.create(raw)
	case "update":
		result, err = adapter.update(raw)
	case "delete":
		result, err = adapter.delete(raw)
	case "import":
		result, err = adapter.importDocuments(raw)
	default:
		err = failInput("unknown Note MCP tool")
	}
	if err != nil {
		return mcpFailure(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return mcpFailure(fails(engine.KindInternal, "Note operation result could not be encoded"))
	}
	return encoded
}

func mcpLocalTool(tool string) (string, bool) {
	if !strings.HasPrefix(tool, mcpToolPrefix) {
		return "", false
	}
	local := strings.TrimPrefix(tool, mcpToolPrefix)
	switch local {
	case "list", "get", "create", "update", "delete", "import":
		return local, true
	default:
		return "", false
	}
}

func mcpFailure(err error) []byte {
	envelope := mcpErrorEnvelope{IsError: true, Code: "internal", Message: "Note operation failed"}
	switch typed := err.(type) {
	case *mcpError:
		if typed.code != "" {
			envelope.Code = typed.code
		}
		if typed.message != "" {
			envelope.Message = typed.message
		}
		envelope.StructuredContent = typed.structured
	case *engine.Error:
		envelope.Code = mcpCode(typed.Kind)
		if typed.Message != "" {
			envelope.Message = typed.Message
		}
	}
	envelope.Message = boundedMessage(envelope.Message, 2048)
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return []byte(`{"isError":true,"code":"internal","message":"Note operation failed"}`)
	}
	return encoded
}

func mcpCode(kind engine.Kind) string {
	switch kind {
	case engine.KindBadRequest, engine.KindUnsupportedType:
		return "invalid-argument"
	case engine.KindNotFound:
		return "not-found"
	case engine.KindConflict, engine.KindBusy:
		return "conflict"
	case engine.KindTooLarge, engine.KindQuota:
		return "limit"
	case engine.KindUnavailable:
		return "unavailable"
	default:
		return "internal"
	}
}

type mcpAdapter struct {
	note *engine.Engine
}

func (a mcpAdapter) list(raw []byte) (any, error) {
	var args struct {
		Query              *string `json:"query"`
		Group              *string `json:"group"`
		GroupID            *string `json:"group_id"`
		IncludeDescendants bool    `json:"include_descendants"`
		Limit              *int    `json:"limit"`
		Cursor             string  `json:"cursor"`
	}
	if err := decodeStrictArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Group != nil && args.GroupID != nil {
		return nil, failInput("group and group_id are mutually exclusive")
	}
	limit, err := mcpPageLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	filter, err := resolveGroupFilter(a.note, args.GroupID, args.Group)
	if err != nil {
		return nil, err
	}
	query := strings.TrimSpace(stringOrEmpty(args.Query))
	var items []engine.NoteSummary
	var next string
	if query == "" {
		page, err := a.note.ListNotesFiltered(args.Cursor, limit, filter, args.IncludeDescendants)
		if err != nil {
			return nil, err
		}
		items = page.Items
		next = page.NextCursor
	} else {
		if len(query) > 256 || len(strings.Fields(strings.ToLower(query))) > 16 {
			return nil, fails(engine.KindTooLarge, "search query exceeds 256 bytes or 16 tokens")
		}
		page, err := a.note.SearchNotesFiltered(query, args.Cursor, limit, filter, args.IncludeDescendants)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			items = append(items, item.NoteSummary)
		}
		next = page.NextCursor
	}
	notes := make([]mcpNoteSummary, 0, len(items))
	for _, item := range items {
		notes = append(notes, summarizeMCPNote(item))
	}
	result := map[string]any{"ok": true, "notes": notes}
	if next != "" {
		result["next_cursor"] = next
	}
	return result, nil
}

func (a mcpAdapter) get(raw []byte) (any, error) {
	var args struct {
		NoteID           string `json:"note_id"`
		Offset           *int   `json:"offset"`
		MaxBytes         *int   `json:"max_bytes"`
		ExpectedRevision *int64 `json:"expected_revision"`
		IncludeBody      *bool  `json:"include_body"`
	}
	if err := decodeStrictArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.NoteID == "" {
		return nil, failInput("note_id is required")
	}
	includeBody := true
	if args.IncludeBody != nil {
		includeBody = *args.IncludeBody
	}
	if !includeBody {
		if args.Offset != nil || args.MaxBytes != nil {
			return nil, failInput("offset and max_bytes require include_body")
		}
		summary, hash, err := a.note.InspectNote(args.NoteID, args.ExpectedRevision)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "note": metaMCPNote(summary, hash)}, nil
	}
	offset := 0
	if args.Offset != nil {
		offset = *args.Offset
	}
	if offset < 0 {
		return nil, failInput("offset must not be negative")
	}
	maxBytes := mcpDefaultReadBytes
	if args.MaxBytes != nil {
		maxBytes = *args.MaxBytes
		if maxBytes < 4 {
			return nil, failInput("max_bytes must be at least 4")
		}
		if maxBytes > mcpMaxReadBytes {
			return nil, fails(engine.KindTooLarge, "max_bytes must be at most 65536")
		}
	}
	result, err := a.note.ReadNoteBodyChecked(args.NoteID, offset, maxBytes, args.ExpectedRevision)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":          true,
		"note":        metaMCPNote(result.Note, result.BodySHA256),
		"body":        result.Body,
		"offset":      result.Offset,
		"next_offset": result.NextOffset,
		"eof":         result.EOF,
		"total_bytes": result.TotalBytes,
	}, nil
}

func (a mcpAdapter) create(raw []byte) (any, error) {
	var args struct {
		Title    string  `json:"title"`
		Content  *string `json:"content"`
		Group    *string `json:"group"`
		GroupID  *string `json:"group_id"`
		OrderKey *int64  `json:"order_key"`
	}
	if err := decodeStrictArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Group != nil && args.GroupID != nil {
		return nil, failInput("group and group_id are mutually exclusive")
	}
	title, err := engine.NormalizeTitle(args.Title)
	if err != nil {
		return nil, err
	}
	groupPath, err := normalizedMCPGroupPath(args.Group)
	if err != nil {
		return nil, err
	}
	if args.Content != nil {
		if err := validateMCPContent(*args.Content); err != nil {
			return nil, err
		}
	}
	draftID := ""
	var body *string
	if args.Content != nil {
		if len(*args.Content) > mcpInlineStageLimit {
			draftID, err = stageMCPBody(a.note, *args.Content, "", nil)
			if err != nil {
				return nil, err
			}
		} else {
			body = args.Content
		}
	}
	summary, err := a.note.CreateNoteWithGroup(engine.NoteCreateArgs{
		Title: title, Body: body, DraftID: draftID,
		GroupID: args.GroupID, GroupPath: groupPath, OrderKey: args.OrderKey,
	})
	if err != nil {
		if draftID != "" {
			_ = a.note.AbortBodyDraft(draftID)
		}
		return nil, err
	}
	return map[string]any{"ok": true, "note": summarizeMCPNote(summary)}, nil
}

func (a mcpAdapter) update(raw []byte) (any, error) {
	var args struct {
		NoteID           string  `json:"note_id"`
		ExpectedRevision *int64  `json:"expected_revision"`
		Title            *string `json:"title"`
		Content          *string `json:"content"`
		Group            *string `json:"group"`
		GroupID          *string `json:"group_id"`
		OrderKey         *int64  `json:"order_key"`
	}
	if err := decodeStrictArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ExpectedRevision == nil {
		return nil, failInput("expected_revision is required")
	}
	if args.Group != nil && args.GroupID != nil {
		return nil, failInput("group and group_id are mutually exclusive")
	}
	if args.Title == nil && args.Content == nil && args.Group == nil &&
		args.GroupID == nil && args.OrderKey == nil {
		return nil, failInput("update needs at least one mutable field")
	}
	var title *string
	if args.Title != nil {
		normalized, err := engine.NormalizeTitle(*args.Title)
		if err != nil {
			return nil, err
		}
		title = &normalized
	}
	groupPath, err := normalizedMCPGroupPath(args.Group)
	if err != nil {
		return nil, err
	}
	if args.Content != nil {
		if err := validateMCPContent(*args.Content); err != nil {
			return nil, err
		}
	}
	draftID := ""
	var body *string
	if args.Content != nil {
		if len(*args.Content) > mcpInlineStageLimit {
			draftID, err = stageMCPBody(a.note, *args.Content, args.NoteID, args.ExpectedRevision)
			if err != nil {
				return nil, err
			}
		} else {
			body = args.Content
		}
	}
	summary, err := a.note.UpdateNoteWithGroup(engine.NoteUpdateArgs{
		ID: args.NoteID, ExpectedRevision: *args.ExpectedRevision,
		Title: title, Body: body, DraftID: draftID,
		GroupID: args.GroupID, GroupPath: groupPath, OrderKey: args.OrderKey,
	})
	if err != nil {
		if draftID != "" {
			_ = a.note.AbortBodyDraft(draftID)
		}
		return nil, err
	}
	return map[string]any{"ok": true, "note": summarizeMCPNote(summary)}, nil
}

func (a mcpAdapter) delete(raw []byte) (any, error) {
	var args struct {
		NoteID           string `json:"note_id"`
		ExpectedRevision *int64 `json:"expected_revision"`
	}
	if err := decodeStrictArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.ExpectedRevision == nil {
		return nil, failInput("expected_revision is required")
	}
	if err := a.note.DeleteNote(args.NoteID, *args.ExpectedRevision); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "note_id": args.NoteID, "deleted": true}, nil
}

func (a mcpAdapter) importDocuments(raw []byte) (any, error) {
	var args struct {
		Content   *string `json:"content"`
		FileName  *string `json:"file_name"`
		Title     *string `json:"title"`
		Documents *string `json:"documents"`
		Group     *string `json:"group"`
		GroupID   *string `json:"group_id"`
	}
	if err := decodeStrictArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Group != nil && args.GroupID != nil {
		return nil, failInput("group and group_id are mutually exclusive")
	}
	if (args.Content == nil) == (args.Documents == nil) {
		return nil, failInput("provide exactly one of content and documents")
	}
	documents := make([]mcpImportDocument, 0, 1)
	if args.Documents != nil {
		if args.FileName != nil || args.Title != nil {
			return nil, failInput("file_name and title are only valid with content")
		}
		if err := decodeStrictJSON([]byte(*args.Documents), &documents); err != nil {
			return nil, failInput("documents must be a JSON array")
		}
	} else {
		documents = append(documents, mcpImportDocument{
			FileName: args.FileName, Content: args.Content, Title: args.Title,
		})
	}
	if len(documents) == 0 {
		return nil, failInput("documents must contain at least one document")
	}
	if len(documents) > mcpImportMaxDocuments {
		return nil, fails(engine.KindTooLarge, "import is limited to 50 documents")
	}
	groupPath, err := normalizedMCPGroupPath(args.Group)
	if err != nil {
		return nil, err
	}
	if args.GroupID != nil && *args.GroupID != "" {
		if _, err := a.note.GetGroup(*args.GroupID); err != nil {
			return nil, err
		}
	}
	prepared := make([]mcpPreparedDocument, 0, len(documents))
	totalBytes := 0
	for _, document := range documents {
		if document.Content == nil {
			return nil, failInput("each document requires content")
		}
		if !utf8.ValidString(*document.Content) {
			return nil, failInput("document content must be valid UTF-8")
		}
		totalBytes += len(*document.Content)
		title, err := importDocumentTitle(*document.Content, document.Title, document.FileName)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, mcpPreparedDocument{title: title, content: *document.Content})
	}
	if totalBytes > mcpImportMaxContentBytes {
		return nil, fails(engine.KindTooLarge, "import content is limited to 64 KiB")
	}
	imported := make([]mcpNoteSummary, 0, len(prepared))
	for index, document := range prepared {
		draftID := ""
		var body *string
		if len(document.content) > mcpInlineStageLimit {
			draftID, err = stageMCPBody(a.note, document.content, "", nil)
			if err != nil {
				return nil, importFailure(imported, index, err)
			}
		} else {
			content := document.content
			body = &content
		}
		summary, err := a.note.CreateNoteWithGroup(engine.NoteCreateArgs{
			Title: document.title, Body: body, DraftID: draftID,
			GroupID: args.GroupID, GroupPath: groupPath,
		})
		if err != nil {
			if draftID != "" {
				_ = a.note.AbortBodyDraft(draftID)
			}
			return nil, importFailure(imported, index, err)
		}
		imported = append(imported, summarizeMCPNote(summary))
	}
	return map[string]any{"ok": true, "imported": imported, "count": len(imported)}, nil
}

type mcpImportDocument struct {
	FileName *string `json:"file_name"`
	Content  *string `json:"content"`
	Title    *string `json:"title"`
}

type mcpPreparedDocument struct {
	title   string
	content string
}

func importFailure(imported []mcpNoteSummary, index int, err error) error {
	if len(imported) == 0 {
		return err
	}
	detail := mcpErrorMessage(err)
	if !strings.HasSuffix(detail, ".") {
		detail += "."
	}
	message := fmt.Sprintf("Imported %d Notes; document %d failed: %s", len(imported), index+1, detail)
	return &mcpError{
		code:    "partial",
		message: message,
		structured: map[string]any{
			"ok":           false,
			"imported":     imported,
			"failed_index": index,
		},
	}
}

func mcpErrorMessage(err error) string {
	switch typed := err.(type) {
	case *mcpError:
		if typed.message != "" {
			return typed.message
		}
	case *engine.Error:
		if typed.Message != "" {
			return typed.Message
		}
	}
	return "Note operation failed"
}

func importDocumentTitle(content string, explicit, fileName *string) (string, error) {
	if explicit != nil {
		if title := strings.TrimSpace(*explicit); title != "" {
			return engine.NormalizeTitle(title)
		}
	}
	if title := titleFromMarkdown(content); title != "" {
		return engine.NormalizeTitle(title)
	}
	if fileName != nil {
		if title := titleFromFileName(*fileName); title != "" {
			return engine.NormalizeTitle(title)
		}
	}
	return "", failInput("each imported document needs a title, level-one heading, or file_name")
}

func titleFromMarkdown(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "# ") {
			continue
		}
		if title := strings.TrimSpace(line[2:]); title != "" {
			return title
		}
	}
	return ""
}

func titleFromFileName(fileName string) string {
	if strings.TrimSpace(fileName) == "" {
		return ""
	}
	base := path.Base(strings.ReplaceAll(fileName, `\`, "/"))
	base = strings.TrimSuffix(base, path.Ext(base))
	return strings.TrimSpace(base)
}

func normalizedMCPGroupPath(group *string) (*string, error) {
	if group == nil {
		return nil, nil
	}
	normalized, err := engine.NormalizeGroupPath(*group)
	if err != nil {
		return nil, err
	}
	return &normalized, nil
}

func validateMCPContent(content string) error {
	if !utf8.ValidString(content) {
		return failInput("content must be valid UTF-8")
	}
	if len(content) > mcpInlineContentLimit {
		return fails(engine.KindTooLarge, "content is limited to 128 KiB")
	}
	return nil
}

func mcpPageLimit(limit *int) (int, error) {
	if limit == nil {
		return mcpDefaultPageLimit, nil
	}
	if *limit < 1 || *limit > mcpMaxPageLimit {
		return 0, fails(engine.KindTooLarge, "limit must be between 1 and 200")
	}
	return *limit, nil
}

func stageMCPBody(note *engine.Engine, content, noteID string, expectedRevision *int64) (string, error) {
	revision := int64(0)
	if expectedRevision != nil {
		revision = *expectedRevision
	}
	draftID, _, _, _, err := note.BeginBodyDraft(noteID, revision, len(content))
	if err != nil {
		return "", err
	}
	for offset := 0; offset < len(content); {
		end := offset + mcpInlineStageLimit
		if end > len(content) {
			end = len(content)
		}
		for end > offset && end < len(content) && !utf8.RuneStart(content[end]) {
			end--
		}
		if end <= offset {
			_ = note.AbortBodyDraft(draftID)
			return "", fails(engine.KindInternal, "body chunk exceeds the UTF-8 chunk limit")
		}
		if _, err := note.WriteBodyDraft(draftID, offset, content[offset:end]); err != nil {
			_ = note.AbortBodyDraft(draftID)
			return "", err
		}
		offset = end
	}
	return draftID, nil
}
