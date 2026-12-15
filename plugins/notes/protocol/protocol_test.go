package protocol

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/plugins/notes/engine"
)

type protocolKV struct {
	values map[string][]byte
}

func (kv *protocolKV) Get(key string) ([]byte, bool, error) {
	value, ok := kv.values[key]
	return append([]byte(nil), value...), ok, nil
}

func (kv *protocolKV) Set(key string, value []byte) error {
	kv.values[key] = append([]byte(nil), value...)
	return nil
}

func (kv *protocolKV) Delete(key string) error {
	if _, ok := kv.values[key]; !ok {
		return engine.ErrKVNotFound
	}
	delete(kv.values, key)
	return nil
}

func (kv *protocolKV) List(prefix string) ([]string, error) {
	var keys []string
	for key := range kv.values {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

type protocolRuntime struct {
	now  int64
	next byte
}

func (runtime *protocolRuntime) Now() int64 {
	runtime.now += 1_000_000_000
	return runtime.now
}

func (runtime *protocolRuntime) Random(destination []byte) error {
	for index := range destination {
		destination[index] = runtime.next
		runtime.next++
	}
	return nil
}

func openProtocolEngine(t *testing.T) *engine.Engine {
	t.Helper()
	note, err := engine.Open(&protocolKV{values: make(map[string][]byte)},
		&protocolRuntime{now: 1_700_000_000_000_000_000})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	return note
}

type bridgeResponse struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func bridgeRequest(t *testing.T, note *engine.Engine, method string, args any) bridgeResponse {
	t.Helper()
	raw, _ := json.Marshal(args)
	var response bridgeResponse
	if err := json.Unmarshal(Bridge(note, method, raw), &response); err != nil {
		t.Fatalf("decode %s response: %v", method, err)
	}
	return response
}

type serviceResponse struct {
	Code string          `json:"code"`
	Data json.RawMessage `json:"data"`
}

func serviceRequest(t *testing.T, note *engine.Engine, method string, args any) serviceResponse {
	t.Helper()
	payload, _ := json.Marshal(args)
	request, _ := json.Marshal(map[string]any{"method": method, "payload": json.RawMessage(payload)})
	var response serviceResponse
	if err := json.Unmarshal(Service(note, request), &response); err != nil {
		t.Fatalf("decode %s response: %v", method, err)
	}
	return response
}

func TestBridgeCreateReadConflictAndAssetAbort(t *testing.T) {
	note := openProtocolEngine(t)
	draft := bridgeRequest(t, note, "note_body_begin", map[string]any{
		"id": "", "expectedRevision": 0, "bodyBytes": 5,
	})
	if !draft.OK {
		t.Fatalf("note_body_begin = %s", draft.Error.Code)
	}
	var draftData struct {
		DraftID string `json:"draftId"`
	}
	_ = json.Unmarshal(draft.Data, &draftData)
	write := bridgeRequest(t, note, "note_body_write", map[string]any{
		"draftId": draftData.DraftID, "offset": 0, "data": "hello",
	})
	if !write.OK {
		t.Fatalf("note_body_write = %s", write.Error.Code)
	}
	created := bridgeRequest(t, note, "note_create", map[string]any{
		"title": "Runbook", "bodyDraftId": draftData.DraftID,
	})
	var createData struct {
		Note engine.NoteSummary `json:"note"`
	}
	_ = json.Unmarshal(created.Data, &createData)
	if !created.OK || createData.Note.Title != "Runbook" || createData.Note.Revision != 1 {
		t.Fatalf("note_create = %+v", created)
	}
	body := bridgeRequest(t, note, "note_body_read", map[string]any{
		"id": createData.Note.ID, "offset": 0, "length": 5,
	})
	if !body.OK {
		t.Fatalf("note_body_read = %s", body.Error.Code)
	}
	tooLarge := bridgeRequest(t, note, "note_body_read", map[string]any{
		"id": createData.Note.ID, "offset": 0, "length": engine.MaxBridgeBodyChunk + 1,
	})
	if tooLarge.OK || tooLarge.Error.Code != "too_large" {
		t.Fatalf("oversize note_body_read = %+v", tooLarge)
	}
	conflict := bridgeRequest(t, note, "note_update", map[string]any{
		"id": createData.Note.ID, "expectedRevision": 0, "title": "Other",
	})
	if conflict.OK || conflict.Error.Code != "conflict" {
		t.Fatalf("stale note_update = %+v", conflict)
	}
	asset := bridgeRequest(t, note, "asset_begin", map[string]any{
		"noteId": createData.Note.ID, "mimeHint": "image/png",
		"size": 3, "width": 0, "height": 0,
	})
	var assetData struct {
		Owner   string `json:"owner"`
		AssetID string `json:"assetId"`
	}
	_ = json.Unmarshal(asset.Data, &assetData)
	if !asset.OK {
		t.Fatalf("asset_begin = %s", asset.Error.Code)
	}
	if aborted := bridgeRequest(t, note, "asset_abort", assetData); !aborted.OK {
		t.Fatalf("asset_abort = %s", aborted.Error.Code)
	}
	missing := bridgeRequest(t, note, "asset_stat", assetData)
	if missing.OK || missing.Error.Code != "not_found" {
		t.Fatalf("asset_stat after abort = %+v", missing)
	}
}

func TestBridgeCoversEveryAllowlistedMethod(t *testing.T) {
	note := openProtocolEngine(t)
	groupResponse := bridgeRequest(t, note, "groups_create", map[string]any{"path": "ops"})
	var groupData struct {
		Group engine.GroupView `json:"group"`
	}
	_ = json.Unmarshal(groupResponse.Data, &groupData)
	if !groupResponse.OK || groupData.Group.Path != "ops" {
		t.Fatalf("groups_create = %+v", groupResponse)
	}
	_ = json.Unmarshal(bridgeRequest(t, note, "groups_list", map[string]any{}).Data, &struct {
		Items []engine.GroupView `json:"items"`
	}{})
	renamed := bridgeRequest(t, note, "groups_rename", map[string]any{
		"id": groupData.Group.ID, "expectedRevision": groupData.Group.Revision,
		"path": "runbooks",
	})
	var renamedData struct {
		Group engine.GroupView `json:"group"`
	}
	_ = json.Unmarshal(renamed.Data, &renamedData)
	if !renamed.OK || renamedData.Group.Path != "runbooks" {
		t.Fatalf("groups_rename = %+v", renamed)
	}
	body := []byte("release notes")
	draft := bridgeRequest(t, note, "note_body_begin", map[string]any{
		"id": "", "expectedRevision": 0, "bodyBytes": len(body),
	})
	var draftData struct {
		DraftID string `json:"draftId"`
	}
	_ = json.Unmarshal(draft.Data, &draftData)
	if written := bridgeRequest(t, note, "note_body_write", map[string]any{
		"draftId": draftData.DraftID, "offset": 0, "data": string(body),
	}); !written.OK {
		t.Fatalf("note_body_write = %+v", written)
	}
	created := bridgeRequest(t, note, "note_create", map[string]any{
		"title": "Release", "groupId": renamedData.Group.ID,
		"bodyDraftId": draftData.DraftID,
	})
	var createdData struct {
		Note engine.NoteSummary `json:"note"`
	}
	_ = json.Unmarshal(created.Data, &createdData)
	if !created.OK {
		t.Fatalf("note_create = %+v", created)
	}
	for _, method := range []string{"notes_list", "notes_search"} {
		response := bridgeRequest(t, note, method, map[string]any{
			"query": "release", "groupId": renamedData.Group.ID,
		})
		if !response.OK || !strings.Contains(string(response.Data), createdData.Note.ID) {
			t.Fatalf("%s = %+v", method, response)
		}
	}
	got := bridgeRequest(t, note, "note_get", map[string]any{"id": createdData.Note.ID})
	if !got.OK {
		t.Fatalf("note_get = %+v", got)
	}
	updated := bridgeRequest(t, note, "note_update", map[string]any{
		"id": createdData.Note.ID, "expectedRevision": createdData.Note.Revision,
		"title": "Release Plan",
	})
	if !updated.OK {
		t.Fatalf("note_update = %+v", updated)
	}
	updateDraft := bridgeRequest(t, note, "note_body_begin", map[string]any{
		"id": createdData.Note.ID, "expectedRevision": createdData.Note.Revision + 1,
		"bodyBytes": 1,
	})
	var updateDraftData struct {
		DraftID string `json:"draftId"`
	}
	_ = json.Unmarshal(updateDraft.Data, &updateDraftData)
	if aborted := bridgeRequest(t, note, "note_body_abort", updateDraftData); !aborted.OK {
		t.Fatalf("note_body_abort = %+v", aborted)
	}
	image := make([]byte, 33)
	copy(image[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(image[16:20], 1)
	binary.BigEndian.PutUint32(image[20:24], 1)
	asset := bridgeRequest(t, note, "asset_begin", map[string]any{
		"noteId": createdData.Note.ID, "mimeHint": "image/png",
		"size": len(image), "width": 1, "height": 1,
	})
	var assetData struct {
		Owner   string `json:"owner"`
		AssetID string `json:"assetId"`
	}
	_ = json.Unmarshal(asset.Data, &assetData)
	if written := bridgeRequest(t, note, "asset_write", map[string]any{
		"owner": assetData.Owner, "assetId": assetData.AssetID,
		"offset": 0, "data": base64.StdEncoding.EncodeToString(image),
	}); !written.OK {
		t.Fatalf("asset_write = %+v", written)
	}
	committed := bridgeRequest(t, note, "asset_commit", map[string]any{
		"owner": assetData.Owner, "assetId": assetData.AssetID,
		"size": len(image), "width": 1, "height": 1,
	})
	if !committed.OK {
		t.Fatalf("asset_commit = %+v", committed)
	}
	for _, method := range []string{"asset_stat", "asset_read"} {
		args := map[string]any{"owner": assetData.Owner, "assetId": assetData.AssetID}
		if method == "asset_read" {
			args["offset"] = 0
			args["length"] = len(image)
		}
		if response := bridgeRequest(t, note, method, args); !response.OK {
			t.Fatalf("%s = %+v", method, response)
		}
	}
	changes := bridgeRequest(t, note, "notes_changes", map[string]any{"after": 0})
	if !changes.OK {
		t.Fatalf("notes_changes = %+v", changes)
	}
	if deleted := bridgeRequest(t, note, "note_delete", map[string]any{
		"id": createdData.Note.ID, "expectedRevision": createdData.Note.Revision + 1,
	}); !deleted.OK {
		t.Fatalf("note_delete = %+v", deleted)
	}
	if deleted := bridgeRequest(t, note, "groups_delete", map[string]any{
		"id": renamedData.Group.ID, "expectedRevision": renamedData.Group.Revision,
	}); !deleted.OK {
		t.Fatalf("groups_delete = %+v", deleted)
	}
}

func TestServiceFiltersSearchAndBoundsDrafts(t *testing.T) {
	note := openProtocolEngine(t)
	group := serviceRequest(t, note, "groups_create", map[string]any{"path": "ops"})
	var groupData struct {
		Group engine.GroupView `json:"group"`
	}
	_ = json.Unmarshal(group.Data, &groupData)
	if group.Code != "ok" {
		t.Fatalf("groups_create = %s", group.Code)
	}
	created := serviceRequest(t, note, "notes_create", map[string]any{
		"title": "Deploy", "body": "rollback procedure", "groupId": groupData.Group.ID,
	})
	if created.Code != "ok" {
		t.Fatalf("notes_create = %s", created.Code)
	}
	if root := serviceRequest(t, note, "notes_search", map[string]any{
		"query": "rollback", "groupId": "",
	}); root.Code != "ok" || string(root.Data) != `{"notes":[]}` {
		t.Fatalf("root-filtered search = %s %s", root.Code, root.Data)
	}
	filtered := serviceRequest(t, note, "notes_search", map[string]any{
		"query": "rollback", "groupId": groupData.Group.ID,
	})
	if filtered.Code != "ok" || !strings.Contains(string(filtered.Data), `"title":"Deploy"`) {
		t.Fatalf("group-filtered search = %s %s", filtered.Code, filtered.Data)
	}
	draft := serviceRequest(t, note, "note_body_begin", map[string]any{"bodyBytes": 1})
	var draftData struct {
		DraftID string `json:"draftId"`
	}
	_ = json.Unmarshal(draft.Data, &draftData)
	tooLarge := serviceRequest(t, note, "note_body_write", map[string]any{
		"draftId": draftData.DraftID, "offset": 0, "data": strings.Repeat("x", 32<<10+1),
	})
	if tooLarge.Code != "limit" {
		t.Fatalf("oversize service draft write = %s", tooLarge.Code)
	}
}

func TestMCPFiltersRevisionAndReadLimit(t *testing.T) {
	note := openProtocolEngine(t)
	created := MCP(note, "plugin.natcatty.notes.create", []byte(
		`{"title":"Runbook","content":"recover the service","group":"ops"}`,
	))
	var createData struct {
		OK   bool `json:"ok"`
		Note struct {
			ID       string `json:"id"`
			Revision int64  `json:"revision"`
		} `json:"note"`
	}
	if err := json.Unmarshal(created, &createData); err != nil || !createData.OK {
		t.Fatalf("MCP create = %s (%v)", created, err)
	}
	search := MCP(note, "plugin.natcatty.notes.list", []byte(
		`{"query":"recover","group":"ops","limit":10}`,
	))
	if !strings.Contains(string(search), createData.Note.ID) {
		t.Fatalf("MCP filtered list = %s", search)
	}
	conflict := MCP(note, "plugin.natcatty.notes.update", []byte(
		`{"note_id":"`+createData.Note.ID+`","expected_revision":0,"title":"Changed"}`,
	))
	if !strings.Contains(string(conflict), `"code":"conflict"`) {
		t.Fatalf("MCP stale update = %s", conflict)
	}
	oversize := MCP(note, "plugin.natcatty.notes.get", []byte(
		`{"note_id":"`+createData.Note.ID+`","max_bytes":65537}`,
	))
	if !strings.Contains(string(oversize), `"code":"limit"`) {
		t.Fatalf("MCP oversize get = %s", oversize)
	}
	body := MCP(note, "plugin.natcatty.notes.get", []byte(
		`{"note_id":"`+createData.Note.ID+`","include_body":true,"max_bytes":4}`,
	))
	if !strings.Contains(string(body), `"body":"reco"`) {
		t.Fatalf("MCP bounded get = %s", body)
	}
	updated := MCP(note, "plugin.natcatty.notes.update", []byte(
		`{"note_id":"`+createData.Note.ID+`","expected_revision":1,"title":"Updated"}`,
	))
	if !strings.Contains(string(updated), `"title":"Updated"`) {
		t.Fatalf("MCP update = %s", updated)
	}
	deleted := MCP(note, "plugin.natcatty.notes.delete", []byte(
		`{"note_id":"`+createData.Note.ID+`","expected_revision":2}`,
	))
	if !strings.Contains(string(deleted), `"deleted":true`) {
		t.Fatalf("MCP delete = %s", deleted)
	}
	imported := MCP(note, "plugin.natcatty.notes.import", []byte(
		`{"documents":"[{\"title\":\"Imported\",\"content\":\"body\"}]","group":"ops"}`,
	))
	if !strings.Contains(string(imported), `"count":1`) ||
		!strings.Contains(string(imported), `"title":"Imported"`) {
		t.Fatalf("MCP import = %s", imported)
	}
}

type fakeHostBridge struct {
	hosts       []HostSummary
	picked      HostSummary
	connectedID string
}

func (f *fakeHostBridge) ListHosts() ([]HostSummary, error) { return f.hosts, nil }
func (f *fakeHostBridge) PickHost() (HostSummary, error)    { return f.picked, nil }
func (f *fakeHostBridge) ConnectHost(hostID string) (SessionInfo, error) {
	f.connectedID = hostID
	return SessionInfo{ID: "sess-1", HostID: hostID, Title: "Prod"}, nil
}

func TestBridgeHostLinksAndWorkspaceHostActions(t *testing.T) {
	note := openProtocolEngine(t)
	hostBridge := &fakeHostBridge{
		hosts:  []HostSummary{{ID: "host-1", Label: "Prod API", Hostname: "10.0.0.5", Port: 22, Protocol: "ssh"}},
		picked: HostSummary{ID: "host-1", Label: "Prod API", Hostname: "10.0.0.5", Port: 22, Protocol: "ssh"},
	}

	groupResp := BridgeWithHost(note, hostBridge, "groups_create", []byte(`{"path":"ops/prod"}`))
	var createdGroup struct {
		OK   bool `json:"ok"`
		Data struct {
			Group struct {
				ID       string `json:"id"`
				Revision int64  `json:"revision"`
			} `json:"group"`
		} `json:"data"`
	}
	if err := json.Unmarshal(groupResp, &createdGroup); err != nil || !createdGroup.OK {
		t.Fatalf("groups_create = %s (%v)", groupResp, err)
	}

	linkGroupResp := BridgeWithHost(note, hostBridge, "groups_host_links", []byte(
		`{"id":"`+createdGroup.Data.Group.ID+`","expectedRevision":1,"hostLinks":[{"hostId":"host-1","label":"Prod API"},{"hostId":"host-1","label":"Duplicate"}]}`,
	))
	if !strings.Contains(string(linkGroupResp), `"ok":true`) ||
		!strings.Contains(string(linkGroupResp), `"hostId":"host-1"`) ||
		strings.Contains(string(linkGroupResp), `"Duplicate"`) {
		t.Fatalf("groups_host_links = %s", linkGroupResp)
	}

	noteResp := BridgeWithHost(note, hostBridge, "note_create", []byte(
		`{"title":"Deploy","groupId":"`+createdGroup.Data.Group.ID+`","hostLinks":[{"hostId":"host-1","label":"Prod API"}]}`,
	))
	if !strings.Contains(string(noteResp), `"ok":true`) ||
		!strings.Contains(string(noteResp), `"hostId":"host-1"`) {
		t.Fatalf("note_create with hostLinks = %s", noteResp)
	}

	pickedResp := BridgeWithHost(note, hostBridge, "host_pick", []byte(`{}`))
	if !strings.Contains(string(pickedResp), `"ok":true`) || !strings.Contains(string(pickedResp), `"Prod API"`) {
		t.Fatalf("host_pick = %s", pickedResp)
	}

	connectResp := BridgeWithHost(note, hostBridge, "host_connect", []byte(`{"hostId":"host-1"}`))
	if !strings.Contains(string(connectResp), `"ok":true`) || hostBridge.connectedID != "host-1" {
		t.Fatalf("host_connect = %s, connected=%q", connectResp, hostBridge.connectedID)
	}
}
