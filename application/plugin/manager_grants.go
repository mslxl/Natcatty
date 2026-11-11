package plugin

import (
	"context"
	"fmt"
	"strings"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// SaveGrant persists one allow-always runtime grant in the subject's host-owned
// state record. A development or built-in subject has no record, so the grant
// stays for the life of the process; the authority still stores it.
func (m *Manager) SaveGrant(ctx context.Context, subject AuthoritySubject,
	grant domainplugin.PermissionGrant) error {
	m.grantStoreMu.Lock()
	defer m.grantStoreMu.Unlock()
	record, ok, err := m.recordForSubject(ctx, subject)
	if err != nil || !ok {
		return err
	}
	grant = grant.Normalize()
	record.AddGrant(grant)
	record.NormalizeGrants(string(subject))
	return m.saveSubjectRecord(ctx, record)
}

// DeleteGrant removes one persisted grant. Other grants for the same
// permission in the same record stay untouched.
func (m *Manager) DeleteGrant(ctx context.Context, subject AuthoritySubject,
	grantID string) error {
	m.grantStoreMu.Lock()
	defer m.grantStoreMu.Unlock()
	record, ok, err := m.recordForSubject(ctx, subject)
	if err != nil || !ok {
		return err
	}
	record.NormalizeGrants(string(subject))
	if !record.RemoveGrantByID(grantID) {
		return nil
	}
	return m.saveSubjectRecord(ctx, record)
}

// TouchGrant persists the last successful use of one stored persistent grant.
// It is best-effort from the data path: a grant that is not in a stored record
// (for example a development or built-in instance) keeps LastUsedAt in memory.
func (m *Manager) TouchGrant(ctx context.Context, subject AuthoritySubject,
	grantID string, at time.Time) error {
	if m == nil || grantID == "" {
		return nil
	}
	m.grantStoreMu.Lock()
	defer m.grantStoreMu.Unlock()
	record, ok, err := m.recordForSubject(ctx, subject)
	if err != nil || !ok {
		return err
	}
	record.NormalizeGrants(string(subject))
	for i := range record.Grants {
		if record.Grants[i].StableID() != grantID {
			continue
		}
		if record.Grants[i].Persistence != domainplugin.GrantPersistencePersistent {
			return nil
		}
		record.Grants[i].LastUsedAt = at.UTC()
		return m.saveSubjectRecord(ctx, record)
	}
	return nil
}

// RevokeGrant removes exactly one grant from a plugin. Only handles issued
// under that grant fail; other grants of the same permission and live handles
// they issued stay usable. The plugin is never unloaded by a per-grant revoke.
func (m *Manager) RevokeGrant(ctx context.Context, id, grantID string) error {
	if strings.TrimSpace(grantID) == "" {
		return &InvalidRequestError{Problem: "grant id must not be empty"}
	}
	if appID, ok := appDirectoryKeyID(id); ok {
		return m.revokeAppDirectoryGrant(ctx, appID, grantID)
	}
	if err := m.builtinImmutable(id, "revoked"); err != nil {
		return err
	}
	record, ok, err := m.recordForPluginID(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	return m.revokeRecordGrant(ctx, record, grantID)
}

func (m *Manager) revokeAppDirectoryGrant(ctx context.Context,
	id, grantID string) error {
	record, ok, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	return m.revokeRecordGrant(ctx, record, grantID)
}

func (m *Manager) revokeRecordGrant(ctx context.Context,
	record domainplugin.InstallRecord, grantID string) error {
	subject := installedSubject(record)
	record.NormalizeGrants(string(subject))
	grant, live := m.authority.RevokeGrant(subject, grantID)
	stored, persisted := record.GrantByID(grantID)
	if !live && !persisted {
		return fmt.Errorf("%w: grant %s", ErrPermissionNotGranted, grantID)
	}
	if persisted {
		record.RemoveGrantByID(grantID)
		if err := m.saveSubjectRecord(ctx, record); err != nil {
			return err
		}
	}
	if !live {
		grant = stored
	}
	m.audit.Record(domainplugin.AuditEvent{
		Time: m.now().UTC(), Event: domainplugin.AuditRevoke,
		PluginID: record.ID, Source: record.Source, Version: record.Version,
		Permission: grant.Permission, Scope: auditScopePointer(grant.Scope),
		Reason: "grant " + grantID,
	})
	if grant.Permission == domainplugin.PermissionMCPTools {
		m.notifyMCPToolsChanged()
	}
	return nil
}

// recordForSubject resolves the host-owned state record for one authority
// subject. Development and built-in subjects have no persisted record.
func (m *Manager) recordForSubject(ctx context.Context,
	subject AuthoritySubject) (domainplugin.InstallRecord, bool, error) {
	source, id, ok := splitAuthoritySubject(subject)
	if !ok {
		return domainplugin.InstallRecord{}, false, nil
	}
	switch source {
	case domainplugin.SourceAppDirectory:
		return m.appDirectoryRecord(ctx, id)
	case domainplugin.SourceDevelopment, domainplugin.SourceBuiltIn:
		return domainplugin.InstallRecord{}, false, nil
	}
	if m.store == nil {
		return domainplugin.InstallRecord{}, false, nil
	}
	record, found, err := m.store.Record(ctx, id)
	if err != nil || !found {
		return record, found, err
	}
	if record.Source != source {
		return domainplugin.InstallRecord{}, false, nil
	}
	return record, true, nil
}

// recordForPluginID resolves an installed record, then an app-directory record
// with the same id, matching the precedence of the permission-wide Revoke.
func (m *Manager) recordForPluginID(ctx context.Context,
	id string) (domainplugin.InstallRecord, bool, error) {
	if m.store != nil {
		record, ok, err := m.store.Record(ctx, id)
		if err != nil {
			return domainplugin.InstallRecord{}, false, err
		}
		if ok {
			return record, true, nil
		}
	}
	if _, found, err := m.appDirectoryEntry(ctx, id); err != nil {
		return domainplugin.InstallRecord{}, false, err
	} else if found {
		return m.appDirectoryRecord(ctx, id)
	}
	return domainplugin.InstallRecord{}, false, nil
}

func (m *Manager) saveSubjectRecord(ctx context.Context,
	record domainplugin.InstallRecord) error {
	if record.Source == domainplugin.SourceAppDirectory {
		return m.saveAppDirectoryRecord(ctx, record)
	}
	if m.store == nil {
		return nil
	}
	return m.store.SaveRecord(ctx, record)
}

func splitAuthoritySubject(subject AuthoritySubject) (domainplugin.Source, string, bool) {
	source, id, ok := strings.Cut(string(subject), "/")
	if !ok || id == "" {
		return "", "", false
	}
	return domainplugin.Source(source), id, true
}
