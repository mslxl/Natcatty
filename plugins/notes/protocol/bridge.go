package protocol

import (
	"encoding/base64"

	"github.com/mslxl/natcatty/plugins/notes/engine"
)

// HostSummary is a non-secret Vault Host projection returned by hosts_list and
// host_pick through the host workspace service.
type HostSummary struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Hostname string   `json:"hostname"`
	Port     int      `json:"port"`
	Protocol string   `json:"protocol"`
	Username string   `json:"username"`
	Tags     []string `json:"tags,omitempty"`
}

// SessionInfo is the minimal summary returned after opening a linked Host.
type SessionInfo struct {
	ID     string `json:"id"`
	HostID string `json:"hostId"`
	Title  string `json:"title,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// HostBridge exposes the host workspace's hosts and sessions services to the
// WebView bridge without coupling protocol tests to WASM imports.
type HostBridge interface {
	ListHosts() ([]HostSummary, error)
	PickHost() (HostSummary, error)
	ConnectHost(hostID string) (SessionInfo, error)
}

func Bridge(note *engine.Engine, method string, raw []byte) []byte {
	return BridgeWithHost(note, nil, method, raw)
}

func BridgeWithHost(note *engine.Engine, host HostBridge, method string, raw []byte) []byte {
	if note == nil {
		return bridgeFailure(engine.KindUnavailable, "Note engine is unavailable")
	}
	data, err := bridge(note, host, method, raw)
	if err != nil {
		return respondBridge(err)
	}
	return bridgeSuccess(data)
}

func bridge(note *engine.Engine, host HostBridge, method string, raw []byte) (any, error) {
	switch method {
	case "notes_list":
		var args struct {
			Cursor             string  `json:"cursor"`
			Limit              int     `json:"limit"`
			GroupID            *string `json:"groupId"`
			GroupPath          *string `json:"groupPath"`
			IncludeDescendants bool    `json:"includeDescendants"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		filter, err := resolveGroupFilter(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		return note.ListNotesFiltered(args.Cursor, args.Limit, filter, args.IncludeDescendants)
	case "notes_search":
		var args struct {
			Query              string  `json:"query"`
			Cursor             string  `json:"cursor"`
			Limit              int     `json:"limit"`
			GroupID            *string `json:"groupId"`
			GroupPath          *string `json:"groupPath"`
			IncludeDescendants bool    `json:"includeDescendants"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		filter, err := resolveGroupFilter(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		return note.SearchNotesFiltered(args.Query, args.Cursor, args.Limit, filter, args.IncludeDescendants)
	case "note_get":
		var args struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		summary, bodyBytes, hash, err := note.GetNote(args.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"note": summary, "bodyBytes": bodyBytes, "bodySha256": hash}, nil
	case "note_body_read":
		var args struct {
			ID     string `json:"id"`
			Offset int    `json:"offset"`
			Length int    `json:"length"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.Length <= 0 || args.Length > engine.MaxBridgeBodyChunk {
			return nil, fails(engine.KindTooLarge, "UI body reads are limited to 8 KiB")
		}
		data, eof, revision, err := note.ReadNoteBody(args.ID, args.Offset, args.Length)
		if err != nil {
			return nil, err
		}
		return map[string]any{"data": data, "eof": eof, "revision": revision}, nil
	case "note_create":
		var args struct {
			Title       string             `json:"title"`
			GroupID     string             `json:"groupId"`
			BodyDraftID string             `json:"bodyDraftId"`
			HostLinks   *[]engine.HostLink `json:"hostLinks"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		created, err := note.CreateNoteWithGroup(engine.NoteCreateArgs{
			Title:     args.Title,
			GroupID:   &args.GroupID,
			DraftID:   args.BodyDraftID,
			HostLinks: args.HostLinks,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"note": created}, nil
	case "note_update":
		var args struct {
			ID               string             `json:"id"`
			ExpectedRevision int64              `json:"expectedRevision"`
			DraftID          string             `json:"draftId"`
			Title            *string            `json:"title"`
			GroupID          *string            `json:"groupId"`
			HostLinks        *[]engine.HostLink `json:"hostLinks"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		updated, err := note.UpdateNoteWithGroup(engine.NoteUpdateArgs{
			ID:               args.ID,
			ExpectedRevision: args.ExpectedRevision,
			Title:            args.Title,
			GroupID:          args.GroupID,
			DraftID:          args.DraftID,
			HostLinks:        args.HostLinks,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"note": updated}, nil
	case "note_delete":
		var args struct {
			ID               string `json:"id"`
			ExpectedRevision int64  `json:"expectedRevision"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if err := note.DeleteNote(args.ID, args.ExpectedRevision); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "groups_list":
		var args struct {
			Cursor             string  `json:"cursor"`
			Limit              int     `json:"limit"`
			GroupID            *string `json:"groupId"`
			GroupPath          *string `json:"groupPath"`
			IncludeDescendants bool    `json:"includeDescendants"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		filter, err := resolveGroupFilter(note, args.GroupID, args.GroupPath)
		if err != nil {
			return nil, err
		}
		return note.ListGroupsFiltered(args.Cursor, args.Limit, filter, args.IncludeDescendants)
	case "groups_create":
		var args struct {
			Path     string `json:"path"`
			OrderKey *int64 `json:"orderKey"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		group, created, err := note.CreateGroupOrder(args.Path, args.OrderKey)
		if err != nil {
			return nil, err
		}
		return map[string]any{"group": group, "createdGroups": created}, nil
	case "groups_rename":
		var args struct {
			ID               string `json:"id"`
			ExpectedRevision int64  `json:"expectedRevision"`
			Path             string `json:"path"`
			OrderKey         *int64 `json:"orderKey"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		group, created, err := note.RenameGroupWithAncestors(args.ID, args.ExpectedRevision, args.Path, args.OrderKey)
		if err != nil {
			return nil, err
		}
		return map[string]any{"group": group, "createdGroups": created}, nil
	case "groups_delete":
		var args struct {
			ID               string `json:"id"`
			ExpectedRevision int64  `json:"expectedRevision"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if _, err := note.DeleteGroup(args.ID, args.ExpectedRevision); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "groups_host_links":
		var args struct {
			ID               string            `json:"id"`
			ExpectedRevision int64             `json:"expectedRevision"`
			HostLinks        []engine.HostLink `json:"hostLinks"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		group, err := note.UpdateGroupHostLinks(args.ID, args.ExpectedRevision, args.HostLinks)
		if err != nil {
			return nil, err
		}
		return map[string]any{"group": group}, nil
	case "hosts_list":
		if host == nil {
			return map[string]any{"hosts": []HostSummary{}}, nil
		}
		hosts, err := host.ListHosts()
		if err != nil {
			return nil, err
		}
		if hosts == nil {
			hosts = []HostSummary{}
		}
		return map[string]any{"hosts": hosts}, nil
	case "host_pick":
		if host == nil {
			return nil, fails(engine.KindUnavailable, "Host picker is unavailable")
		}
		picked, err := host.PickHost()
		if err != nil {
			return nil, err
		}
		return map[string]any{"host": picked}, nil
	case "host_connect":
		if host == nil {
			return nil, fails(engine.KindUnavailable, "Host connection service is unavailable")
		}
		var args struct {
			HostID string `json:"hostId"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if args.HostID == "" {
			return nil, failInput("hostId is required")
		}
		session, err := host.ConnectHost(args.HostID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"session": session}, nil
	case "note_body_begin":
		var args struct {
			ID               string `json:"id"`
			ExpectedRevision int64  `json:"expectedRevision"`
			BodyBytes        int    `json:"bodyBytes"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		draftID, noteID, revision, _, err := note.BeginBodyDraft(args.ID, args.ExpectedRevision, args.BodyBytes)
		if err != nil {
			return nil, err
		}
		return map[string]any{"draftId": draftID, "noteId": noteID, "revision": revision, "chunkBytes": engine.MaxBridgeBodyChunk}, nil
	case "note_body_write":
		var args struct {
			DraftID string `json:"draftId"`
			Offset  int    `json:"offset"`
			Data    string `json:"data"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if len(args.Data) > engine.MaxBridgeBodyChunk {
			return nil, fails(engine.KindTooLarge, "UI body writes are limited to 8 KiB")
		}
		received, err := note.WriteBodyDraft(args.DraftID, args.Offset, args.Data)
		if err != nil {
			return nil, err
		}
		return map[string]any{"received": received}, nil
	case "note_body_abort":
		var args struct {
			DraftID string `json:"draftId"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if err := note.AbortBodyDraft(args.DraftID); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "notes_changes":
		var args struct {
			After int64 `json:"after"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		return note.Changes(args.After)
	case "asset_begin":
		var args struct {
			NoteID   string `json:"noteId"`
			MIMEHint string `json:"mimeHint"`
			Size     int    `json:"size"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		return note.BeginAsset(args.NoteID, args.MIMEHint, args.Size, args.Width, args.Height)
	case "asset_write":
		var args struct {
			Owner   string `json:"owner"`
			AssetID string `json:"assetId"`
			Offset  int    `json:"offset"`
			Data    string `json:"data"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		decoded, err := base64.StdEncoding.DecodeString(args.Data)
		if err != nil {
			return nil, failInput("image chunk is not valid base64")
		}
		received, err := note.WriteAsset(args.Owner, args.AssetID, args.Offset, decoded)
		if err != nil {
			return nil, err
		}
		return map[string]any{"received": received}, nil
	case "asset_commit":
		var args struct {
			Owner   string `json:"owner"`
			AssetID string `json:"assetId"`
			Size    int    `json:"size"`
			Width   int    `json:"width"`
			Height  int    `json:"height"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		return note.CommitAsset(args.Owner, args.AssetID, args.Size, args.Width, args.Height)
	case "asset_abort":
		var args struct {
			Owner   string `json:"owner"`
			AssetID string `json:"assetId"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		if err := note.AbortAsset(args.Owner, args.AssetID); err != nil {
			return nil, err
		}
		return map[string]any{}, nil
	case "asset_stat":
		var args struct {
			Owner   string `json:"owner"`
			AssetID string `json:"assetId"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		return note.StatAsset(args.Owner, args.AssetID)
	case "asset_read":
		var args struct {
			Owner   string `json:"owner"`
			AssetID string `json:"assetId"`
			Offset  int    `json:"offset"`
			Length  int    `json:"length"`
		}
		if err := decodeArgs(raw, &args); err != nil {
			return nil, err
		}
		data, eof, mime, size, err := note.ReadAsset(args.Owner, args.AssetID, args.Offset, args.Length)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"data": base64.StdEncoding.EncodeToString(data), "eof": eof,
			"mime": mime, "size": size,
		}, nil
	default:
		return nil, failInput("method is not in the Note View bridge allowlist")
	}
}
