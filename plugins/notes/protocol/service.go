package protocol

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/mslxl/natcatty/plugins/notes/engine"
)

type providerEnvelope struct {
	Code    string          `json:"code"`
	Message string          `json:"message,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type providerRequest struct {
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload"`
}

type serviceNote struct {
	engine.NoteSummary
	BodySHA256 string `json:"bodySha256"`
}

func Service(note *engine.Engine, requestRaw []byte) []byte {
	if note == nil {
		return serviceFailure(fails(engine.KindUnavailable, "Note engine is unavailable"))
	}
	var request providerRequest
	if err := decodeArgs(requestRaw, &request); err != nil || request.Method == "" {
		return serviceFailure(failInput("provider request is malformed"))
	}
	data, err := service(note, request.Method, request.Payload)
	if err != nil {
		return serviceFailure(err)
	}
	return serviceSuccess(data)
}

func serviceSuccess(data any) []byte {
	encoded, err := json.Marshal(data)
	if err != nil {
		return serviceFailure(fails(engine.KindInternal, "Note service result could not be encoded"))
	}
	response, _ := json.Marshal(providerEnvelope{Code: "ok", Data: encoded})
	return response
}

func serviceFailure(err error) []byte {
	kind := engine.KindInternal
	message := "Note operation failed"
	if typed, ok := err.(*engine.Error); ok {
		kind = typed.Kind
		message = typed.Message
	}
	code := "internal"
	switch kind {
	case engine.KindBadRequest:
		code = "invalid-argument"
	case engine.KindNotFound:
		code = "not-found"
	case engine.KindConflict, engine.KindBusy:
		code = "conflict"
	case engine.KindTooLarge, engine.KindQuota:
		code = "limit"
	case engine.KindUnsupportedType:
		code = "invalid-argument"
	case engine.KindUnavailable:
		code = "unavailable"
	}
	response, _ := json.Marshal(providerEnvelope{
		Code: code, Message: boundedMessage(message, 2048),
	})
	return response
}

func service(note *engine.Engine, method string, raw []byte) (any, error) {
	switch method {
	case "notes_list":
		var args struct {
			GroupID            *string `json:"groupId"`
			GroupPath          *string `json:"groupPath"`
			IncludeDescendants bool    `json:"includeDescendants"`
			Limit              *int    `json:"limit"`
			Cursor             string  `json:"cursor"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		limit, err := serviceLimit(args.Limit)
		if err != nil {
			return nil, err
		}
		filter, err := resolveGroupFilter(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		page, err := note.ListNotesFiltered(args.Cursor, limit, filter, args.IncludeDescendants)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"notes": page.Items}
		if page.NextCursor != "" {
			result["nextCursor"] = page.NextCursor
		}
		return result, nil
	case "notes_search":
		var args struct {
			Query              *string `json:"query"`
			GroupID            *string `json:"groupId"`
			GroupPath          *string `json:"groupPath"`
			IncludeDescendants bool    `json:"includeDescendants"`
			Limit              *int    `json:"limit"`
			Cursor             string  `json:"cursor"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.Query == nil {
			return nil, failInput("query is required")
		}
		limit, err := serviceLimit(args.Limit)
		if err != nil {
			return nil, err
		}
		filter, err := resolveGroupFilter(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		page, err := note.SearchNotesFiltered(*args.Query, args.Cursor, limit, filter, args.IncludeDescendants)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"notes": page.Items}
		if page.NextCursor != "" {
			result["nextCursor"] = page.NextCursor
		}
		return result, nil
	case "note_get":
		var args struct {
			NoteID string `json:"noteId"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		summary, _, hash, err := note.GetNote(args.NoteID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"note": serviceNote{NoteSummary: summary, BodySHA256: hash}}, nil
	case "note_read":
		var args struct {
			NoteID           string `json:"noteId"`
			Offset           *int   `json:"offset"`
			MaxBytes         *int   `json:"maxBytes"`
			ExpectedRevision *int64 `json:"expectedRevision"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		offset := 0
		if args.Offset != nil {
			offset = *args.Offset
		}
		if offset < 0 {
			return nil, failInput("body offset must not be negative")
		}
		maximum := engine.MaxServiceBodyChunk
		if args.MaxBytes != nil {
			maximum = *args.MaxBytes
		}
		if maximum < 4 {
			return nil, failInput("note_read maxBytes must be at least 4")
		}
		if maximum > engine.MaxServiceBodyChunk {
			return nil, fails(engine.KindTooLarge, "note_read maxBytes must be 4..65536")
		}
		result, err := note.ReadNoteBodyChecked(args.NoteID, offset, maximum, args.ExpectedRevision)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"noteId": args.NoteID, "revision": result.Revision, "offset": result.Offset,
			"nextOffset": result.NextOffset, "eof": result.EOF, "body": result.Body,
		}, nil
	case "groups_list":
		var args struct {
			GroupID            *string `json:"groupId"`
			GroupPath          *string `json:"groupPath"`
			IncludeDescendants bool    `json:"includeDescendants"`
			Limit              *int    `json:"limit"`
			Cursor             string  `json:"cursor"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		limit, err := serviceLimit(args.Limit)
		if err != nil {
			return nil, err
		}
		filter, err := resolveGroupFilter(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		page, err := note.ListGroupsFiltered(args.Cursor, limit, filter, args.IncludeDescendants)
		if err != nil {
			return nil, err
		}
		result := map[string]any{"groups": page.Items}
		if page.NextCursor != "" {
			result["nextCursor"] = page.NextCursor
		}
		return result, nil
	case "notes_create":
		var args struct {
			Title       string  `json:"title"`
			Body        *string `json:"body"`
			BodyDraftID string  `json:"bodyDraftId"`
			GroupID     *string `json:"groupId"`
			GroupPath   *string `json:"groupPath"`
			OrderKey    *int64  `json:"orderKey"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.Body != nil && args.BodyDraftID != "" {
			return nil, failInput("body and bodyDraftId are mutually exclusive")
		}
		if args.GroupID != nil && args.GroupPath != nil {
			return nil, failInput("groupId and groupPath are mutually exclusive")
		}
		if args.Body != nil {
			if !utf8.ValidString(*args.Body) {
				return nil, failInput("inline body must be valid UTF-8")
			}
			if len(*args.Body) > 32<<10 {
				return nil, fails(engine.KindTooLarge, "inline body is limited to 32 KiB")
			}
		}
		created, err := note.CreateNoteWithGroup(engine.NoteCreateArgs{
			Title: args.Title, Body: args.Body, DraftID: args.BodyDraftID,
			GroupID: args.GroupID, GroupPath: args.GroupPath, OrderKey: args.OrderKey,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"note": created}, nil
	case "notes_update":
		var args struct {
			NoteID           string  `json:"noteId"`
			ExpectedRevision *int64  `json:"expectedRevision"`
			Title            *string `json:"title"`
			Body             *string `json:"body"`
			BodyDraftID      string  `json:"bodyDraftId"`
			GroupID          *string `json:"groupId"`
			GroupPath        *string `json:"groupPath"`
			OrderKey         *int64  `json:"orderKey"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.ExpectedRevision == nil {
			return nil, failInput("expectedRevision is required")
		}
		if args.Body != nil && args.BodyDraftID != "" {
			return nil, failInput("body and bodyDraftId are mutually exclusive")
		}
		if args.GroupID != nil && args.GroupPath != nil {
			return nil, failInput("groupId and groupPath are mutually exclusive")
		}
		if args.Title == nil && args.Body == nil && args.BodyDraftID == "" &&
			args.GroupID == nil && args.GroupPath == nil && args.OrderKey == nil {
			return nil, failInput("notes_update needs at least one mutable field")
		}
		if args.Body != nil {
			if !utf8.ValidString(*args.Body) {
				return nil, failInput("inline body must be valid UTF-8")
			}
			if len(*args.Body) > 32<<10 {
				return nil, fails(engine.KindTooLarge, "inline body is limited to 32 KiB")
			}
		}
		updated, err := note.UpdateNoteWithGroup(engine.NoteUpdateArgs{
			ID: args.NoteID, ExpectedRevision: *args.ExpectedRevision,
			Title: args.Title, Body: args.Body, DraftID: args.BodyDraftID,
			GroupID: args.GroupID, GroupPath: args.GroupPath, OrderKey: args.OrderKey,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"note": updated}, nil
	case "notes_delete":
		var args struct {
			NoteID           string `json:"noteId"`
			ExpectedRevision *int64 `json:"expectedRevision"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.ExpectedRevision == nil {
			return nil, failInput("expectedRevision is required")
		}
		if err := note.DeleteNote(args.NoteID, *args.ExpectedRevision); err != nil {
			return nil, err
		}
		return map[string]any{"noteId": args.NoteID, "deleted": true}, nil
	case "groups_create":
		var args struct {
			Path     string `json:"path"`
			OrderKey *int64 `json:"orderKey"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		group, created, err := note.CreateGroupOrder(args.Path, args.OrderKey)
		if err != nil {
			return nil, err
		}
		return map[string]any{"group": group, "createdGroups": created}, nil
	case "groups_rename":
		var args struct {
			GroupID          *string `json:"groupId"`
			GroupPath        *string `json:"groupPath"`
			NewPath          string  `json:"newPath"`
			ExpectedRevision *int64  `json:"expectedRevision"`
			OrderKey         *int64  `json:"orderKey"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.ExpectedRevision == nil {
			return nil, failInput("expectedRevision is required")
		}
		id, err := resolveGroupIdentity(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		group, created, err := note.RenameGroupWithAncestors(id, *args.ExpectedRevision, args.NewPath, args.OrderKey)
		if err != nil {
			return nil, err
		}
		return map[string]any{"group": group, "createdGroups": created}, nil
	case "groups_delete":
		var args struct {
			GroupID          *string `json:"groupId"`
			GroupPath        *string `json:"groupPath"`
			ExpectedRevision *int64  `json:"expectedRevision"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.ExpectedRevision == nil {
			return nil, failInput("expectedRevision is required")
		}
		id, err := resolveGroupIdentity(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		deletedAt, revision, err := note.DeleteGroupResult(id, *args.ExpectedRevision)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"groupId": id, "revision": revision,
			"deletedAt": time.Unix(0, deletedAt).UTC().Format(time.RFC3339Nano),
		}, nil
	case "note_body_begin":
		var args struct {
			NoteID           *string `json:"noteId"`
			ExpectedRevision *int64  `json:"expectedRevision"`
			BodyBytes        *int    `json:"bodyBytes"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.BodyBytes == nil {
			return nil, failInput("bodyBytes is required")
		}
		noteID := stringOrEmpty(args.NoteID)
		revision := int64(0)
		if args.ExpectedRevision != nil {
			revision = *args.ExpectedRevision
		}
		if noteID == "" && args.ExpectedRevision != nil {
			return nil, failInput("a create draft has no expectedRevision")
		}
		if noteID != "" && args.ExpectedRevision == nil {
			return nil, failInput("an update draft requires expectedRevision")
		}
		draftID, generatedNoteID, currentRevision, _, err := note.BeginBodyDraft(noteID, revision, *args.BodyBytes)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"draftId": draftID, "noteId": generatedNoteID,
			"revision": currentRevision, "maxBytes": 32 << 10,
		}, nil
	case "note_body_write":
		var args struct {
			DraftID string `json:"draftId"`
			Offset  int    `json:"offset"`
			Data    string `json:"data"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if len(args.Data) > 32<<10 {
			return nil, fails(engine.KindTooLarge, "body draft chunks are limited to 32 KiB")
		}
		received, err := note.WriteBodyDraft(args.DraftID, args.Offset, args.Data)
		if err != nil {
			return nil, err
		}
		return map[string]any{"draftId": args.DraftID, "nextOffset": args.Offset + received}, nil
	case "note_body_abort":
		var args struct {
			DraftID string `json:"draftId"`
		}
		if err := decodeStrictArgs(raw, &args); err != nil {
			return nil, err
		}
		if err := note.AbortBodyDraft(args.DraftID); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	default:
		return nil, failInput("unknown service method")
	}
}

func resolveGroupFilter(note *engine.Engine, groupID, groupPath *string) (*string, error) {
	if groupID != nil && groupPath != nil {
		return nil, failInput("groupId and groupPath are mutually exclusive")
	}
	if groupPath == nil {
		return groupID, nil
	}
	group, found, err := note.ResolveGroupPath(*groupPath)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fails(engine.KindNotFound, "Note Group path does not exist")
	}
	id := group.ID
	return &id, nil
}

func serviceLimit(limit *int) (int, error) {
	if limit == nil {
		return 0, nil
	}
	if *limit < 1 || *limit > 200 {
		return 0, fails(engine.KindTooLarge, "limit must be between 1 and 200")
	}
	return *limit, nil
}

func resolveGroupIdentity(note *engine.Engine, groupID, groupPath *string) (string, error) {
	if (groupID == nil) == (groupPath == nil) {
		return "", failInput("provide exactly one of groupId and groupPath")
	}
	if groupID != nil {
		if *groupID == "" {
			return "", failInput("the Vault root is not a Note Group")
		}
		return *groupID, nil
	}
	group, found, err := note.ResolveGroupPath(*groupPath)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fails(engine.KindNotFound, "Note Group path does not exist")
	}
	if group.ID == "" {
		return "", failInput("the Vault root is not a Note Group")
	}
	return group.ID, nil
}
