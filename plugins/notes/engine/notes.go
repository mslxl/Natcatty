package engine

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	noteCursorVersion = 1
	noteCursorList    = "notes_list"
	noteCursorSearch  = "notes_search"
)

type NotePage struct {
	Items      []NoteSummary `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type SearchPage struct {
	Items      []SearchItem `json:"items"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

type BodyReadResult struct {
	Note       NoteSummary
	BodySHA256 string
	Body       string
	Offset     int
	NextOffset int
	EOF        bool
	Revision   int64
	TotalBytes int
}

type NoteCreateArgs struct {
	Title     string
	Body      *string
	DraftID   string
	GroupID   *string
	GroupPath *string
	OrderKey  *int64
	HostLinks *[]HostLink
}

type NoteUpdateArgs struct {
	ID               string
	ExpectedRevision int64
	Title            *string
	Body             *string
	DraftID          string
	GroupID          *string
	GroupPath        *string
	OrderKey         *int64
	HostLinks        *[]HostLink
}

type noteCursor struct {
	Version  int    `json:"v"`
	Kind     string `json:"k"`
	Filter   string `json:"f"`
	OrderKey int64  `json:"o"`
	Title    string `json:"t"`
	ID       string `json:"i"`
}

func NormalizeTitle(value string) (string, error) {
	return normalizeTitle(value)
}

func NormalizeGroupPath(value string) (string, error) {
	return normalizePath(value)
}

func (e *Engine) ListNotes(cursor string, limit int, groupID *string) (NotePage, error) {
	return e.ListNotesFiltered(cursor, limit, groupID, false)
}

func (e *Engine) ListNotesFiltered(cursor string, limit int, groupID *string, includeDescendants bool) (NotePage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return NotePage{}, err
	}
	limit, err := validateLimit(limit)
	if err != nil {
		return NotePage{}, err
	}
	if includeDescendants && groupID == nil {
		return NotePage{}, fail(KindBadRequest, "includeDescendants requires a group filter")
	}
	if _, err := e.validateGroupFilter(groupID); err != nil {
		return NotePage{}, err
	}
	digest := noteCursorDigest(noteCursorList, groupID, includeDescendants, "")
	after, err := decodeNoteCursor(cursor, noteCursorList, digest)
	if err != nil {
		return NotePage{}, err
	}
	items := make([]NoteSummary, 0, limit+1)
	err = e.walk("nm.", func(key string) error {
		meta, found, err := e.readNoteByKey(key)
		if err != nil || !found {
			return err
		}
		effective, err := e.effectiveGroup(meta.GroupID)
		if err != nil {
			return err
		}
		meta.GroupID = effective
		matched, err := e.groupFilterMatches(effective, groupID, includeDescendants)
		if err != nil || !matched {
			return err
		}
		if after != nil && compareNoteMeta(meta, *after) <= 0 {
			return nil
		}
		path, err := e.groupPath(effective)
		if err != nil {
			return err
		}
		items = insertNoteSummary(items, meta.Summary(path), limit+1)
		return nil
	})
	if err != nil {
		return NotePage{}, err
	}
	return boundedNotePage(items, limit, noteCursorList, digest)
}

func (e *Engine) SearchNotes(query, cursor string, limit int) (SearchPage, error) {
	return e.SearchNotesFiltered(query, cursor, limit, nil, false)
}

func (e *Engine) SearchNotesFiltered(query, cursor string, limit int, groupID *string, includeDescendants bool) (SearchPage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return SearchPage{}, err
	}
	limit, err := validateLimit(limit)
	if err != nil {
		return SearchPage{}, err
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(query) > 256 || len(tokens) > 16 {
		return SearchPage{}, fail(KindTooLarge, "search query exceeds 256 bytes or 16 tokens")
	}
	if includeDescendants && groupID == nil {
		return SearchPage{}, fail(KindBadRequest, "includeDescendants requires a group filter")
	}
	if _, err := e.validateGroupFilter(groupID); err != nil {
		return SearchPage{}, err
	}
	digest := noteCursorDigest(noteCursorSearch, groupID, includeDescendants, query)
	after, err := decodeNoteCursor(cursor, noteCursorSearch, digest)
	if err != nil {
		return SearchPage{}, err
	}
	items := make([]SearchItem, 0, limit+1)
	err = e.walk("nm.", func(key string) error {
		meta, found, err := e.readNoteByKey(key)
		if err != nil || !found {
			return err
		}
		effective, err := e.effectiveGroup(meta.GroupID)
		if err != nil {
			return err
		}
		meta.GroupID = effective
		matched, err := e.groupFilterMatches(effective, groupID, includeDescendants)
		if err != nil || !matched {
			return err
		}
		if after != nil && compareNoteMeta(meta, *after) <= 0 {
			return nil
		}
		path, err := e.groupPath(effective)
		if err != nil {
			return err
		}
		item := SearchItem{NoteSummary: meta.Summary(path)}
		if len(tokens) > 0 {
			haystack := strings.ToLower(meta.Title + "\n" + path)
			unmatched := make([]string, 0, len(tokens))
			for _, token := range tokens {
				if !strings.Contains(haystack, token) {
					unmatched = append(unmatched, token)
				}
			}
			var body []byte
			if len(unmatched) > 0 {
				body, err = e.readBody(meta)
				if err != nil {
					return err
				}
				lowerBody := strings.ToLower(string(body))
				for _, token := range unmatched {
					if !strings.Contains(lowerBody, token) {
						return nil
					}
				}
			}
			if len(body) > 0 {
				for _, token := range tokens {
					if snippetText := snippet(string(body), token); snippetText != "" {
						item.Snippet = snippetText
						break
					}
				}
			}
		}
		items = insertSearchItem(items, item, limit+1)
		return nil
	})
	if err != nil {
		return SearchPage{}, err
	}
	return boundedSearchPage(items, limit, digest)
}

func (e *Engine) GetNote(id string) (NoteSummary, int, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return NoteSummary{}, 0, "", err
	}
	meta, err := e.mustNote(id)
	if err != nil {
		return NoteSummary{}, 0, "", err
	}
	summary, err := e.noteSummary(meta)
	if err != nil {
		return NoteSummary{}, 0, "", err
	}
	return summary, meta.BodyBytes, meta.BodySHA256, nil
}

func (e *Engine) InspectNote(id string, expectedRevision *int64) (NoteSummary, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return NoteSummary{}, "", err
	}
	meta, err := e.mustNote(id)
	if err != nil {
		return NoteSummary{}, "", err
	}
	if expectedRevision != nil && meta.Revision != *expectedRevision {
		return NoteSummary{}, "", fail(KindConflict, "Note revision changed; re-read the Note")
	}
	summary, err := e.noteSummary(meta)
	if err != nil {
		return NoteSummary{}, "", err
	}
	return summary, meta.BodySHA256, nil
}

func (e *Engine) ReadNoteBody(id string, offset, length int) (string, bool, int64, error) {
	result, err := e.ReadNoteBodyChecked(id, offset, length, nil)
	if err != nil {
		return "", false, 0, err
	}
	return result.Body, result.EOF, result.Revision, nil
}

func (e *Engine) ReadNoteBodyChecked(id string, offset, maxBytes int, expectedRevision *int64) (BodyReadResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return BodyReadResult{}, err
	}
	if offset < 0 {
		return BodyReadResult{}, fail(KindBadRequest, "body offset must not be negative")
	}
	if maxBytes <= 0 || maxBytes > MaxServiceBodyChunk {
		return BodyReadResult{}, fail(KindTooLarge, "body chunk is too large")
	}
	meta, err := e.mustNote(id)
	if err != nil {
		return BodyReadResult{}, err
	}
	if expectedRevision != nil && meta.Revision != *expectedRevision {
		return BodyReadResult{}, fail(KindConflict, "Note revision changed; restart from offset 0")
	}
	body, err := e.readBody(meta)
	if err != nil {
		return BodyReadResult{}, err
	}
	if offset > len(body) {
		return BodyReadResult{}, fail(KindBadRequest, "body offset is past the end")
	}
	if offset < len(body) && !utf8.RuneStart(body[offset]) {
		return BodyReadResult{}, fail(KindBadRequest, "body offset is inside a UTF-8 character")
	}
	end := offset + maxBytes
	if end > len(body) {
		end = len(body)
	}
	for end > offset && end < len(body) && !utf8.RuneStart(body[end]) {
		end--
	}
	if end == offset && offset < len(body) {
		end = offset + 1
		for end < len(body) && !utf8.RuneStart(body[end]) {
			end++
		}
		if end-offset > maxBytes {
			return BodyReadResult{}, fail(KindTooLarge, "one Unicode character exceeds the body chunk limit")
		}
	}
	summary, err := e.noteSummary(meta)
	if err != nil {
		return BodyReadResult{}, err
	}
	return BodyReadResult{
		Note: summary, BodySHA256: meta.BodySHA256, Body: string(body[offset:end]),
		Offset: offset, NextOffset: end, EOF: end == len(body),
		Revision: meta.Revision, TotalBytes: len(body),
	}, nil
}

func (e *Engine) CreateNote(title, groupID string) (NoteSummary, error) {
	return e.CreateNoteWithGroup(NoteCreateArgs{Title: title, GroupID: &groupID})
}

func (e *Engine) CreateNoteDraft(title, groupID, draftID string) (NoteSummary, error) {
	return e.CreateNoteWithGroup(NoteCreateArgs{Title: title, GroupID: &groupID, DraftID: draftID})
}

func (e *Engine) CreateNoteWithGroup(args NoteCreateArgs) (NoteSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return NoteSummary{}, err
	}
	e.expireDrafts()
	title, err := normalizeTitle(args.Title)
	if err != nil {
		return NoteSummary{}, err
	}
	if args.Body != nil && args.DraftID != "" {
		return NoteSummary{}, fail(KindBadRequest, "body and bodyDraftId are mutually exclusive")
	}
	if args.GroupID != nil && args.GroupPath != nil {
		return NoteSummary{}, fail(KindBadRequest, "groupId and groupPath are mutually exclusive")
	}
	now := e.nextTimestamp()
	targetGroup := ""
	var createdGroups []GroupMeta
	if args.GroupPath != nil {
		path, err := normalizePath(*args.GroupPath)
		if err != nil {
			return NoteSummary{}, err
		}
		if path != "" {
			targetGroup, createdGroups, err = e.planGroupCreation(path, now, nil)
			if err != nil {
				return NoteSummary{}, err
			}
		}
	} else if args.GroupID != nil {
		targetGroup = *args.GroupID
		if targetGroup != "" {
			if err := e.requireLiveGroup(targetGroup); err != nil {
				return NoteSummary{}, err
			}
		}
	}
	var body []byte
	noteID := ""
	if args.DraftID != "" {
		pending, ok := e.drafts[args.DraftID]
		if !ok {
			return NoteSummary{}, fail(KindNotFound, "body draft does not exist")
		}
		if !pending.ForCreate || pending.ExpectedRevision != 0 {
			return NoteSummary{}, fail(KindConflict, "body draft belongs to an existing Note")
		}
		if pending.ExpectedBytes != len(pending.Body) {
			return NoteSummary{}, fail(KindBadRequest, "body draft has %d bytes, expected %d", len(pending.Body), pending.ExpectedBytes)
		}
		body = append([]byte(nil), pending.Body...)
		noteID = pending.NoteID
	} else if args.Body != nil {
		if !utf8.ValidString(*args.Body) {
			return NoteSummary{}, fail(KindBadRequest, "Note body is not valid UTF-8")
		}
		if len(*args.Body) > MaxBodyBytes {
			return NoteSummary{}, fail(KindTooLarge, "Note body exceeds 1 MiB")
		}
		body = []byte(*args.Body)
	}
	if noteID == "" {
		noteID, err = e.newID(now)
		if err != nil {
			return NoteSummary{}, err
		}
	}
	orderKey := int64(0)
	if args.OrderKey != nil {
		orderKey = *args.OrderKey
	} else {
		orderKey, err = e.nextNoteOrderKey(targetGroup)
		if err != nil {
			return NoteSummary{}, err
		}
	}
	var hostLinks []HostLink
	if args.HostLinks != nil {
		hostLinks, err = normalizeHostLinks(*args.HostLinks)
		if err != nil {
			return NoteSummary{}, err
		}
	}
	meta := NoteMeta{
		Version: 1, ID: noteID, Title: title, GroupID: targetGroup,
		OrderKey: orderKey, CreatedAt: now, UpdatedAt: now, Revision: 1,
		BodySlot: 0, BodyBytes: len(body), BodySHA256: sha256Hex(body),
		HostLinks: hostLinks,
	}
	encoded, err := encode(meta)
	if err != nil {
		return NoteSummary{}, err
	}
	journal := pendingRecord{
		Op: pendingCreateNote, CommitKey: noteKey(noteID),
		CommitValue: json.RawMessage(encoded), CreatedGroups: createdGroups,
		BodyKey: noteBodyKey(noteID, 0),
	}
	err = e.executeJournal(journal, func() error {
		for _, group := range createdGroups {
			data, err := encode(group)
			if err != nil {
				return err
			}
			if err := e.set(groupKey(group.ID), data); err != nil {
				return err
			}
		}
		return e.set(noteBodyKey(noteID, 0), body)
	})
	if err != nil {
		return NoteSummary{}, err
	}
	if args.DraftID != "" {
		delete(e.drafts, args.DraftID)
	}
	summary, err := e.noteSummary(meta)
	if err != nil {
		return NoteSummary{}, err
	}
	e.recordChange(Change{
		Kind: "note", ID: meta.ID, Revision: meta.Revision, Change: "created",
		Title: meta.Title, GroupID: summary.GroupID, UpdatedAt: summary.UpdatedAt,
	})
	return summary, nil
}

func (e *Engine) UpdateNote(id string, expectedRevision int64, title, groupID *string, orderKey *int64, draftID string) (NoteSummary, error) {
	return e.UpdateNoteWithGroup(NoteUpdateArgs{
		ID: id, ExpectedRevision: expectedRevision, Title: title,
		GroupID: groupID, OrderKey: orderKey, DraftID: draftID,
	})
}

func (e *Engine) UpdateNoteWithGroup(args NoteUpdateArgs) (NoteSummary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return NoteSummary{}, err
	}
	e.expireDrafts()
	meta, err := e.mustNote(args.ID)
	if err != nil {
		return NoteSummary{}, err
	}
	if args.ExpectedRevision <= 0 || meta.Revision != args.ExpectedRevision {
		return NoteSummary{}, fail(KindConflict, "Note revision changed from %d to %d", args.ExpectedRevision, meta.Revision)
	}
	if args.Body != nil && args.DraftID != "" {
		return NoteSummary{}, fail(KindBadRequest, "body and bodyDraftId are mutually exclusive")
	}
	if args.GroupID != nil && args.GroupPath != nil {
		return NoteSummary{}, fail(KindBadRequest, "groupId and groupPath are mutually exclusive")
	}
	now := e.nextTimestamp()
	nextTitle := meta.Title
	if args.Title != nil {
		nextTitle, err = normalizeTitle(*args.Title)
		if err != nil {
			return NoteSummary{}, err
		}
	}
	nextGroup := meta.GroupID
	var createdGroups []GroupMeta
	if args.GroupPath != nil {
		path, err := normalizePath(*args.GroupPath)
		if err != nil {
			return NoteSummary{}, err
		}
		if path == "" {
			nextGroup = ""
		} else {
			nextGroup, createdGroups, err = e.planGroupCreation(path, now, nil)
			if err != nil {
				return NoteSummary{}, err
			}
		}
	} else if args.GroupID != nil {
		nextGroup = *args.GroupID
		if nextGroup != "" {
			if err := e.requireLiveGroup(nextGroup); err != nil {
				return NoteSummary{}, err
			}
		}
	}
	nextOrder := meta.OrderKey
	if args.OrderKey != nil {
		nextOrder = *args.OrderKey
	}
	nextHostLinks := meta.HostLinks
	if args.HostLinks != nil {
		nextHostLinks, err = normalizeHostLinks(*args.HostLinks)
		if err != nil {
			return NoteSummary{}, err
		}
	}
	var nextBody []byte
	bodyChanged := false
	if args.DraftID != "" {
		pending, ok := e.drafts[args.DraftID]
		if !ok {
			return NoteSummary{}, fail(KindNotFound, "body draft does not exist")
		}
		if pending.ForCreate || pending.NoteID != meta.ID {
			return NoteSummary{}, fail(KindNotFound, "body draft belongs to a different Note")
		}
		if pending.ExpectedRevision != args.ExpectedRevision {
			return NoteSummary{}, fail(KindConflict, "body draft belongs to a different Note revision")
		}
		if pending.ExpectedBytes != len(pending.Body) {
			return NoteSummary{}, fail(KindBadRequest, "body draft has %d bytes, expected %d", len(pending.Body), pending.ExpectedBytes)
		}
		nextBody = append([]byte(nil), pending.Body...)
		bodyChanged = len(nextBody) != meta.BodyBytes || sha256Hex(nextBody) != meta.BodySHA256
	} else {
		if err := e.requireNoDraft(meta.ID); err != nil {
			return NoteSummary{}, err
		}
		if args.Body != nil {
			if !utf8.ValidString(*args.Body) {
				return NoteSummary{}, fail(KindBadRequest, "Note body is not valid UTF-8")
			}
			if len(*args.Body) > MaxBodyBytes {
				return NoteSummary{}, fail(KindTooLarge, "Note body exceeds 1 MiB")
			}
			nextBody = []byte(*args.Body)
			bodyChanged = len(nextBody) != meta.BodyBytes || sha256Hex(nextBody) != meta.BodySHA256
		}
	}
	changed := nextTitle != meta.Title || nextGroup != meta.GroupID ||
		nextOrder != meta.OrderKey || !hostLinksEqual(nextHostLinks, meta.HostLinks) || bodyChanged
	if !changed {
		if args.DraftID != "" {
			delete(e.drafts, args.DraftID)
		}
		return e.noteSummary(meta)
	}
	next := meta
	next.Title = nextTitle
	next.GroupID = nextGroup
	next.OrderKey = nextOrder
	next.HostLinks = nextHostLinks
	next.UpdatedAt = now
	next.Revision++
	bodyKey := ""
	if bodyChanged {
		next.BodySlot = 1 - meta.BodySlot
		next.BodyBytes = len(nextBody)
		next.BodySHA256 = sha256Hex(nextBody)
		bodyKey = noteBodyKey(meta.ID, next.BodySlot)
	}
	encoded, err := encode(next)
	if err != nil {
		return NoteSummary{}, err
	}
	if bodyChanged || len(createdGroups) > 0 {
		journal := pendingRecord{
			Op: pendingUpdateNote, CommitKey: noteKey(meta.ID),
			CommitValue: json.RawMessage(encoded), CreatedGroups: createdGroups,
			BodyKey: bodyKey,
		}
		err = e.executeJournal(journal, func() error {
			for _, group := range createdGroups {
				data, err := encode(group)
				if err != nil {
					return err
				}
				if err := e.set(groupKey(group.ID), data); err != nil {
					return err
				}
			}
			if bodyChanged {
				return e.set(bodyKey, nextBody)
			}
			return nil
		})
		if err != nil {
			return NoteSummary{}, err
		}
		if bodyChanged {
			_ = e.ignoreMissingDelete(noteBodyKey(meta.ID, meta.BodySlot))
		}
	} else if err := e.set(noteKey(meta.ID), encoded); err != nil {
		return NoteSummary{}, err
	}
	if args.DraftID != "" {
		delete(e.drafts, args.DraftID)
	}
	summary, err := e.noteSummary(next)
	if err != nil {
		return NoteSummary{}, err
	}
	e.recordChange(Change{
		Kind: "note", ID: next.ID, Revision: next.Revision, Change: "updated",
		Title: next.Title, GroupID: summary.GroupID, UpdatedAt: summary.UpdatedAt,
	})
	return summary, nil
}

func (e *Engine) DeleteNote(id string, expectedRevision int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return err
	}
	e.expireDrafts()
	meta, err := e.mustNote(id)
	if err != nil {
		return err
	}
	if expectedRevision <= 0 || meta.Revision != expectedRevision {
		return fail(KindConflict, "Note revision changed from %d to %d", expectedRevision, meta.Revision)
	}
	if err := e.requireNoDraft(id); err != nil {
		return err
	}
	summary, err := e.noteSummary(meta)
	if err != nil {
		return err
	}
	if err := e.delete(noteKey(id)); err != nil {
		return err
	}
	_ = e.ignoreMissingDelete(noteBodyKey(id, 0))
	_ = e.ignoreMissingDelete(noteBodyKey(id, 1))
	_ = e.deleteAssetPrefix(ownerOf(id))
	e.recordChange(Change{
		Kind: "note", ID: id, Revision: meta.Revision, Change: "deleted", Deleted: true,
		Title: meta.Title, GroupID: summary.GroupID, UpdatedAt: formatTime(meta.UpdatedAt),
	})
	return nil
}

func (e *Engine) BeginBodyDraft(id string, expectedRevision int64, expectedBytes int) (string, string, int64, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return "", "", 0, 0, err
	}
	e.expireDrafts()
	if expectedBytes < 0 {
		return "", "", 0, 0, fail(KindBadRequest, "body draft size must not be negative")
	}
	if expectedBytes > MaxBodyBytes {
		return "", "", 0, 0, fail(KindTooLarge, "body draft size exceeds 1 MiB")
	}
	revision := int64(0)
	noteID := id
	forCreate := id == ""
	if forCreate {
		if expectedRevision != 0 {
			return "", "", 0, 0, fail(KindBadRequest, "a new Note body draft has no expected revision")
		}
		var err error
		noteID, err = e.newID(e.nextTimestamp())
		if err != nil {
			return "", "", 0, 0, err
		}
	} else {
		meta, err := e.mustNote(id)
		if err != nil {
			return "", "", 0, 0, err
		}
		if expectedRevision <= 0 || meta.Revision != expectedRevision {
			return "", "", 0, 0, fail(KindConflict, "Note revision changed from %d to %d", expectedRevision, meta.Revision)
		}
		revision = meta.Revision
	}
	for _, existing := range e.drafts {
		if existing.NoteID == noteID {
			return "", "", 0, 0, fail(KindConflict, "a body draft is already open for this Note")
		}
	}
	if len(e.drafts) >= maxDrafts {
		return "", "", 0, 0, fail(KindConflict, "too many body drafts are open")
	}
	draftID, err := e.randomHex(16)
	if err != nil {
		return "", "", 0, 0, err
	}
	e.drafts[draftID] = &draft{
		ID: draftID, NoteID: noteID, ForCreate: forCreate,
		ExpectedRevision: revision, ExpectedBytes: expectedBytes,
		LastUsed: e.now(),
	}
	return draftID, noteID, revision, MaxServiceBodyChunk, nil
}

func (e *Engine) AbortBodyDraft(draftID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return err
	}
	e.expireDrafts()
	if _, ok := e.drafts[draftID]; !ok {
		return fail(KindNotFound, "body draft does not exist")
	}
	delete(e.drafts, draftID)
	return nil
}

func (e *Engine) WriteBodyDraft(draftID string, offset int, data string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return 0, err
	}
	e.expireDrafts()
	if !utf8.ValidString(data) {
		return 0, fail(KindBadRequest, "body chunk is not valid UTF-8")
	}
	if len(data) == 0 || len(data) > MaxServiceBodyChunk {
		return 0, fail(KindTooLarge, "body chunk must be 1 to %d bytes", MaxServiceBodyChunk)
	}
	pending, ok := e.drafts[draftID]
	if !ok {
		return 0, fail(KindNotFound, "body draft does not exist")
	}
	if offset != len(pending.Body) {
		return 0, fail(KindConflict, "body chunk offset must be %d", len(pending.Body))
	}
	if len(pending.Body)+len(data) > MaxBodyBytes {
		return 0, fail(KindTooLarge, "Note body exceeds 1 MiB")
	}
	if len(pending.Body)+len(data) > pending.ExpectedBytes {
		return 0, fail(KindBadRequest, "body bytes exceed the size declared at begin")
	}
	pending.Body = append(pending.Body, data...)
	pending.LastUsed = e.now()
	return len(data), nil
}

func (e *Engine) expireDrafts() {
	now := e.now()
	for id, pending := range e.drafts {
		if now-pending.LastUsed > 5*60*1_000_000_000 {
			delete(e.drafts, id)
		}
	}
}

func (e *Engine) requireNoDraft(noteID string) error {
	for _, existing := range e.drafts {
		if existing.NoteID == noteID {
			return fail(KindConflict, "a body draft is open for this Note")
		}
	}
	return nil
}

func (e *Engine) requireLiveGroup(id string) error {
	group, err := e.readGroup(id)
	if err != nil {
		return err
	}
	if group.DeletedAt != 0 {
		return fail(KindNotFound, "target Note Group does not exist")
	}
	effective, err := e.effectiveGroup(id)
	if err != nil {
		return err
	}
	if effective != id {
		return fail(KindNotFound, "target Note Group does not exist")
	}
	return nil
}

func (e *Engine) nextNoteOrderKey(groupID string) (int64, error) {
	last := int64(0)
	err := e.walk("nm.", func(key string) error {
		meta, ok, err := e.readNoteByKey(key)
		if err != nil || !ok {
			return err
		}
		effective, err := e.effectiveGroup(meta.GroupID)
		if err != nil {
			return err
		}
		if effective == groupID && meta.OrderKey > last {
			last = meta.OrderKey
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return appendOrderKey(last)
}

func (e *Engine) ready() error {
	if !e.opened {
		return fail(KindUnavailable, "Note engine is not open")
	}
	return nil
}

func (e *Engine) readNote(id string) (NoteMeta, bool, error) {
	if !validID(id) {
		return NoteMeta{}, false, fail(KindBadRequest, "Note ID is invalid")
	}
	return e.readNoteByKey(noteKey(id))
}

func (e *Engine) readNoteByKey(key string) (NoteMeta, bool, error) {
	data, ok, err := e.get(key)
	if err != nil || !ok {
		return NoteMeta{}, false, err
	}
	var meta NoteMeta
	if err := decode(data, &meta); err != nil {
		return NoteMeta{}, false, err
	}
	expectedID, validKey := decodeKeyPart(strings.TrimPrefix(key, "nm."))
	if !validKey || meta.ID != expectedID || meta.Version != 1 || !validID(meta.ID) ||
		(meta.GroupID != "" && !validID(meta.GroupID)) ||
		meta.BodySlot < 0 || meta.BodySlot > 1 || meta.Revision <= 0 ||
		meta.BodyBytes < 0 || meta.BodyBytes > MaxBodyBytes ||
		!validHash(meta.BodySHA256) || meta.CreatedAt < 0 || meta.UpdatedAt < 0 {
		return NoteMeta{}, false, fail(KindCorrupt, "Note metadata is invalid")
	}
	if _, err := normalizeTitle(meta.Title); err != nil {
		return NoteMeta{}, false, fail(KindCorrupt, "Note metadata title is invalid")
	}
	return meta, true, nil
}

func (e *Engine) mustNote(id string) (NoteMeta, error) {
	meta, ok, err := e.readNote(id)
	if err != nil {
		return NoteMeta{}, err
	}
	if !ok {
		return NoteMeta{}, fail(KindNotFound, "Note does not exist")
	}
	return meta, nil
}

func (e *Engine) readBody(meta NoteMeta) ([]byte, error) {
	data, ok, err := e.get(noteBodyKey(meta.ID, meta.BodySlot))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fail(KindCorrupt, "Note body is missing")
	}
	if len(data) != meta.BodyBytes || sha256Hex(data) != meta.BodySHA256 || !utf8.Valid(data) {
		return nil, fail(KindCorrupt, "Note body does not match its metadata")
	}
	return data, nil
}

func (e *Engine) effectiveGroup(groupID string) (string, error) {
	if groupID == "" {
		return "", nil
	}
	current := groupID
	pathBytes := 0
	for current != "" {
		group, err := e.readGroup(current)
		if err != nil {
			if kindOf(err) == KindNotFound {
				return "", nil
			}
			return "", err
		}
		if group.DeletedAt != 0 {
			return "", nil
		}
		pathBytes += len(group.Name)
		if group.ParentID != "" {
			pathBytes++
		}
		if pathBytes > MaxGroupPathBytes {
			return "", fail(KindCorrupt, "Note Group hierarchy contains a cycle or exceeds its path limit")
		}
		current = group.ParentID
	}
	return groupID, nil
}

func validateLimit(limit int) (int, error) {
	if limit == 0 {
		return 50, nil
	}
	if limit < 1 || limit > 200 {
		return 0, fail(KindTooLarge, "limit must be between 1 and 200")
	}
	return limit, nil
}

func (e *Engine) validateGroupFilter(groupID *string) (string, error) {
	if groupID == nil || *groupID == "" {
		return "", nil
	}
	group, err := e.readGroup(*groupID)
	if err != nil {
		return "", err
	}
	if group.DeletedAt != 0 {
		return "", fail(KindNotFound, "Note Group does not exist")
	}
	effective, err := e.effectiveGroup(group.ID)
	if err != nil {
		return "", err
	}
	if effective != group.ID {
		return "", fail(KindNotFound, "Note Group does not exist")
	}
	return e.groupPath(group.ID)
}

func (e *Engine) groupFilterMatches(effective string, groupID *string, includeDescendants bool) (bool, error) {
	if groupID == nil {
		return true, nil
	}
	if *groupID == "" {
		if includeDescendants {
			return true, nil
		}
		return effective == "", nil
	}
	if effective == "" {
		return false, nil
	}
	if !includeDescendants {
		return effective == *groupID, nil
	}
	current := effective
	pathBytes := 0
	for current != "" {
		if current == *groupID {
			return true, nil
		}
		group, err := e.readGroup(current)
		if err != nil {
			if kindOf(err) == KindNotFound {
				return false, nil
			}
			return false, err
		}
		if group.DeletedAt != 0 {
			return false, nil
		}
		pathBytes += len(group.Name)
		if group.ParentID != "" {
			pathBytes++
		}
		if pathBytes > MaxGroupPathBytes {
			return false, fail(KindCorrupt, "Note Group hierarchy contains a cycle or exceeds its path limit")
		}
		current = group.ParentID
	}
	return false, nil
}

func insertNoteSummary(items []NoteSummary, item NoteSummary, capacity int) []NoteSummary {
	index := sort.Search(len(items), func(i int) bool {
		return compareSummaries(item, items[i]) < 0
	})
	items = append(items, NoteSummary{})
	copy(items[index+1:], items[index:])
	items[index] = item
	if len(items) > capacity {
		items = items[:capacity]
	}
	return items
}

func insertSearchItem(items []SearchItem, item SearchItem, capacity int) []SearchItem {
	index := sort.Search(len(items), func(i int) bool {
		return compareSummaries(item.NoteSummary, items[i].NoteSummary) < 0
	})
	items = append(items, SearchItem{})
	copy(items[index+1:], items[index:])
	items[index] = item
	if len(items) > capacity {
		items = items[:capacity]
	}
	return items
}

func compareSummaries(a, b NoteSummary) int {
	if a.OrderKey != b.OrderKey {
		if a.OrderKey < b.OrderKey {
			return -1
		}
		return 1
	}
	at, bt := strings.ToLower(a.Title), strings.ToLower(b.Title)
	if at != bt {
		if at < bt {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func compareNoteMeta(meta NoteMeta, cursor noteCursor) int {
	return compareSummaries(meta.Summary(""), NoteSummary{
		OrderKey: cursor.OrderKey, Title: cursor.Title, ID: cursor.ID,
	})
}

func (e *Engine) noteSummary(meta NoteMeta) (NoteSummary, error) {
	effective, err := e.effectiveGroup(meta.GroupID)
	if err != nil {
		return NoteSummary{}, err
	}
	path, err := e.groupPath(effective)
	if err != nil {
		return NoteSummary{}, err
	}
	meta.GroupID = effective
	return meta.Summary(path), nil
}

func boundedNotePage(items []NoteSummary, limit int, kind, digest string) (NotePage, error) {
	page := NotePage{Items: make([]NoteSummary, 0)}
	used := 2
	for index, item := range items {
		data, _ := json.Marshal(item)
		if used+len(data)+1 > MaxResponseBytes-512 && index > 0 {
			break
		}
		page.Items = append(page.Items, item)
		used += len(data) + 1
		if len(page.Items) == limit {
			break
		}
	}
	if len(items) > len(page.Items) && len(page.Items) > 0 {
		page.NextCursor = encodeNoteCursor(page.Items[len(page.Items)-1], kind, digest)
	}
	if len(page.Items) == 0 && len(items) > 0 {
		return NotePage{}, fail(KindTooLarge, "one Note summary exceeds the response limit")
	}
	return page, nil
}

func boundedSearchPage(items []SearchItem, limit int, digest string) (SearchPage, error) {
	page := SearchPage{Items: make([]SearchItem, 0)}
	used := 2
	for index, item := range items {
		data, _ := json.Marshal(item)
		if used+len(data)+1 > MaxResponseBytes-512 && index > 0 {
			break
		}
		page.Items = append(page.Items, item)
		used += len(data) + 1
		if len(page.Items) == limit {
			break
		}
	}
	if len(items) > len(page.Items) && len(page.Items) > 0 {
		page.NextCursor = encodeNoteCursor(page.Items[len(page.Items)-1].NoteSummary, noteCursorSearch, digest)
	}
	if len(page.Items) == 0 && len(items) > 0 {
		return SearchPage{}, fail(KindTooLarge, "one search result exceeds the response limit")
	}
	return page, nil
}

func noteCursorDigest(kind string, groupID *string, includeDescendants bool, query string) string {
	context := struct {
		Kind    string  `json:"k"`
		GroupID *string `json:"g"`
		Include bool    `json:"d"`
		Query   string  `json:"q"`
	}{Kind: kind, GroupID: groupID, Include: includeDescendants, Query: query}
	data, _ := json.Marshal(context)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func encodeNoteCursor(item NoteSummary, kind, digest string) string {
	data, _ := json.Marshal(noteCursor{
		Version: noteCursorVersion, Kind: kind, Filter: digest,
		OrderKey: item.OrderKey, Title: strings.ToLower(item.Title), ID: item.ID,
	})
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeNoteCursor(value, kind, digest string) (*noteCursor, error) {
	if value == "" {
		return nil, nil
	}
	if len(value) > 512 {
		return nil, fail(KindTooLarge, "Note cursor exceeds 512 bytes")
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, fail(KindBadRequest, "Note cursor is invalid")
	}
	if len(data) > 512 {
		return nil, fail(KindTooLarge, "Note cursor exceeds 512 bytes")
	}
	var cursor noteCursor
	if err := json.Unmarshal(data, &cursor); err != nil ||
		cursor.Version != noteCursorVersion || cursor.Kind != kind ||
		cursor.Filter != digest || !validID(cursor.ID) ||
		!utf8.ValidString(cursor.Title) || len(cursor.Title) > MaxTitleBytes {
		return nil, fail(KindBadRequest, "Note cursor is invalid")
	}
	return &cursor, nil
}

func snippet(body, token string) string {
	if token == "" {
		return ""
	}
	index := foldIndex(body, token)
	if index < 0 {
		return ""
	}
	start := index - 48
	if start < 0 {
		start = 0
	}
	for start < len(body) && start > 0 && !utf8.RuneStart(body[start]) {
		start++
	}
	end := index + len(token) + 96
	if end > len(body) {
		end = len(body)
	}
	for end > start && end < len(body) && !utf8.RuneStart(body[end]) {
		end--
	}
	if end <= start {
		end = start + 1
		for end < len(body) && !utf8.RuneStart(body[end]) {
			end++
		}
	}
	text := strings.TrimSpace(string(body[start:end]))
	if start > 0 {
		text = "…" + text
	}
	if end < len(body) {
		text += "…"
	}
	return text
}

func foldIndex(haystack, lowerNeedle string) int {
	if lowerNeedle == "" {
		return 0
	}
	needles := []rune(lowerNeedle)
	for index := 0; index < len(haystack); {
		_, size := utf8.DecodeRuneInString(haystack[index:])
		if size == 0 {
			return -1
		}
		if matchFoldAt(haystack[index:], needles) {
			return index
		}
		index += size
	}
	return -1
}

func matchFoldAt(text string, needles []rune) bool {
	position := 0
	for _, wanted := range needles {
		if position >= len(text) {
			return false
		}
		current, size := utf8.DecodeRuneInString(text[position:])
		if current == utf8.RuneError && size == 1 {
			return false
		}
		if unicode.ToLower(current) != wanted {
			return false
		}
		position += size
	}
	return true
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func emptySHA256() string { return sha256Hex(nil) }

func validHash(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
