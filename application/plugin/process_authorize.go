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
	digest := strings.TrimSpace(spec.Digest)
	program := strings.TrimSpace(spec.Program)
	argPolicy := strings.TrimSpace(spec.ArgPolicy)
	if digest == "" && strings.HasPrefix(program, "/") && argPolicy == "" {
		// A declared program the Host already owns has no package digest. The
		// exact absolute path is the consented resource; the fixed label keeps
		// the scope well-formed and matches the launch descriptor.
		digest = DeclaredProgramDigest
		argPolicy = domainplugin.ArgPolicyAny
	}
	scope := domainplugin.Scope{
		Kind:      domainplugin.ScopeProcess,
		Host:      strings.TrimSpace(spec.Host),
		Program:   program,
		Digest:    digest,
		ArgPolicy: argPolicy,
		Arguments: append([]string(nil), spec.Arguments...),
	}
	// Canonicalize a well-formed SHA-256 digest so a later launch, whose digest
	// is always canonical, matches this grant. A descriptor that is not a
	// well-formed digest is kept verbatim: authorization records what the user
	// sees, and the data path validates the digest before any bytes move.
	if digest, ok := domainplugin.NormalizeArtifactDigest(scope.Digest); ok {
		scope.Digest = digest
	}
	return s.authorizeGrant(ctx, ServiceHostsProcess, "authorize",
		domainplugin.PermissionHostsProcess, scope, domainplugin.GrantOriginConsent,
		domainplugin.ConsentRiskRemoteCommand, "hosts.process.authorize")
}
