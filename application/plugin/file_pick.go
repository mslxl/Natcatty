package plugin

import (
	"context"
	"os"
	"path/filepath"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// FilesPick asks the host to pick one local file or directory and adds a grant
// for exactly that resource. An existing covering grant is returned unchanged;
// a new grant never replaces another grant.
func (s *ServiceSession) FilesPick(ctx context.Context,
	permission domainplugin.Permission) (domainplugin.PermissionGrant, error) {
	_, grant, err := s.FilesPickFile(ctx, permission)
	return grant, err
}

// FilesPickFile is FilesPick plus the canonical path the picker chose. A read
// pick grants that exact file. A write pick grants the file's parent directory
// instead: a write handle may create temporary siblings, so the host policy
// requires a directory grant covering them, while the guest still receives the
// chosen file path. The two values differ only for a write pick.
func (s *ServiceSession) FilesPickFile(ctx context.Context,
	permission domainplugin.Permission) (string, domainplugin.PermissionGrant, error) {
	access, risk, ok := localFilePickAccess(permission)
	if !ok {
		return "", domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "pick", permission,
			domainplugin.Scope{}, workspaceInvalid("permission %q does not pick a local file", permission))
	}
	picked, err := s.pickResource(ctx, ServiceFiles, "pick", domainplugin.PickRequest{
		Permission: permission, Kind: domainplugin.ScopeFiles, Access: access, Reason: "files.pick",
	})
	if err != nil {
		return "", domainplugin.PermissionGrant{}, err
	}
	if picked.Path == "" {
		return "", domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "pick", permission,
			domainplugin.Scope{}, workspaceDenied("the picker returned no path"))
	}
	picked.Path = filepath.Clean(picked.Path)
	scope, err := scopeFromPick(domainplugin.ScopeFiles, picked, access)
	if err != nil {
		return "", domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "pick", permission,
			domainplugin.Scope{}, workspaceInvalid("%v", err))
	}
	// A file picker may return an existing file without saying it is exact;
	// stat keeps the descriptor truthful without widening the grant.
	if !scope.Exact {
		if info, statErr := os.Stat(scope.Path); statErr == nil && !info.IsDir() {
			scope.Exact = true
		}
	}
	grantScope := scope
	if permission == domainplugin.PermissionFilesWrite {
		// The picker chose a save destination. Grant its parent namespace,
		// which is what a write handle actually needs; an exact file grant
		// could never authorize the temporary siblings the write creates.
		if info, statErr := os.Stat(scope.Path); statErr != nil || !info.IsDir() {
			grantScope = domainplugin.Scope{
				Kind:   domainplugin.ScopeFiles,
				Path:   filepath.Dir(scope.Path),
				Access: domainplugin.FileAccessWrite,
			}
		}
	}
	grant, err := s.authorizeGrant(ctx, ServiceFiles, "pick", permission, grantScope,
		domainplugin.GrantOriginPicker, risk, "files.pick")
	if err != nil {
		return "", domainplugin.PermissionGrant{}, err
	}
	if permission == domainplugin.PermissionFilesWrite {
		s.addReadBackGrant(grantScope, grant.Persistence)
	}
	return picked.Path, grant, nil
}

// addReadBackGrant records the read half of a save pick. Choosing a
// destination in the picker is one explicit user action; a native engine that
// writes the file (SQLite VACUUM INTO) also opens, stats, and locks its
// journal siblings through the files service, so the same action must
// authorize reading the namespace the write grant covers. A write grant alone
// can never satisfy that read. The companion grant mirrors the write scope:
// the same directory, with read access, and the same persistence and audit as
// any other grant.
func (s *ServiceSession) addReadBackGrant(writable domainplugin.Scope,
	persistence domainplugin.GrantPersistence) {
	if s == nil || s.host == nil || s.host.authority == nil || writable.Path == "" {
		return
	}
	scope := domainplugin.Scope{
		Kind: writable.Kind, Path: writable.Path,
		Access: domainplugin.FileAccessRead, Exact: writable.Exact,
	}
	if _, err := s.host.authority.Match(s.subject, domainplugin.PermissionFilesRead, scope); err == nil {
		return
	}
	grant := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesRead, Scope: scope,
		Persistence: persistence, Origin: domainplugin.GrantOriginPicker,
		Instance: string(s.subject), GrantedAt: s.host.now().UTC(),
	}
	stored := s.host.authority.AddGrant(s.subject, grant)
	if stored.Persistence == domainplugin.GrantPersistencePersistent && s.host.grantStore != nil {
		if err := s.host.grantStore.SaveGrant(context.Background(), s.subject, stored); err != nil {
			_, _ = s.host.authority.RevokeGrant(s.subject, stored.ID)
			return
		}
	}
	s.auditGrant(domainplugin.PermissionFilesRead, scope, stored, "authorize:files.pick.read-back")
}

// FilesAuthorize asks the host to grant one already-known local path without
// showing a picker. It is the generic consent path for an in-place save: the
// user approves writing the file the editor already has open. A write request
// is widened to the file's parent directory, exactly like a save pick, because
// a write handle may create siblings; the same namespace receives a companion
// read grant so a later stat or read-back is authorized.
func (s *ServiceSession) FilesAuthorize(ctx context.Context,
	permission domainplugin.Permission, path, access string) (domainplugin.PermissionGrant, error) {
	if path == "" || path != filepath.Clean(path) || !filepath.IsAbs(path) {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, domainplugin.Scope{}, workspaceInvalid("the path must be absolute and clean"))
	}
	var scope domainplugin.Scope
	var risk domainplugin.ConsentRisk
	switch permission {
	case domainplugin.PermissionFilesRead:
		if access != "" && access != domainplugin.FileAccessRead {
			return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
				permission, domainplugin.Scope{}, workspaceInvalid("a read grant needs read access"))
		}
		scope = domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: path,
			Access: domainplugin.FileAccessRead, Exact: true}
		risk = domainplugin.ConsentRiskRead
	case domainplugin.PermissionFilesWrite:
		if access != "" && access != domainplugin.FileAccessWrite {
			return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
				permission, domainplugin.Scope{}, workspaceInvalid("a write grant needs write access"))
		}
		scope = domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: path,
			Access: domainplugin.FileAccessWrite, Exact: true}
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() {
			scope = domainplugin.Scope{Kind: domainplugin.ScopeFiles,
				Path: filepath.Dir(path), Access: domainplugin.FileAccessWrite}
		}
		risk = domainplugin.ConsentRiskDirectoryWrite
	default:
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, domainplugin.Scope{},
			workspaceInvalid("permission %q does not authorize a local file", permission))
	}
	if err := scope.Validate(); err != nil {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, scope, workspaceInvalid("%v", err))
	}
	grant, err := s.authorizeGrant(ctx, ServiceFiles, "authorize", permission, scope,
		domainplugin.GrantOriginConsent, risk, "files.authorize")
	if err != nil {
		return domainplugin.PermissionGrant{}, err
	}
	if permission == domainplugin.PermissionFilesWrite {
		s.addReadBackGrant(scope, grant.Persistence)
	}
	return grant, nil
}

// FilesRemotePick asks the host to pick one remote file or directory on one
// exact Host and adds a grant for that resource. When host is non-empty the
// picker is narrowed to it.
func (s *ServiceSession) FilesRemotePick(ctx context.Context,
	permission domainplugin.Permission, host string) (domainplugin.PermissionGrant, error) {
	access, risk, ok := remoteFilePickAccess(permission)
	if !ok {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "remote_pick", permission,
			domainplugin.Scope{}, workspaceInvalid("permission %q does not pick a remote file", permission))
	}
	picked, err := s.pickResource(ctx, ServiceFiles, "remote_pick", domainplugin.PickRequest{
		Permission: permission, Kind: domainplugin.ScopeRemoteFiles, Host: host,
		Access: access, Reason: "files.remote_pick",
	})
	if err != nil {
		return domainplugin.PermissionGrant{}, err
	}
	if picked.Host == "" || picked.Path == "" {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "remote_pick", permission,
			domainplugin.Scope{}, workspaceDenied("the picker returned no Host or path"))
	}
	picked.Path = canonicalRemotePath(picked.Path)
	scope, err := scopeFromPick(domainplugin.ScopeRemoteFiles, picked, access)
	if err != nil {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "remote_pick", permission,
			domainplugin.Scope{}, workspaceInvalid("%v", err))
	}
	return s.authorizeGrant(ctx, ServiceFiles, "remote_pick", permission, scope,
		domainplugin.GrantOriginPicker, risk, "files.remote_pick")
}

func localFilePickAccess(permission domainplugin.Permission) (string, domainplugin.ConsentRisk, bool) {
	switch permission {
	case domainplugin.PermissionFilesRead:
		return domainplugin.FileAccessRead, domainplugin.ConsentRiskRead, true
	case domainplugin.PermissionFilesWrite:
		return domainplugin.FileAccessWrite, domainplugin.ConsentRiskDirectoryWrite, true
	default:
		return "", "", false
	}
}

func remoteFilePickAccess(permission domainplugin.Permission) (string, domainplugin.ConsentRisk, bool) {
	switch permission {
	case domainplugin.PermissionFilesRemoteRead:
		return domainplugin.FileAccessRead, domainplugin.ConsentRiskRemoteRead, true
	case domainplugin.PermissionFilesRemoteWrite:
		return domainplugin.FileAccessWrite, domainplugin.ConsentRiskRemoteWrite, true
	default:
		return "", "", false
	}
}
