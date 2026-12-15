package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strings"
	"unicode/utf8"
)

const migrationQuotaBytes = 32 << 20

type LegacyGroup struct {
	Path      string
	OrderKey  int64
	CreatedAt int64
	UpdatedAt int64
}

type LegacyNote struct {
	ID        string
	Title     string
	Content   string
	Group     string
	OrderKey  int64
	CreatedAt int64
	UpdatedAt int64
}

type LegacySnapshot struct {
	Groups []LegacyGroup
	Notes  []LegacyNote
}

type preparedMigration struct {
	groups []preparedGroup
	notes  []preparedNote
}

type preparedGroup struct {
	path    string
	record  GroupMeta
	encoded []byte
}

type preparedNote struct {
	record  NoteMeta
	body    []byte
	encoded []byte
}

func LegacyMigrationDone(kv KV) (bool, error) {
	mark, found, err := readMigrationRecord(kv)
	if err != nil || !found {
		return false, err
	}
	return mark.State == MigrationDone, nil
}

func readMigrationRecord(kv KV) (migrationRecord, bool, error) {
	data, ok, err := kv.Get(keyMigration)
	if err != nil {
		return migrationRecord{}, false, kvError(err)
	}
	if !ok {
		return migrationRecord{}, false, nil
	}
	var mark migrationRecord
	if err := decode(data, &mark); err != nil {
		return migrationRecord{}, false, fail(KindCorrupt, "legacy Note migration marker is unreadable")
	}
	if err := validateMigrationRecord(mark); err != nil {
		return migrationRecord{}, false, err
	}
	return mark, true, nil
}

func validateMigrationRecord(mark migrationRecord) error {
	if mark.Version != MigrationVersion || mark.Source != MigrationSource {
		return fail(KindCorrupt, "legacy Note migration marker has an unsupported shape")
	}
	if len(mark.SourceDigest) != 64 {
		return fail(KindCorrupt, "legacy Note migration marker has no valid source digest")
	}
	if _, err := hex.DecodeString(mark.SourceDigest); err != nil {
		return fail(KindCorrupt, "legacy Note migration marker has an invalid source digest")
	}
	if mark.Notes < 0 || mark.Groups < 0 || mark.StartedAt <= 0 {
		return fail(KindCorrupt, "legacy Note migration marker has invalid counters")
	}
	switch mark.State {
	case MigrationWriting:
		if mark.CompletedAt != 0 {
			return fail(KindCorrupt, "legacy Note migration marker is inconsistent")
		}
	case MigrationDone:
		if mark.CompletedAt < mark.StartedAt {
			return fail(KindCorrupt, "legacy Note migration marker is inconsistent")
		}
	default:
		return fail(KindCorrupt, "legacy Note migration marker has an unknown state")
	}
	return nil
}

// MigrateLegacy validates the complete legacy snapshot, writes the plugin
// destination, verifies every record, and only then commits the done marker.
// A failed attempt leaves state=writing so a retry with the same source can
// clear only migration-owned prefixes and start over.
func MigrateLegacy(kv KV, runtime Runtime, snapshot LegacySnapshot) error {
	if kv == nil || runtime == nil {
		return fail(KindUnavailable, "migration dependencies are unavailable")
	}
	marker, found, err := readMigrationRecord(kv)
	if err != nil {
		return err
	}
	if found && marker.State == MigrationDone {
		return nil
	}
	digest := legacySnapshotDigest(snapshot)
	prepared, err := prepareMigration(snapshot)
	if err != nil {
		return err
	}
	if found && marker.SourceDigest != digest {
		return fail(KindConflict, "legacy Note source changed during an interrupted migration")
	}

	schemaExists := false
	if value, ok, err := kv.Get(keySchema); err != nil {
		return kvError(err)
	} else if ok {
		var schema schemaRecord
		if err := decode(value, &schema); err != nil || schema.Version != SchemaVersion {
			return fail(KindCorrupt, "destination Note schema is incompatible")
		}
		schemaExists = true
	}
	if err := checkMigrationDestination(kv, found); err != nil {
		return err
	}

	startedAt := runtime.Now()
	if found {
		startedAt = marker.StartedAt
	}
	if startedAt <= 0 {
		startedAt = 1
	}
	writing := migrationRecord{
		Version: MigrationVersion, State: MigrationWriting, Source: MigrationSource,
		SourceDigest: digest, Notes: len(prepared.notes), Groups: len(prepared.groups),
		StartedAt: startedAt,
	}
	done := writing
	done.State = MigrationDone
	done.CompletedAt = startedAt
	writingData, err := encode(writing)
	if err != nil {
		return err
	}
	doneData, err := encode(done)
	if err != nil {
		return err
	}

	schemaData := []byte(`{"v":1}`)
	total := len(schemaData)
	if schemaExists {
		total = 0
	}
	total += maxInt(len(writingData), len(doneData))
	for _, group := range prepared.groups {
		total += len(group.encoded)
	}
	for _, note := range prepared.notes {
		total += len(note.encoded) + len(note.body)
	}
	if total > migrationQuotaBytes {
		return fail(KindQuota, "legacy Notes require %d bytes, above the 32 MiB plugin quota", total)
	}

	if found {
		if err := clearMigrationTarget(kv); err != nil {
			return err
		}
	}
	if err := kvError(kv.Set(keyMigration, writingData)); err != nil {
		return err
	}
	for _, group := range prepared.groups {
		if err := writeAndVerify(kv, groupKey(group.record.ID), group.encoded); err != nil {
			return err
		}
	}
	for _, note := range prepared.notes {
		if err := writeAndVerify(kv, noteBodyKey(note.record.ID, 0), note.body); err != nil {
			return err
		}
	}
	for _, note := range prepared.notes {
		if err := writeAndVerify(kv, noteKey(note.record.ID), note.encoded); err != nil {
			return err
		}
	}
	if !schemaExists {
		if err := writeAndVerify(kv, keySchema, schemaData); err != nil {
			return err
		}
	}
	if err := verifyMigrationDestination(kv, prepared); err != nil {
		return err
	}
	done.CompletedAt = runtime.Now()
	if done.CompletedAt < startedAt {
		done.CompletedAt = startedAt
	}
	doneData, err = encode(done)
	if err != nil {
		return err
	}
	return kvError(kv.Set(keyMigration, doneData))
}

func checkMigrationDestination(kv KV, resuming bool) error {
	if _, ok, err := kv.Get(keyPending); err != nil {
		return kvError(err)
	} else if ok {
		return fail(KindConflict, "destination Note storage contains an unexpected journal")
	}
	prefixes := []string{"am.", "ab."}
	if !resuming {
		prefixes = append([]string{"nm.", "nb.", "gm."}, prefixes...)
	}
	for _, prefix := range prefixes {
		keys, err := kv.List(prefix)
		if err != nil {
			return kvError(err)
		}
		if len(keys) > 0 {
			return fail(KindConflict, "destination Note storage already contains plugin data")
		}
	}
	return nil
}

func prepareMigration(snapshot LegacySnapshot) (preparedMigration, error) {
	type pathInfo struct {
		path      string
		orderKey  int64
		createdAt int64
		updatedAt int64
		saved     bool
	}
	paths := make(map[string]pathInfo)
	addPath := func(raw string, orderKey, createdAt, updatedAt int64, saved bool) (string, error) {
		path, err := normalizePath(raw)
		if err != nil {
			return "", err
		}
		if path == "" {
			return "", nil
		}
		parts := strings.Split(path, "/")
		for index := range parts {
			prefix := strings.Join(parts[:index+1], "/")
			folded := strings.ToLower(prefix)
			if existing, ok := paths[folded]; ok {
				if existing.path != prefix {
					return "", fail(KindConflict, "legacy Note Groups collide case-insensitively at %q and %q", existing.path, prefix)
				}
				if saved && prefix == path {
					existing.path = prefix
					existing.orderKey = orderKey
					existing.createdAt = createdAt
					existing.updatedAt = updatedAt
					existing.saved = true
					paths[folded] = existing
				}
				continue
			}
			value := pathInfo{
				path: prefix, orderKey: orderKey,
				createdAt: createdAt, updatedAt: updatedAt,
				saved: saved && prefix == path,
			}
			paths[folded] = value
		}
		return path, nil
	}

	groups := append([]LegacyGroup(nil), snapshot.Groups...)
	sort.Slice(groups, func(left, right int) bool {
		leftFolded := strings.ToLower(normalizeForSort(groups[left].Path))
		rightFolded := strings.ToLower(normalizeForSort(groups[right].Path))
		if leftFolded != rightFolded {
			return leftFolded < rightFolded
		}
		return groups[left].Path < groups[right].Path
	})
	for _, group := range groups {
		if strings.TrimSpace(group.Path) == "" {
			return preparedMigration{}, fail(KindBadRequest, "legacy Note Group path is empty")
		}
		if group.CreatedAt < 0 || group.UpdatedAt < 0 {
			return preparedMigration{}, fail(KindCorrupt, "legacy Note Group has a negative timestamp")
		}
		if _, err := addPath(group.Path, group.OrderKey, group.CreatedAt, group.UpdatedAt, true); err != nil {
			return preparedMigration{}, err
		}
	}

	notes := append([]LegacyNote(nil), snapshot.Notes...)
	sort.Slice(notes, func(left, right int) bool {
		return notes[left].ID < notes[right].ID
	})
	seenNotes := make(map[string]bool, len(notes))
	normalizedNotes := make([]LegacyNote, 0, len(notes))
	for index, note := range notes {
		if !validID(note.ID) {
			return preparedMigration{}, fail(KindBadRequest, "legacy Note %d has an invalid ID", index)
		}
		if seenNotes[note.ID] {
			return preparedMigration{}, fail(KindConflict, "legacy Note ID %q is duplicated", note.ID)
		}
		seenNotes[note.ID] = true
		if note.CreatedAt < 0 || note.UpdatedAt < 0 {
			return preparedMigration{}, fail(KindCorrupt, "legacy Note %q has a negative timestamp", note.ID)
		}
		title, err := normalizeTitle(note.Title)
		if err != nil {
			return preparedMigration{}, err
		}
		note.Title = title
		if !utf8.ValidString(note.Content) {
			return preparedMigration{}, fail(KindCorrupt, "legacy Note %q body is not valid UTF-8", note.ID)
		}
		if len(note.Content) > MaxBodyBytes {
			return preparedMigration{}, fail(KindTooLarge, "legacy Note %q exceeds the body limit", note.ID)
		}
		path, err := addPath(note.Group, 0, 0, 0, false)
		if err != nil {
			return preparedMigration{}, err
		}
		note.Group = path
		normalizedNotes = append(normalizedNotes, note)
	}

	orderedFolded := make([]string, 0, len(paths))
	for folded := range paths {
		orderedFolded = append(orderedFolded, folded)
	}
	sort.Slice(orderedFolded, func(left, right int) bool {
		leftDepth := strings.Count(orderedFolded[left], "/")
		rightDepth := strings.Count(orderedFolded[right], "/")
		if leftDepth != rightDepth {
			return leftDepth < rightDepth
		}
		return orderedFolded[left] < orderedFolded[right]
	})

	prepared := preparedMigration{}
	pathIDs := make(map[string]string, len(paths))
	idPaths := make(map[string]string, len(paths))
	idRecords := make(map[string]GroupMeta, len(paths))
	for index, folded := range orderedFolded {
		info := paths[folded]
		id := groupIDForPath(folded)
		if existing, collision := idPaths[id]; collision && existing != info.path {
			return preparedMigration{}, fail(KindConflict, "legacy Note Group ID collision between %q and %q", existing, info.path)
		}
		idPaths[id] = info.path
		slash := strings.LastIndexByte(info.path, '/')
		parentPath := ""
		name := info.path
		if slash >= 0 {
			parentPath = info.path[:slash]
			name = info.path[slash+1:]
		}
		createdAt, updatedAt := info.createdAt, info.updatedAt
		orderKey := info.orderKey
		if !info.saved {
			createdAt, updatedAt = 0, 0
			orderKey = int64(index+1) * 1000
		}
		record := GroupMeta{
			Version: 1, ID: id, ParentID: pathIDs[strings.ToLower(parentPath)],
			Name: name, OrderKey: orderKey, CreatedAt: createdAt,
			UpdatedAt: updatedAt, Revision: 1,
		}
		encoded, err := encode(record)
		if err != nil {
			return preparedMigration{}, err
		}
		if len(encoded) > 1<<20 {
			return preparedMigration{}, fail(KindTooLarge, "legacy Note Group %q exceeds the value limit", info.path)
		}
		prepared.groups = append(prepared.groups, preparedGroup{path: info.path, record: record, encoded: encoded})
		pathIDs[folded] = id
		idRecords[id] = record
	}
	if err := validateSnapshotGroups(prepared.groups, idRecords, idPaths); err != nil {
		return preparedMigration{}, err
	}

	for _, note := range normalizedNotes {
		groupID := ""
		if note.Group != "" {
			groupID = pathIDs[strings.ToLower(note.Group)]
		}
		body := []byte(note.Content)
		record := NoteMeta{
			Version: 1, ID: note.ID, Title: note.Title, GroupID: groupID,
			OrderKey: note.OrderKey, CreatedAt: note.CreatedAt,
			UpdatedAt: note.UpdatedAt, Revision: 1, BodySlot: 0,
			BodyBytes: len(body), BodySHA256: sha256Hex(body),
		}
		encoded, err := encode(record)
		if err != nil {
			return preparedMigration{}, err
		}
		if len(encoded) > 1<<20 {
			return preparedMigration{}, fail(KindTooLarge, "legacy Note %q metadata exceeds the value limit", note.ID)
		}
		prepared.notes = append(prepared.notes, preparedNote{record: record, body: body, encoded: encoded})
	}
	return prepared, nil
}

func normalizeForSort(raw string) string {
	path, err := normalizePath(raw)
	if err != nil {
		return raw
	}
	return path
}

func validateSnapshotGroups(groups []preparedGroup, records map[string]GroupMeta, paths map[string]string) error {
	children := make(map[string]map[string]string)
	for _, group := range groups {
		parent := group.record.ParentID
		if parent != "" {
			if _, ok := records[parent]; !ok {
				return fail(KindCorrupt, "legacy Note Group %q has a missing parent", group.path)
			}
		}
		byName := children[parent]
		if byName == nil {
			byName = make(map[string]string)
			children[parent] = byName
		}
		folded := strings.ToLower(group.record.Name)
		if existing, duplicate := byName[folded]; duplicate && existing != group.record.ID {
			return fail(KindConflict, "legacy Note Groups collide case-insensitively at %q", group.path)
		}
		byName[folded] = group.record.ID
	}
	for id, expectedPath := range paths {
		if _, ok := records[id]; !ok {
			return fail(KindCorrupt, "legacy Note Group %q has no record", expectedPath)
		}
		seen := make(map[string]bool)
		var names []string
		current := id
		for current != "" {
			if seen[current] {
				return fail(KindConflict, "legacy Note Group hierarchy contains a cycle")
			}
			seen[current] = true
			record, ok := records[current]
			if !ok {
				return fail(KindCorrupt, "legacy Note Group %q has a missing parent", expectedPath)
			}
			names = append(names, record.Name)
			current = record.ParentID
		}
		for left, right := 0, len(names)-1; left < right; left, right = left+1, right-1 {
			names[left], names[right] = names[right], names[left]
		}
		if strings.Join(names, "/") != expectedPath {
			return fail(KindCorrupt, "legacy Note Group path mapping is inconsistent for %q", expectedPath)
		}
	}
	return nil
}

func verifyMigrationDestination(kv KV, prepared preparedMigration) error {
	expectedGroups := make(map[string][]byte, len(prepared.groups))
	for _, group := range prepared.groups {
		expectedGroups[groupKey(group.record.ID)] = group.encoded
	}
	expectedNotes := make(map[string][]byte, len(prepared.notes))
	expectedBodies := make(map[string][]byte, len(prepared.notes))
	for _, note := range prepared.notes {
		expectedNotes[noteKey(note.record.ID)] = note.encoded
		expectedBodies[noteBodyKey(note.record.ID, 0)] = note.body
	}
	if err := verifyKeySet(kv, "gm.", expectedGroups); err != nil {
		return err
	}
	if err := verifyKeySet(kv, "nm.", expectedNotes); err != nil {
		return err
	}
	return verifyKeySet(kv, "nb.", expectedBodies)
}

func verifyKeySet(kv KV, prefix string, expected map[string][]byte) error {
	keys, err := kv.List(prefix)
	if err != nil {
		return kvError(err)
	}
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		seen[key] = true
		value, ok, err := kv.Get(key)
		if err != nil {
			return kvError(err)
		}
		if !ok {
			return fail(KindCorrupt, "migration verification lost %q", key)
		}
		want, present := expected[key]
		if !present || !bytes.Equal(value, want) {
			return fail(KindCorrupt, "migration verification failed for %q", key)
		}
	}
	if len(seen) != len(expected) {
		return fail(KindCorrupt, "migration verification found an unexpected key count under %q", prefix)
	}
	return nil
}

func legacySnapshotDigest(snapshot LegacySnapshot) string {
	groups := append([]LegacyGroup(nil), snapshot.Groups...)
	sort.Slice(groups, func(left, right int) bool {
		if groups[left].Path != groups[right].Path {
			return groups[left].Path < groups[right].Path
		}
		if groups[left].CreatedAt != groups[right].CreatedAt {
			return groups[left].CreatedAt < groups[right].CreatedAt
		}
		return groups[left].UpdatedAt < groups[right].UpdatedAt
	})
	notes := append([]LegacyNote(nil), snapshot.Notes...)
	sort.Slice(notes, func(left, right int) bool {
		if notes[left].ID != notes[right].ID {
			return notes[left].ID < notes[right].ID
		}
		return notes[left].Title < notes[right].Title
	})
	hash := sha256.New()
	_, _ = hash.Write([]byte(MigrationSource))
	writeDigestString(hash, "groups")
	for _, group := range groups {
		writeDigestString(hash, group.Path)
		writeDigestInt(hash, group.OrderKey)
		writeDigestInt(hash, group.CreatedAt)
		writeDigestInt(hash, group.UpdatedAt)
	}
	writeDigestString(hash, "notes")
	for _, note := range notes {
		writeDigestString(hash, note.ID)
		writeDigestString(hash, note.Title)
		writeDigestString(hash, note.Content)
		writeDigestString(hash, note.Group)
		writeDigestInt(hash, note.OrderKey)
		writeDigestInt(hash, note.CreatedAt)
		writeDigestInt(hash, note.UpdatedAt)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func writeDigestString(hash interface{ Write([]byte) (int, error) }, value string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = hash.Write(size[:])
	_, _ = hash.Write([]byte(value))
}

func writeDigestInt(hash interface{ Write([]byte) (int, error) }, value int64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], uint64(value))
	_, _ = hash.Write(encoded[:])
}

func groupIDForPath(foldedPath string) string {
	sum := sha256.Sum256([]byte("natcatty.notes.group.v1\x00" + foldedPath))
	return base32NoPad.EncodeToString(sum[:16])
}

var base32NoPad = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

func clearMigrationTarget(kv KV) error {
	for _, prefix := range []string{"nm.", "nb.", "gm."} {
		keys, err := kv.List(prefix)
		if err != nil {
			return kvError(err)
		}
		for _, key := range keys {
			if err := kv.Delete(key); err != nil && err != ErrKVNotFound {
				return kvError(err)
			}
		}
	}
	return nil
}

func writeAndVerify(kv KV, key string, value []byte) error {
	if err := kvError(kv.Set(key, value)); err != nil {
		return err
	}
	stored, ok, err := kv.Get(key)
	if err != nil {
		return kvError(err)
	}
	if !ok || !bytes.Equal(stored, value) {
		return fail(KindCorrupt, "migration verification failed for %q", key)
	}
	return nil
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}
