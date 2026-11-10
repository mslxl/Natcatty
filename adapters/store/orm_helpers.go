package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	domainconn "github.com/mslxl/natcatty/domain/connection"
	domainforward "github.com/mslxl/natcatty/domain/forwarding"
	domainhistory "github.com/mslxl/natcatty/domain/history"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type dataSchemaRow struct {
	Data string `gorm:"column:data"`
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func loadDataRows(tx *gorm.DB, model any, order ...string) ([]string, error) {
	return loadDataRowsWhere(tx, model, "", order...)
}

// loadDataRowsWhere loads the canonical JSON of the rows matching condition
// (empty matches every row) in the requested order.
func loadDataRowsWhere(tx *gorm.DB, model any, condition string, order ...string) ([]string, error) {
	query := tx.Model(model).Select("data")
	if condition != "" {
		query = query.Where(condition)
	}
	for _, expression := range order {
		query = query.Order(expression)
	}
	var rows []dataSchemaRow
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	data := make([]string, 0, len(rows))
	for _, row := range rows {
		data = append(data, row.Data)
	}
	return data, nil
}

func loadDataRow(tx *gorm.DB, model any, condition any) (string, bool, error) {
	var row dataSchemaRow
	err := tx.Model(model).Where(condition).First(&row).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	return row.Data, true, nil
}

func upsertModel(tx *gorm.DB, model any, conflict string, updates ...string) error {
	return upsertModelWithConflicts(tx, model, []string{conflict}, updates...)
}

func upsertModelWithConflicts(tx *gorm.DB, model any, conflicts []string, updates ...string) error {
	columns := make([]clause.Column, 0, len(conflicts))
	for _, conflict := range conflicts {
		columns = append(columns, clause.Column{Name: conflict})
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   columns,
		DoUpdates: clause.AssignmentColumns(updates),
	}).Create(model).Error
}

func deleteModel(tx *gorm.DB, model any, condition any) (int64, error) {
	result := tx.Where(condition).Delete(model)
	return result.RowsAffected, result.Error
}

func deleteAll(tx *gorm.DB, model any) error {
	return tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(model).Error
}

func marshalData(value any, label string) (string, error) {
	data, err := marshalNoEscape(value)
	if err != nil {
		return "", fmt.Errorf("store: encode %s: %w", label, err)
	}
	return string(data), nil
}

// marshalNoEscape encodes value as compact JSON without HTML escaping. The
// aggregate records carry host-opaque json.RawMessage values; encoding/json's
// default would expand '<', '>', and '&' to six-byte escapes, and a re-encode
// of an already stored RawMessage cannot undo that. The stored form is the
// canonical, unexpanded representation the size limits are measured on.
func marshalNoEscape(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	data := buffer.Bytes()
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
	}
	return append([]byte(nil), data...), nil
}

func decodeData(data, label string, value any) error {
	if err := json.Unmarshal([]byte(data), value); err != nil {
		return fmt.Errorf("store: decode %s: %w", label, err)
	}
	return nil
}

func decodeDataList[T any](data []string, label string) ([]T, error) {
	values := make([]T, 0, len(data))
	for _, item := range data {
		var value T
		if err := decodeData(item, label, &value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

// hostModel projects one Host onto the indexed row. The display path is
// derived and never persisted: the aggregate JSON carries the stable GroupID,
// and the tree turns it into a path on read.
func hostModel(host domainvault.Host) (hostSchema, error) {
	if err := host.Validate(); err != nil {
		return hostSchema{}, fmt.Errorf("store: save Host: %w", err)
	}
	stored := host
	stored.Group = ""
	data, err := marshalData(stored, "Host")
	if err != nil {
		return hostSchema{}, err
	}
	return hostSchema{
		ID: string(host.ID), Label: host.Label, Hostname: host.Hostname,
		Port: int64(host.Port), Username: host.Username, Protocol: string(host.Protocol),
		GroupID: host.GroupID, Pinned: int64(boolInt(host.Pinned)), OrderKey: host.OrderKey,
		CreatedAt: host.CreatedAt.UnixMilli(), UpdatedAt: host.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

// groupModel projects one Host Group onto the tree row. The path is derived
// and never persisted; identity, parent, and name are the stored structure.
func groupModel(group domainvault.Group) (hostGroupSchema, error) {
	if group.ID == "" {
		if group.Path == "" {
			return hostGroupSchema{}, fmt.Errorf("store: Host Group has no identity")
		}
		group.ID = domainvault.GroupIDFromPath(group.Path)
	}
	if group.Name == "" {
		group.Name = domainvault.GroupName(group.Path)
	}
	stored := group
	stored.Path = ""
	data, err := marshalData(stored, "Host Group")
	if err != nil {
		return hostGroupSchema{}, err
	}
	return hostGroupSchema{
		ID: group.ID, ParentID: group.ParentID, Name: group.Name,
		Notes: group.Notes, OrderKey: group.OrderKey,
		CreatedAt: group.CreatedAt.UnixMilli(), UpdatedAt: group.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

// decodeGroupRows turns stored aggregates into groups with their derived paths.
func decodeGroupRows(data []string) ([]domainvault.Group, error) {
	groups, err := decodeDataList[domainvault.Group](data, "Host Group")
	if err != nil {
		return nil, err
	}
	return domainvault.MaterializeGroupPaths(groups), nil
}

func keyModel(key domainvault.Key) (sshKeySchema, error) {
	if key.ID == "" || key.Label == "" {
		return sshKeySchema{}, fmt.Errorf("store: save SSH Key: missing identity")
	}
	data, err := marshalData(key, "SSH Key")
	if err != nil {
		return sshKeySchema{}, err
	}
	return sshKeySchema{
		ID: string(key.ID), Label: key.Label, Type: string(key.Type), Source: string(key.Source),
		OrderKey: key.OrderKey, CreatedAt: key.CreatedAt.UnixMilli(), UpdatedAt: key.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func identityModel(identity domainvault.Identity) (identitySchema, error) {
	if identity.ID == "" || identity.Label == "" {
		return identitySchema{}, fmt.Errorf("store: save Identity: missing identity")
	}
	data, err := marshalData(identity, "Identity")
	if err != nil {
		return identitySchema{}, err
	}
	return identitySchema{
		ID: string(identity.ID), Label: identity.Label, Username: identity.Username,
		AuthMethod: string(identity.AuthMethod), KeyID: string(identity.KeyID),
		OrderKey: identity.OrderKey, CreatedAt: identity.CreatedAt.UnixMilli(),
		UpdatedAt: identity.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func forwardingRuleModel(rule domainforward.Rule) (forwardingRuleSchema, error) {
	if rule.ID == "" {
		return forwardingRuleSchema{}, fmt.Errorf("store: save Port Forwarding Rule: empty id")
	}
	if err := rule.Validate(); err != nil {
		return forwardingRuleSchema{}, fmt.Errorf("store: save Port Forwarding Rule: %w", err)
	}
	data, err := marshalData(rule, "Port Forwarding Rule")
	if err != nil {
		return forwardingRuleSchema{}, err
	}
	return forwardingRuleSchema{
		ID: string(rule.ID), Label: rule.Label, Type: string(rule.Type), HostID: string(rule.HostID),
		BindAddress: rule.BindAddress, LocalPort: int64(rule.LocalPort), OrderKey: rule.OrderKey,
		CreatedAt: rule.CreatedAt.UnixMilli(), UpdatedAt: rule.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func proxyProfileModel(profile domainvault.ProxyProfile) (proxyProfileSchema, error) {
	if profile.ID == "" {
		return proxyProfileSchema{}, fmt.Errorf("store: Proxy Profile has no id")
	}
	data, err := marshalData(profile, "Proxy Profile")
	if err != nil {
		return proxyProfileSchema{}, err
	}
	return proxyProfileSchema{
		ID: profile.ID, Label: profile.Label, Type: string(profile.Config.Type), Host: profile.Config.Host,
		Port: int64(profile.Config.Port), OrderKey: profile.OrderKey,
		CreatedAt: profile.CreatedAt.UnixMilli(), UpdatedAt: profile.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

// dataProfileModel projects one provider-owned DataProfile onto its indexed
// row. The aggregate JSON carries the full record, including its pluginData.
func dataProfileModel(profile domainplugin.DataProfile) (dataProfileSchema, error) {
	if err := domainplugin.ValidateDataProfile(profile); err != nil {
		return dataProfileSchema{}, fmt.Errorf("store: save data profile: %w", err)
	}
	data, err := marshalData(profile, "data profile")
	if err != nil {
		return dataProfileSchema{}, err
	}
	return dataProfileSchema{
		ID: profile.ID, Provider: profile.Provider, Label: profile.Label,
		Mode: string(profile.Mode), UpdatedAt: profile.UpdatedAt.UnixMilli(),
		Data: data,
	}, nil
}

func networkProfileModel(profile domainvault.NetworkProfile) (networkProfileSchema, error) {
	if profile.ID == "" {
		return networkProfileSchema{}, fmt.Errorf("store: Network Profile has no id")
	}
	data, err := marshalData(profile, "Network Profile")
	if err != nil {
		return networkProfileSchema{}, err
	}
	return networkProfileSchema{
		ID: profile.ID, Label: profile.Label, Kind: string(profile.Kind),
		OrderKey: profile.OrderKey, CreatedAt: profile.CreatedAt.UnixMilli(),
		UpdatedAt: profile.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func snippetModel(snippet domainvault.Snippet) (snippetSchema, error) {
	if snippet.ID == "" {
		return snippetSchema{}, fmt.Errorf("store: Snippet has no id")
	}
	data, err := marshalData(snippet, "Snippet")
	if err != nil {
		return snippetSchema{}, err
	}
	return snippetSchema{
		ID: snippet.ID, Label: snippet.Label, PackagePath: snippet.Package, OrderKey: snippet.OrderKey,
		CreatedAt: snippet.CreatedAt.UnixMilli(), UpdatedAt: snippet.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func snippetPackageModel(pkg domainvault.SnippetPackage) (snippetPackageSchema, error) {
	if pkg.Path == "" {
		return snippetPackageSchema{}, fmt.Errorf("store: Snippet package has no path")
	}
	data, err := marshalData(pkg, "Snippet package")
	if err != nil {
		return snippetPackageSchema{}, err
	}
	return snippetPackageSchema{
		Path: pkg.Path, OrderKey: pkg.OrderKey, CreatedAt: pkg.CreatedAt.UnixMilli(),
		UpdatedAt: pkg.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func noteModel(note domainvault.Note) (noteSchema, error) {
	if note.ID == "" {
		return noteSchema{}, fmt.Errorf("store: Vault Note has no id")
	}
	data, err := marshalData(note, "Vault Note")
	if err != nil {
		return noteSchema{}, err
	}
	return noteSchema{
		ID: note.ID, Title: note.Title, GroupPath: note.Group, OrderKey: note.OrderKey,
		CreatedAt: note.CreatedAt.UnixMilli(), UpdatedAt: note.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func noteGroupModel(group domainvault.NoteGroup) (noteGroupSchema, error) {
	if group.Path == "" {
		return noteGroupSchema{}, fmt.Errorf("store: Note Group has no path")
	}
	data, err := marshalData(group, "Note Group")
	if err != nil {
		return noteGroupSchema{}, err
	}
	return noteGroupSchema{
		Path: group.Path, OrderKey: group.OrderKey, CreatedAt: group.CreatedAt.UnixMilli(),
		UpdatedAt: group.UpdatedAt.UnixMilli(), Data: data,
	}, nil
}

func knownHostModel(record domainconn.KnownHost) (knownHostSchema, error) {
	data, err := marshalData(record, "Known Host")
	if err != nil {
		return knownHostSchema{}, err
	}
	return knownHostSchema{
		ID: record.ID, Hostname: record.Hostname, Port: int64(record.Port), KeyType: record.KeyType,
		Fingerprint: record.Fingerprint, PublicKey: record.PublicKey,
		DiscoveredAt: record.DiscoveredAt.UnixMilli(), LastSeen: record.LastSeen.UnixMilli(),
		ConvertedToHostID: record.ConvertedToHostID, OrderKey: record.Order, Data: data,
	}, nil
}

func connectionLogModel(log domainhistory.ConnectionLog) (connectionLogSchema, error) {
	if log.ID == "" {
		return connectionLogSchema{}, fmt.Errorf("store: connection log has no id")
	}
	data, err := marshalData(log, "connection log")
	if err != nil {
		return connectionLogSchema{}, err
	}
	return connectionLogSchema{
		ID: log.ID, SessionID: string(log.SessionID), HostID: string(log.HostID), HostLabel: log.HostLabel,
		Hostname: log.Hostname, Username: log.Username, Kind: log.Kind, Status: string(log.Status),
		Error: log.Error, StartedAt: log.StartedAt.UnixMilli(), EndedAt: log.EndedAt.UnixMilli(), Data: data,
	}, nil
}

func historyEntryModel(entry domainhistory.Entry) (historyEntrySchema, error) {
	if entry.ID == "" {
		return historyEntrySchema{}, fmt.Errorf("store: history entry has no id")
	}
	data, err := marshalData(entry, "history entry")
	if err != nil {
		return historyEntrySchema{}, err
	}
	return historyEntrySchema{
		ID: entry.ID, SessionID: string(entry.SessionID), SessionUUID: entry.SessionUUID,
		HostID: string(entry.HostID), HostLabel: entry.HostLabel, Scope: entry.Scope,
		Command: entry.Command, CWD: entry.CWD, Shell: entry.Shell,
		Source: entry.Source, RecordedAt: entry.RecordedAt.UnixMilli(),
		FinishedAt: timestampMilli(entry.FinishedAt), Duration: int64(entry.Duration),
		ExitCode: int64(entry.ExitCode), HasExitCode: int64(boolInt(entry.HasExitCode)),
		Origin: entry.Origin, Author: entry.Author, AuthorKind: entry.AuthorKind,
		Intent: entry.Intent, DeletedAt: timestampMilli(entry.DeletedAt),
		CaptureTier: int64(entry.CaptureTier), Data: data,
	}, nil
}

// timestampMilli encodes a zero time as 0 so old rows and rows without the
// field keep the column's zero default instead of a negative epoch.
func timestampMilli(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}
