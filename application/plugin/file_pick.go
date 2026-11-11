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
	access, risk, ok := localFilePickAccess(permission)
	if !ok {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "pick", permission,
			domainplugin.Scope{}, workspaceInvalid("permission %q does not pick a local file", permission))
	}
	picked, err := s.pickResource(ctx, ServiceFiles, "pick", domainplugin.PickRequest{
		Permission: permission, Kind: domainplugin.ScopeFiles, Access: access, Reason: "files.pick",
	})
	if err != nil {
		return domainplugin.PermissionGrant{}, err
	}
	if picked.Path == "" {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "pick", permission,
			domainplugin.Scope{}, workspaceDenied("the picker returned no path"))
	}
	picked.Path = filepath.Clean(picked.Path)
	scope, err := scopeFromPick(domainplugin.ScopeFiles, picked, access)
	if err != nil {
		return domainplugin.PermissionGrant{}, s.recordFailure(ServiceFiles, "pick", permission,
			domainplugin.Scope{}, workspaceInvalid("%v", err))
	}
	// A file picker may return an existing file without saying it is exact;
	// stat keeps the descriptor truthful without widening the grant.
	if !scope.Exact {
		if info, statErr := os.Stat(scope.Path); statErr == nil && !info.IsDir() {
			scope.Exact = true
		}
	}
	return s.authorizeGrant(ctx, ServiceFiles, "pick", permission, scope,
		domainplugin.GrantOriginPicker, risk, "files.pick")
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
