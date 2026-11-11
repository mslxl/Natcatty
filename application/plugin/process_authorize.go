package plugin

import (
	"context"
	"strings"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// ProcessAuthorizeSpec is one exact remote process descriptor. The program is
// an artifact digest-bound package asset, never a shell command line.
type ProcessAuthorizeSpec struct {
	Host      string
	Program   string
	Digest    string
	ArgPolicy string
	Arguments []string
}

// HostsProcessAuthorize is the pre-authorization method for one remote
// process descriptor. It validates the descriptor, asks the host-rendered
// consent surface, and adds a hosts.process grant. Execution itself is a
// separate capability and is not part of this call.
func (s *ServiceSession) HostsProcessAuthorize(ctx context.Context,
	spec ProcessAuthorizeSpec) (domainplugin.PermissionGrant, error) {
	scope := domainplugin.Scope{
		Kind:      domainplugin.ScopeProcess,
		Host:      strings.TrimSpace(spec.Host),
		Program:   strings.TrimSpace(spec.Program),
		Digest:    strings.TrimSpace(spec.Digest),
		ArgPolicy: strings.TrimSpace(spec.ArgPolicy),
		Arguments: append([]string(nil), spec.Arguments...),
	}
	return s.authorizeGrant(ctx, ServiceHostsProcess, "authorize",
		domainplugin.PermissionHostsProcess, scope, domainplugin.GrantOriginConsent,
		domainplugin.ConsentRiskRemoteCommand, "hosts.process.authorize")
}
