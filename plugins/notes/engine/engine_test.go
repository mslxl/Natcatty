package engine

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

type memoryKV struct {
	values map[string][]byte
}

func newMemoryKV() *memoryKV { return &memoryKV{values: make(map[string][]byte)} }

func (m *memoryKV) Get(key string) ([]byte, bool, error) {
	value, ok := m.values[key]
	return append([]byte(nil), value...), ok, nil
}

func (m *memoryKV) Set(key string, value []byte) error {
	m.values[key] = append([]byte(nil), value...)
	return nil
}

func (m *memoryKV) Delete(key string) error {
	if _, ok := m.values[key]; !ok {
		return ErrKVNotFound
	}
	delete(m.values, key)
	return nil
}

func (m *memoryKV) List(prefix string) ([]string, error) {
	var keys []string
	for key := range m.values {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

type fixedRuntime struct {
	now  int64
	next byte
}

func (f *fixedRuntime) Now() int64 {
	f.now += 1_000_000_000
	return f.now
}

func (f *fixedRuntime) Random(destination []byte) error {
	for index := range destination {
		destination[index] = f.next
		f.next++
	}
	return nil
}

func openTestEngine(t *testing.T) (*Engine, *memoryKV) {
	t.Helper()
	kv := newMemoryKV()
	opened, err := Open(kv, &fixedRuntime{now: 1_700_000_000_000_000_000})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return opened, kv
}

func TestNoteAndGroupLifecycle(t *testing.T) {
	note, _ := openTestEngine(t)
	group, created, err := note.CreateGroup(`ops\runbooks`)
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if group.Path != "ops/runbooks" || len(created) != 2 {
		t.Fatalf("CreateGroup = %+v, created %d", group, len(created))
	}
	draftID, noteID, _, _, err := note.BeginBodyDraft("", 0, len("hello world"))
	if err != nil {
		t.Fatalf("BeginBodyDraft: %v", err)
	}
	if _, err := note.WriteBodyDraft(draftID, 0, "hello world"); err != nil {
		t.Fatalf("WriteBodyDraft: %v", err)
	}
	createdNote, err := note.CreateNoteDraft("Runbook", group.ID, draftID)
	if err != nil {
		t.Fatalf("CreateNoteDraft: %v", err)
	}
	if createdNote.ID != noteID || createdNote.GroupPath != "ops/runbooks" || createdNote.BodyBytes != 11 {
		t.Fatalf("created Note = %+v, draft Note ID %q", createdNote, noteID)
	}
	body, eof, revision, err := note.ReadNoteBody(noteID, 0, MaxBridgeBodyChunk)
	if err != nil || body != "hello world" || !eof || revision != 1 {
		t.Fatalf("ReadNoteBody = %q, %v, %d, %v", body, eof, revision, err)
	}
	updateDraft, _, _, _, err := note.BeginBodyDraft(noteID, 1, len("changed"))
	if err != nil {
		t.Fatalf("BeginBodyDraft update: %v", err)
	}
	if _, err := note.WriteBodyDraft(updateDraft, 0, "changed"); err != nil {
		t.Fatalf("WriteBodyDraft update: %v", err)
	}
	title := "Changed"
	updated, err := note.UpdateNote(noteID, 1, &title, nil, nil, updateDraft)
	if err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	if updated.Revision != 2 {
		t.Fatalf("updated revision = %d", updated.Revision)
	}
	if _, err := note.UpdateNote(noteID, 1, &title, nil, nil, ""); kindOf(err) != KindConflict {
		t.Fatalf("stale update error = %v", err)
	}
	if _, err := note.DeleteGroup(group.ParentID, 1); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	summary, _, _, err := note.GetNote(noteID)
	if err != nil {
		t.Fatalf("GetNote after group delete: %v", err)
	}
	if summary.GroupID != "" || summary.GroupPath != "" || summary.Revision != 2 {
		t.Fatalf("detached Note = %+v", summary)
	}
	if err := note.DeleteNote(noteID, 2); err != nil {
		t.Fatalf("DeleteNote: %v", err)
	}
	if _, _, _, err := note.GetNote(noteID); kindOf(err) != KindNotFound {
		t.Fatalf("deleted Note error = %v", err)
	}
}

func TestAssetsValidateBytesAndSurviveReopen(t *testing.T) {
	note, kv := openTestEngine(t)
	created, err := note.CreateNote("Pictures", "")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	image := pngFixture(320, 200)
	started, err := note.BeginAsset(created.ID, "image/png", len(image), 320, 200)
	if err != nil {
		t.Fatalf("BeginAsset: %v", err)
	}
	if _, err := note.WriteAsset(started.Owner, started.AssetID, 0, image); err != nil {
		t.Fatalf("WriteAsset: %v", err)
	}
	if _, err := note.CommitAsset(started.Owner, started.AssetID, len(image), 10, 10); kindOf(err) != KindBadRequest {
		t.Fatalf("lying dimensions error = %v", err)
	}
	started, err = note.BeginAsset(created.ID, "image/png", len(image), 320, 200)
	if err != nil {
		t.Fatalf("BeginAsset retry: %v", err)
	}
	if _, err := note.WriteAsset(started.Owner, started.AssetID, 0, image); err != nil {
		t.Fatalf("WriteAsset retry: %v", err)
	}
	committed, err := note.CommitAsset(started.Owner, started.AssetID, len(image), 320, 200)
	if err != nil {
		t.Fatalf("CommitAsset: %v", err)
	}
	if committed.MIME != "image/png" || committed.Width != 320 || committed.Height != 200 {
		t.Fatalf("committed asset = %+v", committed)
	}
	reopened, err := Open(kv, &fixedRuntime{now: 1_800_000_000_000_000_000})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	read, eof, mime, size, err := reopened.ReadAsset(started.Owner, started.AssetID, 0, len(image))
	if err != nil || !eof || mime != "image/png" || size != len(image) || !bytes.Equal(read, image) {
		t.Fatalf("ReadAsset = bytes equal %v, %v, %q, %d, %v", bytes.Equal(read, image), eof, mime, size, err)
	}
	kv.values[assetBytesKey(started.Owner, started.AssetID, 0)][0] ^= 0xff
	if _, _, _, _, err := reopened.ReadAsset(started.Owner, started.AssetID, 0, len(image)); kindOf(err) != KindCorrupt {
		t.Fatalf("same-length corrupt ReadAsset error = %v", err)
	}
}

func TestOpenRollsBackPendingOperation(t *testing.T) {
	kv := newMemoryKV()
	kv.values[keySchema] = []byte(`{"v":1}`)
	untrackedBody := noteBodyKey("draft-note", 1)
	kv.values[untrackedBody] = []byte("uncommitted")
	record, _ := encode(pendingRecord{
		Version: pendingVersion, Op: pendingUpdateNote,
		CommitKey: noteKey("draft-note"), CommitValue: []byte(`{"v":1}`),
		BodyKey: untrackedBody,
	})
	kv.values[keyPending] = record
	if _, err := Open(kv, &fixedRuntime{now: 1_700_000_000_000_000_000}); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, ok := kv.values[untrackedBody]; ok {
		t.Fatal("rolled back body slot was not removed")
	}
	if _, ok := kv.values[keyPending]; ok {
		t.Fatal("pending journal was not removed")
	}
	kv.values[keyMigration] = []byte(`{"state":"copying"}`)
	if _, err := Open(kv, &fixedRuntime{now: 1_700_000_000_000_000_000}); kindOf(err) != KindUnavailable {
		t.Fatalf("incomplete migration Open error = %v", err)
	}
}

func TestChangesRequireResyncAfterHistoryGap(t *testing.T) {
	note, _ := openTestEngine(t)
	for index := 0; index < maxChangeHistory+2; index++ {
		note.recordChange(Change{Kind: "note", ID: "n", Revision: int64(index + 1)})
	}
	page, err := note.Changes(1)
	if err != nil {
		t.Fatalf("Changes(gap): %v", err)
	}
	if !page.Reset || page.Sequence != int64(maxChangeHistory+2) || len(page.Changes) != 0 {
		t.Fatalf("Changes(gap) = %+v", page)
	}
	page, err = note.Changes(page.Sequence - 1)
	if err != nil || page.Reset || len(page.Changes) != 1 {
		t.Fatalf("Changes(current) = %+v, %v", page, err)
	}
	page, err = note.Changes(page.Sequence + 1)
	if err != nil || !page.Reset {
		t.Fatalf("Changes(future cursor) = %+v, %v", page, err)
	}
}

func TestImageFormatsAndReservationFailures(t *testing.T) {
	note, _ := openTestEngine(t)
	created, err := note.CreateNote("Formats", "")
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	formats := []struct {
		mime  string
		image []byte
	}{
		{"image/png", pngFixture(320, 200)},
		{"image/jpeg", jpegFixture(640, 480)},
		{"image/webp", webpFixture(800, 600)},
		{"image/avif", avifFixture(1024, 768)},
	}
	for _, fixture := range formats {
		started, err := note.BeginAsset(created.ID, "application/octet-stream", len(fixture.image), 0, 0)
		if err != nil {
			t.Fatalf("BeginAsset(%s): %v", fixture.mime, err)
		}
		if _, err := note.WriteAsset(started.Owner, started.AssetID, 0, fixture.image); err != nil {
			t.Fatalf("WriteAsset(%s): %v", fixture.mime, err)
		}
		committed, err := note.CommitAsset(started.Owner, started.AssetID,
			len(fixture.image), 0, 0)
		if err != nil || committed.MIME != fixture.mime {
			t.Fatalf("CommitAsset(%s) = %+v, %v", fixture.mime, committed, err)
		}
	}
	if _, err := note.BeginAsset(created.ID, "image/png", MaxImageBytes+1, 0, 0); kindOf(err) != KindTooLarge {
		t.Fatalf("oversize BeginAsset error = %v", err)
	}
	for index := 0; index < 5; index++ {
		started, err := note.BeginAsset(created.ID, "image/png", len(pngFixture(1, 1)), 0, 0)
		if err != nil {
			t.Fatalf("BeginAsset quota setup %d: %v", index, err)
		}
		if _, err := note.WriteAsset(started.Owner, started.AssetID, 0, pngFixture(1, 1)); err != nil {
			t.Fatalf("WriteAsset quota setup %d: %v", index, err)
		}
		if _, err := note.CommitAsset(started.Owner, started.AssetID, len(pngFixture(1, 1)), 1, 1); err != nil {
			t.Fatalf("CommitAsset quota setup %d: %v", index, err)
		}
	}
	meta := AssetMeta{
		Version: 1, NoteID: created.ID, MIME: "image/png", Size: MaxImageBytes,
		Width: 1, Height: 1, Chunks: 4, SHA256: strings.Repeat("0", 64),
	}
	encoded, _ := encode(meta)
	for index := 0; index < 6; index++ {
		owner := strings.Repeat(string(rune('a'+index)), 32)
		assetID := strings.Repeat(string(rune('a'+index)), 32)
		note.kv.Set(assetMetaKey(owner, assetID), encoded)
	}
	if _, err := note.BeginAsset(created.ID, "image/png", 1, 0, 0); kindOf(err) != KindQuota {
		t.Fatalf("quota BeginAsset error = %v", err)
	}
}

func TestAssetSweepPreservesCrossNoteRefAndRemovesCorruption(t *testing.T) {
	note, kv := openTestEngine(t)
	ownerNote, err := note.CreateNote("Owner", "")
	if err != nil {
		t.Fatalf("CreateNote owner: %v", err)
	}
	referringNote, err := note.CreateNote("Referring", "")
	if err != nil {
		t.Fatalf("CreateNote referring: %v", err)
	}
	image := pngFixture(2, 2)
	started, err := note.BeginAsset(ownerNote.ID, "image/png", len(image), 2, 2)
	if err != nil {
		t.Fatalf("BeginAsset: %v", err)
	}
	if _, err := note.WriteAsset(started.Owner, started.AssetID, 0, image); err != nil {
		t.Fatalf("WriteAsset: %v", err)
	}
	if _, err := note.CommitAsset(started.Owner, started.AssetID, len(image), 2, 2); err != nil {
		t.Fatalf("CommitAsset: %v", err)
	}
	body := "![image](" + started.Ref + ")"
	draftID, _, _, _, err := note.BeginBodyDraft(referringNote.ID, referringNote.Revision, len(body))
	if err != nil {
		t.Fatalf("BeginBodyDraft: %v", err)
	}
	if _, err := note.WriteBodyDraft(draftID, 0, body); err != nil {
		t.Fatalf("WriteBodyDraft: %v", err)
	}
	if _, err := note.UpdateNote(referringNote.ID, referringNote.Revision, nil, nil, nil, draftID); err != nil {
		t.Fatalf("UpdateNote: %v", err)
	}
	orphanOwner := strings.Repeat("f", 32)
	orphanAsset := strings.Repeat("e", 32)
	kv.values[assetBytesKey(orphanOwner, orphanAsset, 0)] = []byte("partial")
	reopened, err := Open(kv, &fixedRuntime{now: 1_800_000_000_000_000_000})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, _, _, _, err := reopened.ReadAsset(started.Owner, started.AssetID, 0, len(image)); err != nil {
		t.Fatalf("cross-note referenced asset was removed: %v", err)
	}
	if _, exists := kv.values[assetBytesKey(orphanOwner, orphanAsset, 0)]; exists {
		t.Fatal("activation retained an orphan asset chunk")
	}
	chunkKey := assetBytesKey(started.Owner, started.AssetID, 0)
	kv.values[chunkKey][0] ^= 0xff
	reopened, err = Open(kv, &fixedRuntime{now: 1_900_000_000_000_000_000})
	if err != nil {
		t.Fatalf("reopen corrupt: %v", err)
	}
	if _, err := reopened.StatAsset(started.Owner, started.AssetID); kindOf(err) != KindNotFound {
		t.Fatalf("corrupt asset Stat error = %v", err)
	}
}

func TestMigrationValidationDoesNotWriteDestination(t *testing.T) {
	kv := newMemoryKV()
	err := MigrateLegacy(kv, &fixedRuntime{now: 1_700_000_000_000_000_000}, LegacySnapshot{
		Notes: []LegacyNote{{
			ID: strings.Repeat("x", MaxIDBytes+1), Title: "Too long ID", Content: "body",
			CreatedAt: 1, UpdatedAt: 1,
		}},
	})
	if kindOf(err) != KindBadRequest && kindOf(err) != KindTooLarge {
		t.Fatalf("MigrateLegacy invalid snapshot error = %v", err)
	}
	if len(kv.values) != 0 {
		t.Fatalf("migration wrote destination keys before preflight: %v", kv.values)
	}
}

func TestDeletedGroupSubtreeIsRemovedAndNotesSurviveReopen(t *testing.T) {
	note, kv := openTestEngine(t)
	parent, _, err := note.CreateGroup("ops")
	if err != nil {
		t.Fatalf("CreateGroup parent: %v", err)
	}
	child, _, err := note.CreateGroup("ops/runbooks")
	if err != nil {
		t.Fatalf("CreateGroup child: %v", err)
	}
	created, err := note.CreateNote("Survivor", child.ID)
	if err != nil {
		t.Fatalf("CreateNote: %v", err)
	}
	if _, err := note.DeleteGroup(parent.ID, parent.Revision); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	reopened, err := Open(kv, &fixedRuntime{now: 1_800_000_000_000_000_000})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	summary, _, _, err := reopened.GetNote(created.ID)
	if err != nil {
		t.Fatalf("GetNote: %v", err)
	}
	if summary.GroupID != "" || summary.GroupPath != "" {
		t.Fatalf("Note remained in deleted Group: %+v", summary)
	}
	for key := range kv.values {
		if strings.HasPrefix(key, "gm.") {
			t.Fatalf("deleted Group subtree was retained at %q", key)
		}
	}
}

func pngFixture(width, height int) []byte {
	data := make([]byte, 33)
	copy(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(data[16:20], uint32(width))
	binary.BigEndian.PutUint32(data[20:24], uint32(height))
	return data
}

func jpegFixture(width, height int) []byte {
	data := make([]byte, 23)
	copy(data[:4], []byte{0xff, 0xd8, 0xff, 0xc0})
	binary.BigEndian.PutUint16(data[4:6], 17)
	data[6] = 8
	binary.BigEndian.PutUint16(data[7:9], uint16(height))
	binary.BigEndian.PutUint16(data[9:11], uint16(width))
	return data
}

func webpFixture(width, height int) []byte {
	data := make([]byte, 30)
	copy(data[:4], []byte("RIFF"))
	copy(data[8:16], []byte("WEBPVP8X"))
	width--
	height--
	data[24], data[25], data[26] = byte(width), byte(width>>8), byte(width>>16)
	data[27], data[28], data[29] = byte(height), byte(height>>8), byte(height>>16)
	return data
}

func avifFixture(width, height int) []byte {
	data := make([]byte, 40)
	copy(data[4:12], []byte("ftypavif"))
	copy(data[12:16], []byte("ispe"))
	binary.BigEndian.PutUint32(data[20:24], uint32(width))
	binary.BigEndian.PutUint32(data[24:28], uint32(height))
	return data
}
