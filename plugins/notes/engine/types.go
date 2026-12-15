package engine

import (
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	SchemaVersion       = 1
	MigrationVersion    = 1
	MigrationSource     = "vault_notes_v1"
	MigrationWriting    = "writing"
	MigrationDone       = "done"
	MaxIDBytes          = 128
	MaxTitleBytes       = 255
	MaxGroupPathBytes   = 1024
	MaxGroupLabelBytes  = 255
	MaxBodyBytes        = 1 << 20
	MaxImageBytes       = 4 << 20
	MaxAssetTotalBytes  = 24 << 20
	MaxAssetSide        = 16384
	MaxAssetPixels      = 50_000_000
	MaxBridgeBodyChunk  = 8 << 10
	MaxServiceBodyChunk = 64 << 10
	MaxBridgeAssetChunk = 44 << 10
	MaxResponseBytes    = 48 << 10
	MaxDraftBytes       = 1 << 20
)

// KV is Plugin Private Storage. Errors matching ErrTooLarge or ErrQuota are
// translated by adapters into the engine vocabulary.
type KV interface {
	Get(key string) ([]byte, bool, error)
	Set(key string, value []byte) error
	Delete(key string) error
	List(prefix string) ([]string, error)
}

// Runtime supplies the host clock and CSPRNG without making the engine depend
// on a WASM runtime.
type Runtime interface {
	Now() int64
	Random([]byte) error
}

type NoteMeta struct {
	Version    int    `json:"v"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	GroupID    string `json:"groupId"`
	OrderKey   int64  `json:"orderKey"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
	Revision   int64  `json:"revision"`
	BodySlot   int    `json:"bodySlot"`
	BodyBytes  int    `json:"bodyBytes"`
	BodySHA256 string `json:"bodySha256"`
}

type NoteSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	GroupID   string `json:"groupId"`
	GroupPath string `json:"groupPath"`
	OrderKey  int64  `json:"orderKey"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	BodyBytes int    `json:"bodyBytes"`
}

func (n NoteMeta) Summary(groupPath string) NoteSummary {
	return NoteSummary{
		ID: n.ID, Title: n.Title, GroupID: n.GroupID, GroupPath: groupPath,
		OrderKey: n.OrderKey, Revision: n.Revision,
		CreatedAt: formatTime(n.CreatedAt), UpdatedAt: formatTime(n.UpdatedAt),
		BodyBytes: n.BodyBytes,
	}
}

type SearchItem struct {
	NoteSummary
	Snippet string `json:"snippet,omitempty"`
}

type GroupMeta struct {
	Version   int    `json:"v"`
	ID        string `json:"id"`
	ParentID  string `json:"parentId"`
	Name      string `json:"name"`
	OrderKey  int64  `json:"orderKey"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
	Revision  int64  `json:"revision"`
	DeletedAt int64  `json:"deletedAt"`
}

type GroupView struct {
	ID        string `json:"id"`
	ParentID  string `json:"parentId"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	OrderKey  int64  `json:"orderKey"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type Change struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Revision  int64  `json:"revision"`
	Change    string `json:"change,omitempty"`
	Deleted   bool   `json:"deleted"`
	Title     string `json:"title,omitempty"`
	GroupID   string `json:"groupId,omitempty"`
	ParentID  string `json:"parentId,omitempty"`
	Name      string `json:"name,omitempty"`
	Path      string `json:"path,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type ChangePage struct {
	Sequence int64    `json:"sequence"`
	Changes  []Change `json:"changes"`
	Reset    bool     `json:"reset,omitempty"`
}

type AssetMeta struct {
	Version   int    `json:"v"`
	NoteID    string `json:"noteId"`
	MIME      string `json:"mime"`
	Size      int    `json:"size"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Chunks    int    `json:"chunks"`
	SHA256    string `json:"sha256"`
	CreatedAt int64  `json:"createdAt"`
}

type AssetStat struct {
	MIME   string `json:"mime"`
	Size   int    `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	SHA256 string `json:"sha256"`
}

type schemaRecord struct {
	Version int `json:"v"`
}

type migrationRecord struct {
	Version      int    `json:"v"`
	State        string `json:"state"`
	Source       string `json:"source"`
	SourceDigest string `json:"sourceDigest"`
	Notes        int    `json:"notes"`
	Groups       int    `json:"groups"`
	StartedAt    int64  `json:"startedAt"`
	CompletedAt  int64  `json:"completedAt"`
}

type eventLog struct {
	Sequence int64    `json:"sequence"`
	Changes  []Change `json:"changes"`
}

func normalizeTitle(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fail(KindBadRequest, "title is required")
	}
	if len(value) > MaxTitleBytes || !utf8.ValidString(value) {
		return "", fail(KindBadRequest, "title must be valid UTF-8 no longer than %d bytes", MaxTitleBytes)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", fail(KindBadRequest, "title contains a control character")
		}
	}
	return value, nil
}

func normalizePath(value string) (string, error) {
	value = strings.ReplaceAll(value, `\`, "/")
	parts := strings.Split(value, "/")
	out := parts[:0]
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	value = strings.Join(out, "/")
	if value == "" {
		return "", nil
	}
	if len(value) > MaxGroupPathBytes || !utf8.ValidString(value) {
		return "", fail(KindBadRequest, "group path is invalid or too long")
	}
	for _, part := range out {
		if len(part) > MaxGroupLabelBytes {
			return "", fail(KindBadRequest, "group label is too long")
		}
		for _, r := range part {
			if unicode.IsControl(r) {
				return "", fail(KindBadRequest, "group path contains a control character")
			}
		}
	}
	return value, nil
}

func validID(id string) bool {
	if id == "" || len(id) > MaxIDBytes || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func formatTime(nanoseconds int64) string {
	return time.Unix(0, nanoseconds).UTC().Format(time.RFC3339Nano)
}

func encode(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fail(KindInternal, "encode record: %v", err)
	}
	return data, nil
}

func decode(data []byte, value any) error {
	if err := json.Unmarshal(data, value); err != nil {
		return fail(KindCorrupt, "decode record: %v", err)
	}
	return nil
}
