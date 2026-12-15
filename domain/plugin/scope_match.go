package plugin

import (
	"path/filepath"
	"runtime"
	"strings"
)

// Covers reports whether a grant with scope s authorizes the exact resource
// descriptor required. Grants are matched by resource family:
//
//   - a Host grant names one Host;
//   - a local file or directory grant covers the exact path or, when it is a
//     directory grant (Exact is false), every path below it;
//   - a remote file grant is a directory/file grant bound to one exact Host; a
//     legacy Host grant still covers every remote path on that Host;
//   - a network grant names an exact endpoint and may list several ports, an
//     optional via-Host, and an optional ALPN set;
//   - a process grant names an exact Host, program, artifact digest, and
//     argument policy.
//
// Empty optional fields on an existing grant mean "not constrained by this
// grant" so install records written before the field existed keep working.
// No wildcard, CIDR, port range, or Host group is ever matched.
func (s Scope) Covers(required Scope) bool {
	if s.Kind != required.Kind {
		// Migration compatibility: before remote file scopes existed, a
		// files.remote grant was a plain Host grant. It still covers every path
		// on that one Host and nothing else.
		if required.Kind == ScopeRemoteFiles && s.Kind == ScopeHost {
			return s.Host != "" && s.Host == required.Host
		}
		return false
	}
	switch s.Kind {
	case ScopeNone:
		return required.IsZero()
	case ScopeHost:
		return s.Host != "" && s.Host == required.Host
	case ScopeSession, ScopeVault:
		return s.Equal(required)
	case ScopeFiles, ScopeRemoteFiles:
		if s.Kind == ScopeRemoteFiles && (s.Host == "" || s.Host != required.Host) {
			return false
		}
		if !fileAccessCovers(s.Access, required.Access) {
			return false
		}
		return filePathCovers(s.Path, s.Exact, required.Path)
	case ScopeNetwork:
		return s.networkCovers(required)
	case ScopeProcess:
		return s.processCovers(required)
	case ScopeEvents:
		return s.Event != "" && s.Event == required.Event
	case ScopeSettings:
		return s.Key != "" && s.Key == required.Key
	case ScopeProvider:
		return s.Provider != "" && s.Provider == required.Provider &&
			providerAccessCovers(s.Access, required.Access)
	case ScopeServices:
		return serviceScopeCovers(s, required)
	default:
		return s.Equal(required)
	}
}

// fileAccessCovers reports whether a granted access class covers a required
// one. An empty granted access is a legacy permission-class grant and covers
// both classes; an empty required access is unconstrained.
func fileAccessCovers(granted, required string) bool {
	if granted == "" || required == "" || granted == required {
		return true
	}
	return granted == FileAccessReadWrite &&
		(required == FileAccessRead || required == FileAccessWrite)
}

// filePathCovers matches a granted path against a required path. A directory
// grant covers its subtree; an Exact grant names one file. Relative paths are
// never matched: both sides are canonical and absolute by validation.
func filePathCovers(granted string, grantedExact bool, required string) bool {
	if granted == "" || required == "" {
		return false
	}
	grantedPath := cleanScopePath(granted)
	requiredPath := cleanScopePath(required)
	if grantedPath == requiredPath {
		return true
	}
	if grantedExact {
		return false
	}
	prefix := grantedPath
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(requiredPath, prefix)
}

// cleanScopePath cleans a path using only the host platform's separator
// semantics. Backslashes are separators only on Windows; on Unix they are
// ordinary filename characters, so /tmp/a/b must never cover /tmp/a\b.
func cleanScopePath(value string) string {
	if runtime.GOOS == "windows" {
		value = strings.ReplaceAll(value, "\\", "/")
		value = filepath.FromSlash(value)
	}
	return filepath.Clean(value)
}

func (s Scope) networkCovers(required Scope) bool {
	if s.Host == "" || s.Host != required.Host {
		return false
	}
	if s.Protocol != required.Protocol || s.TLS != required.TLS {
		return false
	}
	// The server name is exact. An empty name means the endpoint Host, which
	// keeps grants written before SNI was a grant field compatible while still
	// refusing a request that names a different certificate.
	if !strings.EqualFold(effectiveNetworkServerName(s.Host, s.ServerName),
		effectiveNetworkServerName(required.Host, required.ServerName)) {
		return false
	}
	if len(required.Ports) != 1 {
		return false
	}
	if !containsPort(s.Ports, required.Ports[0]) {
		return false
	}
	// Via-Host is exact: an empty granted via-Host authorizes only a direct
	// request, and a named via-Host only authorizes that exact route. A direct
	// grant can never be silently reused through an arbitrary Host.
	if s.ViaHost != required.ViaHost {
		return false
	}
	// ALPN is exact at the empty boundary: a grant with no ALPN covers only a
	// request that offers none, and a request with no ALPN is covered only by
	// an unconstrained grant. A constrained grant covers only an offered set
	// whose protocols it already names.
	if len(s.ALPN) == 0 || len(required.ALPN) == 0 {
		return len(s.ALPN) == 0 && len(required.ALPN) == 0
	}
	for _, protocol := range required.ALPN {
		if !containsString(s.ALPN, protocol) {
			return false
		}
	}
	return true
}

// effectiveNetworkServerName is the certificate name a network scope implies.
// An omitted server name is the endpoint Host, the pre-SNI behavior.
func effectiveNetworkServerName(host, serverName string) string {
	if serverName != "" {
		return serverName
	}
	return host
}

func (s Scope) processCovers(required Scope) bool {
	if s.Host == "" || s.Host != required.Host {
		return false
	}
	if s.Program == "" || s.Program != required.Program {
		return false
	}
	if s.Digest == "" || s.Digest != required.Digest {
		return false
	}
	switch s.ArgPolicy {
	case ArgPolicyAny:
		return true
	case ArgPolicyExact:
		return equalStrings(s.Arguments, required.Arguments)
	case ArgPolicyPrefix:
		if len(s.Arguments) > len(required.Arguments) {
			return false
		}
		return equalStrings(s.Arguments, required.Arguments[:len(s.Arguments)])
	default:
		return false
	}
}

func providerAccessCovers(granted, required string) bool {
	if granted == "" || required == "" || granted == required {
		return true
	}
	switch granted {
	case AccessReadWrite:
		return required == AccessReadOnly
	case AccessFull:
		return required == AccessReadOnly || required == AccessReadWrite
	default:
		return false
	}
}

func serviceScopeCovers(granted, required Scope) bool {
	if granted.Service == "" {
		return false
	}
	if granted.IsServicePrefix() {
		if !strings.HasPrefix(required.Service, granted.Service) {
			return false
		}
	} else if granted.Service != required.Service {
		return false
	}
	if required.Provider != "" && (granted.Provider == "" || granted.Provider != required.Provider) {
		return false
	}
	if !serviceAccessCovers(granted.Access, required.Access) {
		return false
	}
	if required.Version != "" && granted.Version != "" {
		if version, ok := ParseSemver(required.Version); ok {
			if !RangeContains(granted.Version, version) {
				return false
			}
		} else if !rangeCovers(granted.Version, required.Version) {
			return false
		}
	}
	return true
}

// serviceAccessCovers reports whether a granted service access class covers a
// required one. A write grant may invoke read methods; a read grant never
// invokes a write method.
func serviceAccessCovers(granted, required string) bool {
	if granted == required {
		return true
	}
	return granted == ServiceAccessWrite && required == ServiceAccessRead
}

func containsPort(ports []int, port int) bool {
	for _, candidate := range ports {
		if candidate == port {
			return true
		}
	}
	return false
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
