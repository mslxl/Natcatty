package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	keySchema    = "z.schema"
	keyMigration = "z.migration"
	keyPending   = "z.pending"

	pendingVersion     = 1
	pendingCreateGroup = "create_group"
	pendingRenameGroup = "rename_group"
	pendingCreateNote  = "create_note"
	pendingUpdateNote  = "update_note"

	maxPendingGroups = 128
	maxDrafts        = 8
	maxChangeHistory = 2048
)

type Engine struct {
	mu       sync.Mutex
	kv       KV
	runtime  Runtime
	opened   bool
	lastNow  int64
	drafts   map[string]*draft
	upload   *upload
	sequence int64
	changes  []sequencedChange
	history  int64
}

type sequencedChange struct {
	Sequence int64
	Change   Change
}

type draft struct {
	ID               string
	NoteID           string
	ForCreate        bool
	ExpectedRevision int64
	ExpectedBytes    int
	Body             []byte
	LastUsed         int64
}

type upload struct {
	Owner     string
	AssetID   string
	NoteID    string
	Size      int
	Bytes     []byte
	CreatedAt int64
}

// pendingRecord is a commit journal for structural operations. CommitValue is
// metadata only; note bodies are never placed in the journal.
type pendingRecord struct {
	Version       int             `json:"v"`
	Op            string          `json:"op"`
	CommitKey     string          `json:"commitKey"`
	CommitValue   json.RawMessage `json:"commitValue"`
	CreatedGroups []GroupMeta     `json:"createdGroups,omitempty"`
	BodyKey       string          `json:"bodyKey,omitempty"`
}

func Open(kv KV, runtime Runtime) (*Engine, error) {
	if kv == nil || runtime == nil {
		return nil, fail(KindUnavailable, "Note storage is unavailable")
	}
	marker, found, err := readMigrationRecord(kv)
	if err != nil {
		return nil, fail(KindUnavailable, "legacy Note migration state is unusable")
	}
	if found && marker.State != MigrationDone {
		return nil, fail(KindUnavailable, "legacy Note migration is incomplete")
	}
	if err := ensureSchema(kv); err != nil {
		return nil, err
	}
	e := &Engine{
		kv:      kv,
		runtime: runtime,
		drafts:  make(map[string]*draft),
	}
	if err := e.recoverPending(); err != nil {
		return nil, err
	}
	if err := e.activate(); err != nil {
		return nil, err
	}
	e.opened = true
	return e, nil
}

func ensureSchema(kv KV) error {
	data, ok, err := kv.Get(keySchema)
	if err != nil {
		return kvError(err)
	}
	if ok {
		var schema schemaRecord
		if err := decode(data, &schema); err != nil || schema.Version != SchemaVersion {
			return fail(KindUnavailable, "Note storage schema is incompatible")
		}
		return nil
	}
	encoded, err := encode(schemaRecord{Version: SchemaVersion})
	if err != nil {
		return err
	}
	return kvError(kv.Set(keySchema, encoded))
}

func (e *Engine) activate() error {
	if err := e.walk("gm.", func(key string) error {
		group, ok, err := e.readGroupByKey(key)
		if err != nil {
			return err
		}
		if !ok {
			return fail(KindCorrupt, "Note Group record disappeared during activation")
		}
		return e.validateGroupTree(group.ID)
	}); err != nil {
		return err
	}
	if err := e.walk("gm.", func(key string) error {
		group, ok, err := e.readGroupByKey(key)
		if err != nil || !ok {
			return err
		}
		return e.validateGroupSiblings(group)
	}); err != nil {
		return err
	}
	if err := e.walk("nm.", func(key string) error {
		_, ok, err := e.readNoteByKey(key)
		if err != nil {
			return err
		}
		if !ok {
			return fail(KindCorrupt, "Note record disappeared during activation")
		}
		return nil
	}); err != nil {
		return err
	}
	if err := e.cleanupDeletedGroups(); err != nil {
		return err
	}
	if err := e.recoverBodies(); err != nil {
		return err
	}
	return e.sweepAssets()
}

func (e *Engine) validateGroupTree(id string) error {
	current := id
	pathBytes := 0
	for current != "" {
		group, err := e.readGroup(current)
		if err != nil {
			if kindOf(err) == KindNotFound {
				return fail(KindCorrupt, "Note Group %q has a missing parent", id)
			}
			return err
		}
		pathBytes += len(group.Name)
		if group.ParentID != "" {
			pathBytes++
		}
		if pathBytes > MaxGroupPathBytes {
			return fail(KindCorrupt, "Note Group hierarchy contains a cycle or exceeds its path limit")
		}
		current = group.ParentID
	}
	return nil
}

func (e *Engine) validateGroupSiblings(group GroupMeta) error {
	live, err := e.groupIsLive(group.ID)
	if err != nil || !live {
		return err
	}
	var collision string
	if err := e.walk("gm.", func(key string) error {
		other, ok, err := e.readGroupByKey(key)
		if err != nil || !ok || other.ID == group.ID ||
			other.ParentID != group.ParentID || !strings.EqualFold(other.Name, group.Name) {
			return err
		}
		otherLive, err := e.groupIsLive(other.ID)
		if err != nil {
			return err
		}
		if otherLive {
			collision = other.ID
		}
		return nil
	}); err != nil {
		return err
	}
	if collision != "" {
		return fail(KindCorrupt, "Note Groups %q and %q collide case-insensitively", group.ID, collision)
	}
	return nil
}

func (e *Engine) groupIsLive(id string) (bool, error) {
	current := id
	pathBytes := 0
	for current != "" {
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
	return true, nil
}

func (e *Engine) recoverBodies() error {
	return e.walk("nb.", func(key string) error {
		rest := strings.TrimPrefix(key, "nb.")
		dot := strings.LastIndexByte(rest, '.')
		if dot <= 0 {
			return e.ignoreMissingDelete(key)
		}
		id, ok := decodeKeyPart(rest[:dot])
		slot, slotErr := strconv.Atoi(rest[dot+1:])
		if !ok || slotErr != nil || (slot != 0 && slot != 1) {
			return e.ignoreMissingDelete(key)
		}
		meta, found, err := e.readNote(id)
		if err != nil {
			if kindOf(err) == KindNotFound {
				return e.ignoreMissingDelete(key)
			}
			return err
		}
		if !found {
			return e.ignoreMissingDelete(key)
		}
		if meta.BodySlot != slot {
			return e.ignoreMissingDelete(key)
		}
		return nil
	})
}

func (e *Engine) sweepAssets() error {
	if err := e.walk("am.", func(key string) error {
		rest := strings.TrimPrefix(key, "am.")
		parts := strings.Split(rest, ".")
		if len(parts) != 2 || !validOwner(parts[0]) || !validAssetID(parts[1]) {
			return e.ignoreMissingDelete(key)
		}
		owner, assetID := parts[0], parts[1]
		meta, err := e.readAsset(owner, assetID)
		if err != nil {
			if kindOf(err) != KindCorrupt {
				return err
			}
			if err := e.ignoreMissingDelete(key); err != nil {
				return err
			}
			return e.deleteAssetBytes(owner, assetID, 4)
		}
		note, found, noteErr := e.readNote(meta.NoteID)
		if noteErr != nil {
			return noteErr
		}
		if !found || ownerOf(note.ID) != owner {
			if err := e.ignoreMissingDelete(key); err != nil {
				return err
			}
			return e.deleteAssetBytes(owner, assetID, 4)
		}
		if err := e.validateAssetBytes(owner, assetID, meta); err != nil {
			if kindOf(err) != KindCorrupt {
				return err
			}
			if err := e.ignoreMissingDelete(key); err != nil {
				return err
			}
			return e.deleteAssetBytes(owner, assetID, 4)
		}
		return nil
	}); err != nil {
		return err
	}
	return e.walk("ab.", func(key string) error {
		rest := strings.TrimPrefix(key, "ab.")
		parts := strings.Split(rest, ".")
		if len(parts) != 3 || !validOwner(parts[0]) || !validAssetID(parts[1]) {
			return e.ignoreMissingDelete(key)
		}
		chunk, err := strconv.Atoi(parts[2])
		if err != nil || chunk < 0 || chunk > 3 {
			return e.ignoreMissingDelete(key)
		}
		meta, err := e.readAsset(parts[0], parts[1])
		if err != nil {
			if kindOf(err) == KindNotFound || kindOf(err) == KindCorrupt {
				return e.ignoreMissingDelete(key)
			}
			return err
		}
		if chunk >= meta.Chunks || meta.Version != 1 || !validID(meta.NoteID) {
			return e.ignoreMissingDelete(key)
		}
		return nil
	})
}

func (e *Engine) recoverPending() error {
	data, ok, err := e.get(keyPending)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	var journal pendingRecord
	if err := decode(data, &journal); err != nil {
		return fail(KindCorrupt, "pending Note journal is malformed")
	}
	if err := validatePendingRecord(journal); err != nil {
		return err
	}
	committed := false
	if journal.CommitKey != "" && len(journal.CommitValue) > 0 {
		value, found, err := e.get(journal.CommitKey)
		if err != nil {
			return err
		}
		committed = found && bytes.Equal(value, journal.CommitValue)
	}
	if committed {
		return e.ignoreMissingDelete(keyPending)
	}
	return e.rollbackPending(journal)
}

func validatePendingRecord(journal pendingRecord) error {
	if journal.Version != pendingVersion {
		return fail(KindCorrupt, "pending Note journal has an unsupported version")
	}
	switch journal.Op {
	case pendingCreateGroup, pendingRenameGroup, pendingCreateNote, pendingUpdateNote:
	default:
		return fail(KindCorrupt, "pending Note journal has an unknown operation")
	}
	if journal.CommitKey == "" || !json.Valid(journal.CommitValue) {
		return fail(KindCorrupt, "pending Note journal has no commit record")
	}
	switch journal.Op {
	case pendingCreateGroup, pendingRenameGroup:
		if !validEncodedKey(journal.CommitKey, "gm.") {
			return fail(KindCorrupt, "pending Note journal has an invalid commit key")
		}
	case pendingCreateNote, pendingUpdateNote:
		if !validEncodedKey(journal.CommitKey, "nm.") {
			return fail(KindCorrupt, "pending Note journal has an invalid commit key")
		}
		if journal.BodyKey != "" && !validEncodedKey(journal.BodyKey, "nb.") {
			return fail(KindCorrupt, "pending Note journal has an invalid body key")
		}
	}
	if len(journal.CreatedGroups) > maxPendingGroups {
		return fail(KindCorrupt, "pending Note journal lists too many Groups")
	}
	seen := make(map[string]bool, len(journal.CreatedGroups))
	for _, group := range journal.CreatedGroups {
		if !validGroupMeta(group, group.ID) || seen[group.ID] {
			return fail(KindCorrupt, "pending Note journal has an invalid Group")
		}
		seen[group.ID] = true
	}
	return nil
}

func validEncodedKey(key, prefix string) bool {
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	rest := strings.TrimPrefix(key, prefix)
	if prefix == "nb." {
		dot := strings.LastIndexByte(rest, '.')
		if dot <= 0 {
			return false
		}
		slot := rest[dot+1:]
		if slot != "0" && slot != "1" {
			return false
		}
		rest = rest[:dot]
	}
	decoded, err := base64.RawURLEncoding.DecodeString(rest)
	return err == nil && validID(string(decoded))
}

func (e *Engine) rollbackPending(journal pendingRecord) error {
	if journal.BodyKey != "" {
		if err := e.ignoreMissingDelete(journal.BodyKey); err != nil {
			return err
		}
	}
	for _, group := range journal.CreatedGroups {
		if err := e.ignoreMissingDelete(groupKey(group.ID)); err != nil {
			return err
		}
	}
	return e.ignoreMissingDelete(keyPending)
}

func (e *Engine) executeJournal(journal pendingRecord, prerequisites func() error) error {
	journal.Version = pendingVersion
	if err := validatePendingRecord(journal); err != nil {
		return err
	}
	data, err := encode(journal)
	if err != nil {
		return err
	}
	if err := e.set(keyPending, data); err != nil {
		return err
	}
	if err := prerequisites(); err != nil {
		if rollbackErr := e.rollbackPending(journal); rollbackErr != nil {
			return err
		}
		return err
	}
	if err := e.set(journal.CommitKey, []byte(journal.CommitValue)); err != nil {
		if rollbackErr := e.rollbackPending(journal); rollbackErr != nil {
			return err
		}
		return err
	}
	return e.ignoreMissingDelete(keyPending)
}

func (e *Engine) kvGet(key string) ([]byte, bool, error) { return e.get(key) }

func (e *Engine) get(key string) ([]byte, bool, error) {
	value, ok, err := e.kv.Get(key)
	if err != nil {
		if errors.Is(err, ErrKVNotFound) {
			return nil, false, nil
		}
		return nil, false, kvError(err)
	}
	return value, ok, nil
}

func (e *Engine) set(key string, value []byte) error {
	return kvError(e.kv.Set(key, value))
}

func (e *Engine) delete(key string) error {
	return kvError(e.kv.Delete(key))
}

func (e *Engine) ignoreMissingDelete(key string) error {
	err := e.kv.Delete(key)
	if err == nil || errors.Is(err, ErrKVNotFound) {
		return nil
	}
	return kvError(err)
}

func (e *Engine) walk(prefix string, visit func(string) error) error {
	keys, err := e.kv.List(prefix)
	if err != nil {
		return kvError(err)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !strings.HasPrefix(key, prefix) {
			return fail(KindCorrupt, "plugin storage returned an out-of-scope key")
		}
		if err := visit(key); err != nil {
			return err
		}
	}
	return nil
}

func kvError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrKVTooLarge):
		return fail(KindTooLarge, "plugin storage value or response is too large")
	case errors.Is(err, ErrKVQuota):
		return fail(KindQuota, "plugin storage quota exceeded")
	case errors.Is(err, ErrKVNotFound):
		return fail(KindNotFound, "plugin storage key does not exist")
	default:
		return fail(KindInternal, "plugin storage operation failed")
	}
}

func (e *Engine) now() int64 {
	now := e.runtime.Now()
	if now <= 0 {
		return 1
	}
	return now
}

func (e *Engine) nextTimestamp() int64 {
	now := e.now()
	if now <= e.lastNow {
		now = e.lastNow + 1
	}
	e.lastNow = now
	return now
}

func (e *Engine) randomHex(size int) (string, error) {
	buffer := make([]byte, size)
	if err := e.runtime.Random(buffer); err != nil {
		return "", fail(KindInternal, "random source failed")
	}
	return hex.EncodeToString(buffer), nil
}

func (e *Engine) newID(now int64) (string, error) {
	var raw [16]byte
	millis := uint64(0)
	if now > 0 {
		millis = uint64(now / 1_000_000)
	}
	for index := 0; index < 6; index++ {
		raw[index] = byte(millis >> (8 * (5 - index)))
	}
	if err := e.runtime.Random(raw[6:]); err != nil {
		return "", fail(KindInternal, "random source failed")
	}
	return base32NoPad.EncodeToString(raw[:]), nil
}

func noteKey(id string) string {
	return "nm." + encodeKeyPart(id)
}

func noteBodyKey(id string, slot int) string {
	return "nb." + encodeKeyPart(id) + "." + strconv.Itoa(slot)
}

func groupKey(id string) string {
	return "gm." + encodeKeyPart(id)
}

func encodeKeyPart(value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

func decodeKeyPart(value string) (string, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || !validID(string(decoded)) {
		return "", false
	}
	return string(decoded), true
}

func ownerOf(noteID string) string {
	sum := sha256.Sum256([]byte(noteID))
	return hex.EncodeToString(sum[:16])
}

func assetMetaKey(owner, assetID string) string {
	return "am." + owner + "." + assetID
}

func assetBytesKey(owner, assetID string, chunk int) string {
	return "ab." + owner + "." + assetID + "." + strconv.Itoa(chunk)
}

func (e *Engine) validateAssetBytes(owner, assetID string, meta AssetMeta) error {
	if meta.Chunks < 1 || meta.Chunks > 4 {
		return fail(KindCorrupt, "image chunk count is invalid")
	}
	hash := sha256.New()
	total := 0
	for chunk := 0; chunk < meta.Chunks; chunk++ {
		value, ok, err := e.get(assetBytesKey(owner, assetID, chunk))
		if err != nil {
			return err
		}
		if !ok {
			return fail(KindCorrupt, "asset chunk is missing")
		}
		expected := 1 << 20
		remaining := meta.Size - chunk*(1<<20)
		if remaining < expected {
			expected = remaining
		}
		if len(value) != expected {
			return fail(KindCorrupt, "asset chunk is truncated")
		}
		total += len(value)
		_, _ = hash.Write(value)
	}
	if total != meta.Size || hex.EncodeToString(hash.Sum(nil)) != meta.SHA256 {
		return fail(KindCorrupt, "asset bytes do not match metadata")
	}
	return nil
}

func validGroupName(value string) bool {
	if value == "" || len(value) > MaxGroupLabelBytes || !utf8.ValidString(value) {
		return false
	}
	if strings.TrimSpace(value) != value || strings.ContainsAny(value, `/\`) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validGroupMeta(group GroupMeta, expectedID string) bool {
	if group.Version != 1 || !validID(group.ID) || group.ID != expectedID ||
		(group.ParentID != "" && !validID(group.ParentID)) ||
		group.ParentID == group.ID || !validGroupName(group.Name) ||
		group.Revision <= 0 || group.DeletedAt < 0 ||
		group.CreatedAt < 0 || group.UpdatedAt < 0 {
		return false
	}
	return true
}

func (e *Engine) Sequence() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sequence
}

func (e *Engine) recordChange(change Change) {
	e.sequence++
	if e.history == 0 {
		e.history = e.sequence
	}
	e.changes = append(e.changes, sequencedChange{Sequence: e.sequence, Change: change})
	if len(e.changes) > maxChangeHistory {
		drop := len(e.changes) - maxChangeHistory
		e.history = e.changes[drop].Sequence
		copy(e.changes, e.changes[drop:])
		e.changes = e.changes[:maxChangeHistory]
	}
}

func (e *Engine) Changes(after int64) (ChangePage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return ChangePage{}, err
	}
	if after < 0 {
		return ChangePage{}, fail(KindBadRequest, "change cursor must not be negative")
	}
	if after > e.sequence || (e.sequence > 0 && after < e.history-1) {
		return ChangePage{Sequence: e.sequence, Changes: make([]Change, 0), Reset: true}, nil
	}
	page := ChangePage{Sequence: e.sequence, Changes: make([]Change, 0)}
	used := 2
	lastSequence := int64(0)
	for _, entry := range e.changes {
		if entry.Sequence <= after {
			continue
		}
		data, _ := json.Marshal(entry.Change)
		if used+len(data)+1 > MaxResponseBytes-512 && len(page.Changes) > 0 {
			break
		}
		if used+len(data)+1 > MaxResponseBytes-512 {
			return ChangePage{}, fail(KindTooLarge, "one Note change exceeds the response limit")
		}
		page.Changes = append(page.Changes, entry.Change)
		lastSequence = entry.Sequence
		used += len(data) + 1
	}
	if lastSequence > 0 {
		page.Sequence = lastSequence
	}
	return page, nil
}

func validateTitleAndBody(title string, body []byte) error {
	if _, err := normalizeTitle(title); err != nil {
		return err
	}
	if len(body) > MaxBodyBytes {
		return fail(KindTooLarge, "Note body exceeds 1 MiB")
	}
	if !utf8.Valid(body) {
		return fail(KindBadRequest, "Note body is not valid UTF-8")
	}
	return nil
}

func appendOrderKey(last int64) (int64, error) {
	if last > int64(^uint64(0)>>1)-1000 {
		return 0, fail(KindTooLarge, "order key is exhausted")
	}
	return last + 1000, nil
}

func truncateErrorText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

func formatError(err error) string {
	if err == nil {
		return ""
	}
	if typed, ok := err.(*Error); ok {
		return typed.Message
	}
	return fmt.Sprint(err)
}
