package engine

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	groupCursorVersion = 1
	groupCursorKind    = "groups_list"
)

type GroupPage struct {
	Items      []GroupView `json:"items"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

type groupCursor struct {
	Version int    `json:"v"`
	Kind    string `json:"k"`
	Filter  string `json:"f"`
	Path    string `json:"p"`
	ID      string `json:"i"`
}

type renamePlan struct {
	parentID string
	name     string
	created  []GroupMeta
}

func (e *Engine) ListGroups(cursor string, limit int) (GroupPage, error) {
	return e.ListGroupsFiltered(cursor, limit, nil, false)
}

func (e *Engine) ListGroupsFiltered(cursor string, limit int, groupID *string, includeDescendants bool) (GroupPage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return GroupPage{}, err
	}
	limit, err := validateLimit(limit)
	if err != nil {
		return GroupPage{}, err
	}
	if includeDescendants && groupID == nil {
		return GroupPage{}, fail(KindBadRequest, "includeDescendants requires a group filter")
	}
	if _, err := e.validateGroupFilter(groupID); err != nil {
		return GroupPage{}, err
	}
	digest := groupCursorDigest(groupID, includeDescendants)
	after, err := decodeGroupCursor(cursor, digest)
	if err != nil {
		return GroupPage{}, err
	}
	items := make([]GroupView, 0, limit+1)
	err = e.walk("gm.", func(key string) error {
		group, found, err := e.readGroupByKey(key)
		if err != nil || !found {
			return err
		}
		effective, err := e.effectiveGroup(group.ID)
		if err != nil {
			return err
		}
		if effective != group.ID {
			return nil
		}
		matched, err := e.groupViewMatches(group, groupID, includeDescendants)
		if err != nil || !matched {
			return err
		}
		path, err := e.groupPath(group.ID)
		if err != nil {
			return err
		}
		if path == "" {
			return nil
		}
		view := groupView(group, path)
		if after != nil && compareGroupView(view, *after) <= 0 {
			return nil
		}
		items = insertGroupView(items, view, limit+1)
		return nil
	})
	if err != nil {
		return GroupPage{}, err
	}
	return boundedGroupPage(items, limit, digest)
}

func (e *Engine) groupViewMatches(group GroupMeta, groupID *string, includeDescendants bool) (bool, error) {
	if groupID == nil {
		return true, nil
	}
	if *groupID == "" {
		if includeDescendants {
			return true, nil
		}
		return group.ParentID == "", nil
	}
	if group.ID == *groupID {
		return true, nil
	}
	if includeDescendants {
		return e.groupFilterMatches(group.ID, groupID, true)
	}
	return group.ParentID == *groupID, nil
}

func (e *Engine) CreateGroup(path string) (GroupView, []GroupView, error) {
	return e.CreateGroupOrder(path, nil)
}

func (e *Engine) CreateGroupOrder(path string, orderKey *int64) (GroupView, []GroupView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return GroupView{}, nil, err
	}
	path, err := normalizePath(path)
	if err != nil {
		return GroupView{}, nil, err
	}
	if path == "" {
		return GroupView{}, nil, fail(KindBadRequest, "group path is required")
	}
	now := e.nextTimestamp()
	targetID, created, err := e.planGroupCreation(path, now, orderKey)
	if err != nil {
		return GroupView{}, nil, err
	}
	if len(created) == 0 {
		group, err := e.readGroup(targetID)
		if err != nil {
			return GroupView{}, nil, err
		}
		groupPath, err := e.groupPath(targetID)
		if err != nil {
			return GroupView{}, nil, err
		}
		return groupView(group, groupPath), make([]GroupView, 0), nil
	}
	target := created[len(created)-1]
	encoded, err := encode(target)
	if err != nil {
		return GroupView{}, nil, err
	}
	journal := pendingRecord{
		Op: pendingCreateGroup, CommitKey: groupKey(target.ID),
		CommitValue: json.RawMessage(encoded), CreatedGroups: created,
	}
	err = e.executeJournal(journal, func() error {
		for _, group := range created[:len(created)-1] {
			data, err := encode(group)
			if err != nil {
				return err
			}
			if err := e.set(groupKey(group.ID), data); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return GroupView{}, nil, err
	}
	targetPath, err := e.groupPath(target.ID)
	if err != nil {
		return GroupView{}, nil, err
	}
	createdViews := make([]GroupView, 0, len(created))
	for _, group := range created {
		groupPath, err := e.groupPath(group.ID)
		if err != nil {
			return GroupView{}, nil, err
		}
		createdViews = append(createdViews, groupView(group, groupPath))
	}
	targetView := groupView(target, targetPath)
	e.recordChange(Change{
		Kind: "group", ID: target.ID, Revision: target.Revision, Change: "created",
		ParentID: target.ParentID, Name: target.Name, Path: targetPath, UpdatedAt: targetView.UpdatedAt,
	})
	return targetView, createdViews, nil
}

func (e *Engine) planGroupCreation(path string, now int64, leafOrderKey *int64) (string, []GroupMeta, error) {
	segments := strings.Split(path, "/")
	parentID := ""
	targetID := ""
	created := make([]GroupMeta, 0, len(segments))
	planned := make(map[string]map[string]GroupMeta)
	for index, name := range segments {
		last := index == len(segments)-1
		existing, found, err := e.findChild(parentID, name)
		if err != nil {
			return "", nil, err
		}
		if found {
			parentID = existing.ID
			if last {
				targetID = existing.ID
			}
			continue
		}
		folded := strings.ToLower(name)
		if record, ok := planned[parentID][folded]; ok {
			parentID = record.ID
			if last {
				targetID = record.ID
			}
			continue
		}
		order := int64(0)
		if last && leafOrderKey != nil {
			order = *leafOrderKey
		} else {
			order, err = e.nextGroupOrderKey(parentID, planned[parentID])
			if err != nil {
				return "", nil, err
			}
		}
		id, err := e.newID(now)
		if err != nil {
			return "", nil, err
		}
		record := GroupMeta{
			Version: 1, ID: id, ParentID: parentID, Name: name,
			OrderKey: order, CreatedAt: now, UpdatedAt: now, Revision: 1,
		}
		if planned[parentID] == nil {
			planned[parentID] = make(map[string]GroupMeta)
		}
		planned[parentID][folded] = record
		created = append(created, record)
		parentID = id
		if last {
			targetID = id
		}
	}
	return targetID, created, nil
}

func (e *Engine) nextGroupOrderKey(parentID string, planned map[string]GroupMeta) (int64, error) {
	last := int64(0)
	err := e.walk("gm.", func(key string) error {
		group, ok, err := e.readGroupByKey(key)
		if err != nil || !ok {
			return err
		}
		if group.ParentID != parentID || group.DeletedAt != 0 {
			return nil
		}
		effective, err := e.effectiveGroup(group.ID)
		if err != nil {
			return err
		}
		if effective != group.ID {
			return nil
		}
		if group.OrderKey > last {
			last = group.OrderKey
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, group := range planned {
		if group.OrderKey > last {
			last = group.OrderKey
		}
	}
	return appendOrderKey(last)
}

func (e *Engine) RenameGroup(id string, expectedRevision int64, path string) (GroupView, error) {
	group, _, err := e.RenameGroupWithAncestors(id, expectedRevision, path, nil)
	return group, err
}

func (e *Engine) RenameGroupOrder(id string, expectedRevision int64, path string, orderKey *int64) (GroupView, error) {
	group, _, err := e.RenameGroupWithAncestors(id, expectedRevision, path, orderKey)
	return group, err
}

func (e *Engine) RenameGroupWithAncestors(id string, expectedRevision int64, path string, orderKey *int64) (GroupView, []GroupView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return GroupView{}, nil, err
	}
	group, err := e.readGroup(id)
	if err != nil {
		return GroupView{}, nil, err
	}
	if err := e.requireLiveGroup(id); err != nil {
		return GroupView{}, nil, err
	}
	if expectedRevision <= 0 || group.Revision != expectedRevision {
		return GroupView{}, nil, fail(KindConflict, "Note Group revision changed from %d to %d", expectedRevision, group.Revision)
	}
	path, err = normalizePath(path)
	if err != nil {
		return GroupView{}, nil, err
	}
	if path == "" {
		return GroupView{}, nil, fail(KindBadRequest, "group path is required")
	}
	now := e.nextTimestamp()
	plan, err := e.planRename(id, path, now)
	if err != nil {
		return GroupView{}, nil, err
	}
	if plan.parentID == group.ParentID && plan.name == group.Name &&
		(orderKey == nil || *orderKey == group.OrderKey) {
		resolved, err := e.groupPath(id)
		if err != nil {
			return GroupView{}, nil, err
		}
		return groupView(group, resolved), make([]GroupView, 0), nil
	}
	next := group
	next.ParentID = plan.parentID
	next.Name = plan.name
	if orderKey != nil {
		next.OrderKey = *orderKey
	}
	next.Revision++
	next.UpdatedAt = now
	encoded, err := encode(next)
	if err != nil {
		return GroupView{}, nil, err
	}
	if len(plan.created) > 0 {
		journal := pendingRecord{
			Op: pendingRenameGroup, CommitKey: groupKey(id),
			CommitValue: json.RawMessage(encoded), CreatedGroups: plan.created,
		}
		err = e.executeJournal(journal, func() error {
			for _, created := range plan.created {
				data, err := encode(created)
				if err != nil {
					return err
				}
				if err := e.set(groupKey(created.ID), data); err != nil {
					return err
				}
			}
			return nil
		})
	} else {
		err = e.set(groupKey(id), encoded)
	}
	if err != nil {
		return GroupView{}, nil, err
	}
	resolved, err := e.groupPath(id)
	if err != nil {
		return GroupView{}, nil, err
	}
	createdViews := make([]GroupView, 0, len(plan.created))
	for _, created := range plan.created {
		createdPath, err := e.groupPath(created.ID)
		if err != nil {
			return GroupView{}, nil, err
		}
		createdViews = append(createdViews, groupView(created, createdPath))
	}
	view := groupView(next, resolved)
	e.recordChange(Change{
		Kind: "group", ID: id, Revision: next.Revision, Change: "renamed",
		ParentID: next.ParentID, Name: next.Name, Path: resolved, UpdatedAt: view.UpdatedAt,
	})
	return view, createdViews, nil
}

func (e *Engine) planRename(groupID, path string, now int64) (renamePlan, error) {
	segments := strings.Split(path, "/")
	parentID := ""
	created := make([]GroupMeta, 0)
	planned := make(map[string]map[string]GroupMeta)
	for _, name := range segments[:len(segments)-1] {
		child, found, err := e.findChild(parentID, name)
		if err != nil {
			return renamePlan{}, err
		}
		if found {
			if child.ID == groupID || e.isDescendant(child.ID, groupID) {
				return renamePlan{}, fail(KindBadRequest, "a Note Group cannot move below itself")
			}
			parentID = child.ID
			continue
		}
		folded := strings.ToLower(name)
		if record, ok := planned[parentID][folded]; ok {
			parentID = record.ID
			continue
		}
		order, err := e.nextGroupOrderKey(parentID, planned[parentID])
		if err != nil {
			return renamePlan{}, err
		}
		id, err := e.newID(now)
		if err != nil {
			return renamePlan{}, err
		}
		record := GroupMeta{
			Version: 1, ID: id, ParentID: parentID, Name: name,
			OrderKey: order, CreatedAt: now, UpdatedAt: now, Revision: 1,
		}
		if planned[parentID] == nil {
			planned[parentID] = make(map[string]GroupMeta)
		}
		planned[parentID][folded] = record
		created = append(created, record)
		parentID = id
	}
	if parentID == groupID || (parentID != "" && e.isDescendant(parentID, groupID)) {
		return renamePlan{}, fail(KindBadRequest, "a Note Group cannot move below itself")
	}
	name := segments[len(segments)-1]
	sibling, found, err := e.findChild(parentID, name)
	if err != nil {
		return renamePlan{}, err
	}
	if found && sibling.ID != groupID {
		return renamePlan{}, fail(KindConflict, "a sibling Note Group already has that name")
	}
	if plannedSibling, ok := planned[parentID][strings.ToLower(name)]; ok && plannedSibling.ID != groupID {
		return renamePlan{}, fail(KindConflict, "a sibling Note Group already has that name")
	}
	return renamePlan{parentID: parentID, name: name, created: created}, nil
}

func (e *Engine) DeleteGroup(id string, expectedRevision int64) (int64, error) {
	deletedAt, _, err := e.DeleteGroupResult(id, expectedRevision)
	return deletedAt, err
}

func (e *Engine) DeleteGroupResult(id string, expectedRevision int64) (int64, int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return 0, 0, err
	}
	group, err := e.readGroup(id)
	if err != nil {
		return 0, 0, err
	}
	if err := e.requireLiveGroup(id); err != nil {
		return 0, 0, err
	}
	if expectedRevision <= 0 || group.Revision != expectedRevision {
		return 0, 0, fail(KindConflict, "Note Group revision changed from %d to %d", expectedRevision, group.Revision)
	}
	path, err := e.groupPath(id)
	if err != nil {
		return 0, 0, err
	}
	now := e.nextTimestamp()
	next := group
	next.DeletedAt = now
	next.Revision++
	next.UpdatedAt = now
	encoded, err := encode(next)
	if err != nil {
		return 0, 0, err
	}
	if err := e.set(groupKey(id), encoded); err != nil {
		return 0, 0, err
	}
	_ = e.cleanupDeletedGroups()
	e.recordChange(Change{
		Kind: "group", ID: id, Revision: next.Revision, Change: "deleted", Deleted: true,
		ParentID: next.ParentID, Name: next.Name, Path: path, UpdatedAt: formatTime(next.UpdatedAt),
	})
	return now, next.Revision, nil
}

func (e *Engine) cleanupDeletedGroups() error {
	if err := e.walk("nm.", func(key string) error {
		meta, ok, err := e.readNoteByKey(key)
		if err != nil || !ok {
			return err
		}
		if meta.GroupID == "" {
			return nil
		}
		live, err := e.groupIsLive(meta.GroupID)
		if err != nil || live {
			return err
		}
		meta.GroupID = ""
		data, err := encode(meta)
		if err != nil {
			return err
		}
		return e.set(noteKey(meta.ID), data)
	}); err != nil {
		return err
	}
	for {
		removed := false
		if err := e.walk("gm.", func(key string) error {
			group, ok, err := e.readGroupByKey(key)
			if err != nil || !ok {
				return err
			}
			live, err := e.groupIsLive(group.ID)
			if err != nil || live {
				return err
			}
			hasChild, err := e.groupHasChild(group.ID)
			if err != nil || hasChild {
				return err
			}
			if err := e.ignoreMissingDelete(key); err != nil {
				return err
			}
			removed = true
			return nil
		}); err != nil {
			return err
		}
		if !removed {
			return nil
		}
	}
}

func (e *Engine) groupHasChild(id string) (bool, error) {
	found := false
	if err := e.walk("gm.", func(key string) error {
		if found {
			return nil
		}
		group, ok, err := e.readGroupByKey(key)
		if err != nil || !ok {
			return err
		}
		found = group.ParentID == id
		return nil
	}); err != nil {
		return false, err
	}
	return found, nil
}

func (e *Engine) GetGroup(id string) (GroupView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return GroupView{}, err
	}
	if err := e.requireLiveGroup(id); err != nil {
		return GroupView{}, err
	}
	group, err := e.readGroup(id)
	if err != nil {
		return GroupView{}, err
	}
	path, err := e.groupPath(id)
	if err != nil {
		return GroupView{}, err
	}
	return groupView(group, path), nil
}

func (e *Engine) ResolveGroupPath(path string) (GroupView, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return GroupView{}, false, err
	}
	path, err := normalizePath(path)
	if err != nil {
		return GroupView{}, false, err
	}
	if path == "" {
		return GroupView{Path: ""}, true, nil
	}
	parentID := ""
	var current GroupMeta
	for _, name := range strings.Split(path, "/") {
		child, found, err := e.findChild(parentID, name)
		if err != nil {
			return GroupView{}, false, err
		}
		if !found {
			return GroupView{}, false, nil
		}
		current = child
		parentID = child.ID
	}
	storedPath, err := e.groupPath(current.ID)
	if err != nil {
		return GroupView{}, false, err
	}
	if storedPath == "" {
		return GroupView{}, false, nil
	}
	return groupView(current, storedPath), true, nil
}

func (e *Engine) readGroup(id string) (GroupMeta, error) {
	if !validID(id) {
		return GroupMeta{}, fail(KindBadRequest, "Note Group ID is invalid")
	}
	group, found, err := e.readGroupByKey(groupKey(id))
	if err != nil {
		return GroupMeta{}, err
	}
	if !found {
		return GroupMeta{}, fail(KindNotFound, "Note Group does not exist")
	}
	return group, nil
}

func (e *Engine) readGroupByKey(key string) (GroupMeta, bool, error) {
	data, ok, err := e.get(key)
	if err != nil || !ok {
		return GroupMeta{}, false, err
	}
	var group GroupMeta
	if err := decode(data, &group); err != nil {
		return GroupMeta{}, false, err
	}
	expectedID, validKey := decodeKeyPart(strings.TrimPrefix(key, "gm."))
	if !validKey || !validGroupMeta(group, expectedID) {
		return GroupMeta{}, false, fail(KindCorrupt, "Note Group metadata is invalid")
	}
	return group, true, nil
}

func (e *Engine) findChild(parentID, name string) (GroupMeta, bool, error) {
	var found GroupMeta
	matches := 0
	err := e.walk("gm.", func(key string) error {
		group, ok, err := e.readGroupByKey(key)
		if err != nil || !ok || group.DeletedAt != 0 || group.ParentID != parentID {
			return err
		}
		if !strings.EqualFold(group.Name, name) {
			return nil
		}
		effective, err := e.effectiveGroup(group.ID)
		if err != nil {
			return err
		}
		if effective != group.ID {
			return nil
		}
		found = group
		matches++
		return nil
	})
	if err != nil {
		return GroupMeta{}, false, err
	}
	if matches > 1 {
		return GroupMeta{}, false, fail(KindCorrupt, "duplicate sibling Note Groups")
	}
	return found, matches == 1, nil
}

func (e *Engine) groupPath(id string) (string, error) {
	if id == "" {
		return "", nil
	}
	var names []string
	current := id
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
		names = append(names, group.Name)
		current = group.ParentID
	}
	for left, right := 0, len(names)-1; left < right; left, right = left+1, right-1 {
		names[left], names[right] = names[right], names[left]
	}
	path := strings.Join(names, "/")
	if len(path) > MaxGroupPathBytes {
		return "", fail(KindCorrupt, "derived Note Group path exceeds its limit")
	}
	return path, nil
}

func (e *Engine) isDescendant(candidate, ancestor string) bool {
	seen := make(map[string]bool)
	for candidate != "" {
		if candidate == ancestor {
			return true
		}
		if seen[candidate] {
			return true
		}
		seen[candidate] = true
		group, err := e.readGroup(candidate)
		if err != nil {
			return false
		}
		candidate = group.ParentID
	}
	return false
}

func (e *Engine) UpdateGroupHostLinks(id string, expectedRevision int64, hostLinks []HostLink) (GroupView, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ready(); err != nil {
		return GroupView{}, err
	}
	group, err := e.readGroup(id)
	if err != nil {
		return GroupView{}, err
	}
	if err := e.requireLiveGroup(id); err != nil {
		return GroupView{}, err
	}
	if expectedRevision <= 0 || group.Revision != expectedRevision {
		return GroupView{}, fail(KindConflict, "Note Group revision changed from %d to %d", expectedRevision, group.Revision)
	}
	normalized, err := normalizeHostLinks(hostLinks)
	if err != nil {
		return GroupView{}, err
	}
	resolved, err := e.groupPath(id)
	if err != nil {
		return GroupView{}, err
	}
	if hostLinksEqual(normalized, group.HostLinks) {
		return groupView(group, resolved), nil
	}
	next := group
	next.HostLinks = normalized
	next.Revision++
	next.UpdatedAt = e.nextTimestamp()
	encoded, err := encode(next)
	if err != nil {
		return GroupView{}, err
	}
	if err := e.set(groupKey(id), encoded); err != nil {
		return GroupView{}, err
	}
	view := groupView(next, resolved)
	e.recordChange(Change{
		Kind: "group", ID: next.ID, Revision: next.Revision, Change: "updated",
		ParentID: next.ParentID, Name: next.Name, Path: resolved, UpdatedAt: view.UpdatedAt,
	})
	return view, nil
}

func groupView(group GroupMeta, path string) GroupView {
	return GroupView{
		ID: group.ID, ParentID: group.ParentID, Name: group.Name, Path: path,
		OrderKey: group.OrderKey, CreatedAt: formatTime(group.CreatedAt),
		UpdatedAt: formatTime(group.UpdatedAt), Revision: group.Revision,
		HostLinks: cloneHostLinks(group.HostLinks),
	}
}

func insertGroupView(items []GroupView, item GroupView, capacity int) []GroupView {
	index := sort.Search(len(items), func(i int) bool {
		return compareGroupViews(item, items[i]) < 0
	})
	items = append(items, GroupView{})
	copy(items[index+1:], items[index:])
	items[index] = item
	if len(items) > capacity {
		items = items[:capacity]
	}
	return items
}

func compareGroupViews(a, b GroupView) int {
	ap, bp := strings.ToLower(a.Path), strings.ToLower(b.Path)
	if ap != bp {
		if ap < bp {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func compareGroupView(view GroupView, cursor groupCursor) int {
	return compareGroupViews(view, GroupView{Path: cursor.Path, ID: cursor.ID})
}

func groupCursorDigest(groupID *string, includeDescendants bool) string {
	context := struct {
		Kind    string  `json:"k"`
		GroupID *string `json:"g"`
		Include bool    `json:"d"`
	}{Kind: groupCursorKind, GroupID: groupID, Include: includeDescendants}
	data, _ := json.Marshal(context)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func boundedGroupPage(items []GroupView, limit int, digest string) (GroupPage, error) {
	page := GroupPage{Items: make([]GroupView, 0)}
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
		page.NextCursor = encodeGroupCursor(page.Items[len(page.Items)-1], digest)
	}
	if len(page.Items) == 0 && len(items) > 0 {
		return GroupPage{}, fail(KindTooLarge, "one Note Group exceeds the response limit")
	}
	return page, nil
}

func encodeGroupCursor(item GroupView, digest string) string {
	data, _ := json.Marshal(groupCursor{
		Version: groupCursorVersion, Kind: groupCursorKind, Filter: digest,
		Path: strings.ToLower(item.Path), ID: item.ID,
	})
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeGroupCursor(value, digest string) (*groupCursor, error) {
	if value == "" {
		return nil, nil
	}
	if len(value) > 512 {
		return nil, fail(KindTooLarge, "Note Group cursor exceeds 512 bytes")
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, fail(KindBadRequest, "Note Group cursor is invalid")
	}
	if len(data) > 512 {
		return nil, fail(KindTooLarge, "Note Group cursor exceeds 512 bytes")
	}
	var cursor groupCursor
	if err := json.Unmarshal(data, &cursor); err != nil ||
		cursor.Version != groupCursorVersion || cursor.Kind != groupCursorKind ||
		cursor.Filter != digest || !validID(cursor.ID) ||
		!utf8.ValidString(cursor.Path) || len(cursor.Path) > MaxGroupPathBytes {
		return nil, fail(KindBadRequest, "Note Group cursor is invalid")
	}
	return &cursor, nil
}
