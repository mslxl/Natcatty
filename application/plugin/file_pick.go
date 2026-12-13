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
	writeCovered := false
	if permission == domainplugin.PermissionFilesWrite && s.host != nil && s.host.authority != nil {
		if _, matchErr := s.host.authority.Match(s.subject,
			domainplugin.PermissionFilesWrite, grantScope); matchErr == nil {
			writeCovered = true
		}
	}
	grant, err := s.authorizeGrant(ctx, ServiceFiles, "pick", permission, grantScope,
		domainplugin.GrantOriginPicker, risk, "files.pick")
	if err != nil {
		return "", domainplugin.PermissionGrant{}, err
	}
	if permission == domainplugin.PermissionFilesWrite {
		// The read companion names the chosen file. A save destination often
		// does not exist yet, so a directory is the only case that is not an
		// exact file; the write grant's widened directory is never mirrored.
		exact := true
		if info, statErr := os.Stat(scope.Path); statErr == nil && info.IsDir() {
			exact = false
		}
		read := readBackScope(scope.Path, exact)
		if err := s.addReadBackGrant(ctx, ServiceFiles, "pick", read, writeCovered,
			domainplugin.GrantOriginPicker, grant.Persistence,
			"files.pick.read-back"); err != nil {
			return "", domainplugin.PermissionGrant{}, err
		}
	}
	return picked.Path, grant, nil
}

// readBackScope is the read companion of one write-consented resource. It is
// the very path the user chose, never the parent directory a write grant is
// widened to, so a save does not open a broader namespace for reading than the
// consent named.
func readBackScope(chosen string, exact bool) domainplugin.Scope {
	return domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: chosen,
		Access: domainplugin.FileAccessRead, Exact: exact,
	}
}

// addReadBackGrant records the read half of a write consent. A write handle on
// a file also opens and reads it, so the same user action must authorize
// reading what the write touches; a write grant alone can never satisfy a read.
// The caller decides the read scope and the write consent prompt discloses it.
// When a covering write grant already existed no prompt described the read, so
// the read goes through its own consent instead of being added silently.
func (s *ServiceSession) addReadBackGrant(ctx context.Context,
	service, method string, read domainplugin.Scope, writeWasCovered bool,
	origin domainplugin.GrantOrigin, persistence domainplugin.GrantPersistence,
	reason string) error {
	if s == nil || s.host == nil || s.host.authority == nil || read.Path == "" {
		return nil
	}
	if _, err := s.host.authority.Match(s.subject,
		domainplugin.PermissionFilesRead, read); err == nil {
		return nil
	}
	detail := domainplugin.ConsentDetail{Name: "Read access", Value: read.Path}
	if writeWasCovered {
		// The user never saw this read on a prompt, so ask for it explicitly.
		_, err := s.authorizeGrant(ctx, service, method,
			domainplugin.PermissionFilesRead, read, origin,
			domainplugin.ConsentRiskRead, reason, detail)
		return err
	}
	grant := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesRead, Scope: read,
		Persistence: persistence, Origin: origin,
		Instance: string(s.subject), GrantedAt: s.host.now().UTC(),
	}
	stored := s.host.authority.AddGrant(s.subject, grant)
	if stored.Persistence == domainplugin.GrantPersistencePersistent && s.host.grantStore != nil {
		if err := s.host.grantStore.SaveGrant(context.Background(), s.subject, stored); err != nil {
			_, _ = s.host.authority.RevokeGrant(s.subject, stored.ID)
			return s.recordFailure(service, method, domainplugin.PermissionFilesRead, read,
				&workspaceFailure{Code: ServiceCodeFault,
					Problem: "the persistent grant could not be saved", Cause: err})
		}
	}
	s.auditGrant(domainplugin.PermissionFilesRead, read, stored, reason)
	return nil
}

// FilesAuthorize asks the host to grant one already-known local path without
// showing a picker, with an exact read companion. It is the generic consent
// path for an in-place save: the user approves writing the file the editor
// already has open.
func (s *ServiceSession) FilesAuthorize(ctx context.Context,
	permission domainplugin.Permission, path, access string) (domainplugin.PermissionGrant, error) {
	return s.FilesAuthorizeReadBack(ctx, permission, path, access, "exact")
}

// FilesAuthorizeReadBack is FilesAuthorize with the guest declaring how much
// read access the write needs afterwards. "exact" (the default) names the
// chosen file; "parent" names the containing directory, which an in-place
// writer needs when it creates auxiliary files beside a new destination. Both
// are disclosed on the write consent prompt and both stay inside the namespace
// the write grant covers; the host never widens silently.
func (s *ServiceSession) FilesAuthorizeReadBack(ctx context.Context,
	permission domainplugin.Permission, path, access, readBack string) (domainplugin.PermissionGrant, error) {
	if path == "" || path != filepath.Clean(path) || !filepath.IsAbs(path) {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, domainplugin.Scope{}, workspaceInvalid("the path must be absolute and clean"))
	}
	if readBack == "" {
		readBack = "exact"
	}
	if readBack != "exact" && readBack != "parent" {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, domainplugin.Scope{},
			workspaceInvalid("the read-back must be exact or the parent directory"))
	}
	if readBack != "exact" && permission != domainplugin.PermissionFilesWrite {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, domainplugin.Scope{},
			workspaceInvalid("a read-back scope applies only to a write authorization"))
	}
	var writeScope domainplugin.Scope
	readCompanion := domainplugin.Scope{}
	var risk domainplugin.ConsentRisk
	switch permission {
	case domainplugin.PermissionFilesRead:
		if access != "" && access != domainplugin.FileAccessRead {
			return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
				permission, domainplugin.Scope{}, workspaceInvalid("a read grant needs read access"))
		}
		writeScope = domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: path,
			Access: domainplugin.FileAccessRead, Exact: true}
		risk = domainplugin.ConsentRiskRead
	case domainplugin.PermissionFilesWrite:
		if access != "" && access != domainplugin.FileAccessWrite {
			return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
				permission, domainplugin.Scope{}, workspaceInvalid("a write grant needs write access"))
		}
		writeScope = domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: path,
			Access: domainplugin.FileAccessWrite, Exact: true}
		if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() {
			writeScope = domainplugin.Scope{Kind: domainplugin.ScopeFiles,
				Path: filepath.Dir(path), Access: domainplugin.FileAccessWrite}
			switch readBack {
			case "parent":
				// An in-place writer that creates companions beside a new
				// destination needs the containing directory. The write grant
				// already covers that namespace, and the consent prompt names
				// it.
				readCompanion = readBackScope(filepath.Dir(path), false)
			default:
				// A file keeps an exact read companion; the widened write
				// directory is never mirrored for reading.
				readCompanion = readBackScope(path, true)
			}
		} else {
			// A chosen directory is one resource; its read companion keeps the
			// same directory scope rather than naming every child.
			readCompanion = readBackScope(path, false)
		}
		risk = domainplugin.ConsentRiskDirectoryWrite
	default:
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, domainplugin.Scope{},
			workspaceInvalid("permission %q does not authorize a local file", permission))
	}
	if err := writeScope.Validate(); err != nil {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "authorize",
			permission, writeScope, workspaceInvalid("%v", err))
	}
	var details []domainplugin.ConsentDetail
	writeCovered := false
	if permission == domainplugin.PermissionFilesWrite {
		details = append(details,
			domainplugin.ConsentDetail{Name: "Read access", Value: readCompanion.Path})
		if s.host != nil && s.host.authority != nil {
			if _, matchErr := s.host.authority.Match(s.subject,
				domainplugin.PermissionFilesWrite, writeScope); matchErr == nil {
				writeCovered = true
			}
		}
	}
	grant, err := s.authorizeGrant(ctx, ServiceFiles, "authorize", permission, writeScope,
		domainplugin.GrantOriginConsent, risk, "files.authorize", details...)
	if err != nil {
		return domainplugin.PermissionGrant{}, err
	}
	if permission == domainplugin.PermissionFilesWrite {
		if err := s.addReadBackGrant(ctx, ServiceFiles, "authorize", readCompanion, writeCovered,
			domainplugin.GrantOriginConsent, grant.Persistence,
			"files.authorize.read-back"); err != nil {
			return domainplugin.PermissionGrant{}, err
		}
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
