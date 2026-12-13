package plugin

import (
	"context"
	"strings"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// ProcessAuthorizeSpec is one exact remote process descriptor. Program names
// either a package asset (with Digest) or an absolute executable the Host
// already owns (with an empty Digest). The descriptor is the exact program plus
// the exact argument vector; there is no shell command line.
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
//
// A declared program (empty Digest with an absolute Program path) is bound to
// its exact argument vector. There is no blanket any-argument grant: a launch
// with a different argument list does not match this consent.
func (s *ServiceSession) HostsProcessAuthorize(ctx context.Context,
	spec ProcessAuthorizeSpec) (domainplugin.PermissionGrant, error) {
	host := strings.TrimSpace(spec.Host)
	program := strings.TrimSpace(spec.Program)
	digest := strings.TrimSpace(spec.Digest)
	argPolicy := strings.TrimSpace(spec.ArgPolicy)
	declared := digest == ""
	if declared {
		// A declared program the Host already owns has no package digest. The
		// exact absolute path is the consented resource; the fixed label keeps
		// the scope well-formed and matches the launch descriptor.
		if argPolicy != "" && argPolicy != domainplugin.ArgPolicyExact {
			return domainplugin.PermissionGrant{}, s.processFailure("authorize",
				processAuthorizeScope(host, program),
				workspaceInvalid("a declared program is authorized with its exact argument vector"))
		}
		if err := validDeclaredProgram(program); err != nil {
			return domainplugin.PermissionGrant{}, s.processFailure("authorize",
				processAuthorizeScope(host, program), err)
		}
		digest = DeclaredProgramDigest
		argPolicy = domainplugin.ArgPolicyExact
	} else {
		// A digest-bound package asset is also consented for an exact argument
		// vector. An any-argument grant would let a later launch run a different
		// argument list under the digest the user approved.
		if argPolicy != "" && argPolicy != domainplugin.ArgPolicyExact {
			return domainplugin.PermissionGrant{}, s.processFailure("authorize",
				processAuthorizeScope(host, program),
				workspaceInvalid("a digest-bound asset is authorized with its exact argument vector"))
		}
		if err := validProcessAsset(program); err != nil {
			return domainplugin.PermissionGrant{}, s.processFailure("authorize",
				processAuthorizeScope(host, program), err)
		}
		if normalized, ok := domainplugin.NormalizeArtifactDigest(digest); ok {
			digest = normalized
		} else {
			return domainplugin.PermissionGrant{}, s.processFailure("authorize",
				processAuthorizeScope(host, program),
				workspaceInvalid("artifact digest must be a SHA-256 hex digest"))
		}
	}
	if argPolicy == "" {
		argPolicy = domainplugin.ArgPolicyExact
	}
	scope := domainplugin.Scope{
		Kind:      domainplugin.ScopeProcess,
		Host:      host,
		Program:   program,
		Digest:    digest,
		ArgPolicy: argPolicy,
		Arguments: append([]string(nil), spec.Arguments...),
	}
	if err := s.validateProcessArguments(spec.Arguments); err != nil {
		return domainplugin.PermissionGrant{}, s.processFailure("authorize", scope, err)
	}
	details := []domainplugin.ConsentDetail{{Name: "program", Value: program}}
	if len(spec.Arguments) > 0 {
		details = append(details, domainplugin.ConsentDetail{
			Name: "arguments", Value: strings.Join(spec.Arguments, " "),
		})
	}
	return s.authorizeGrant(ctx, ServiceHostsProcess, "authorize",
		domainplugin.PermissionHostsProcess, scope, domainplugin.GrantOriginConsent,
		domainplugin.ConsentRiskRemoteCommand, "hosts.process.authorize", details...)
}

// processAuthorizeScope is the best-effort audit descriptor for a request
// that is rejected before it is well formed.
func processAuthorizeScope(host, program string) domainplugin.Scope {
	return domainplugin.Scope{
		Kind:    domainplugin.ScopeProcess,
		Host:    host,
		Program: program,
	}
}
