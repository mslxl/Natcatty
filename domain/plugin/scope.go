package plugin

import (
	"fmt"
	"regexp"
	"strings"
)

// ScopeKind names the resource dimension a permission grant is bound to.
type ScopeKind string

const (
	// ScopeNone is the unscoped grant used by contribution, UI, and clipboard
	// permissions.
	ScopeNone ScopeKind = ""
	// ScopeHost binds a grant to one opaque Host ID.
	ScopeHost ScopeKind = "host"
	// ScopeSession binds a grant to one opaque Session ID. sessions.read may
	// also grant Host-wide access by naming only a Host; the System panel
	// snapshot service uses that form. Every other session permission still
	// requires a Session ID.
	ScopeSession ScopeKind = "session"
	// ScopeVault binds a grant to a field ID within one Host.
	ScopeVault ScopeKind = "vault"
	// ScopeFiles binds a grant to one canonical local file or directory. A
	// directory grant implies that directory's subtree; an Exact grant names
	// one file and nothing else.
	ScopeFiles ScopeKind = "files"
	// ScopeRemoteFiles binds a grant to one exact Host and one canonical remote
	// file or directory on that Host. A relative path is never valid.
	ScopeRemoteFiles ScopeKind = "remote-files"
	// ScopeNetwork binds a grant to one exact endpoint.
	ScopeNetwork ScopeKind = "network"
	// ScopeProcess binds a grant to one Host, one program artifact digest, and
	// an argument policy. It never names a shell command line.
	ScopeProcess ScopeKind = "process"
	// ScopeEvents binds a grant to one event type name.
	ScopeEvents ScopeKind = "events"
	// ScopeSettings binds a read grant to one settings key.
	ScopeSettings ScopeKind = "settings"
	// ScopeProvider binds a provider grant to one plugin ID and access mode.
	ScopeProvider ScopeKind = "provider"
	// ScopeServices binds a service grant to a service, provider, version
	// range, and access class.
	ScopeServices ScopeKind = "services"
)

// Access modes for data providers. The user chooses the mode; a plugin cannot
// raise it.
const (
	AccessReadOnly  = "read-only"
	AccessReadWrite = "read-write"
	AccessFull      = "full"
)

// Service access classes.
const (
	ServiceAccessRead  = "read"
	ServiceAccessWrite = "write"
)

// Network transport protocols a scoped grant may name.
const (
	NetworkProtocolTCP      = "tcp"
	NetworkProtocolTLS      = "tls"
	NetworkProtocolStartTLS = "starttls"
)

// File access classes a local or remote file grant may name. An empty Access
// on a legacy grant means the permission's own read/write class applies.
const (
	FileAccessRead      = "read"
	FileAccessWrite     = "write"
	FileAccessReadWrite = "read-write"
)

// Process argument policies. Exact requires every argument to equal the
// granted list, Prefix requires the granted list to be a prefix, and Any
// accepts any arguments for the exact program digest.
const (
	ArgPolicyExact  = "exact"
	ArgPolicyPrefix = "prefix"
	ArgPolicyAny    = "any"
)

// TLS policies a network grant may name.
const (
	TLSPolicyVerify = "verify"
	TLSPolicySystem = "system"
	TLSPolicyNone   = "none"
)

// Scope is a structured, wildcard-free resource binding. It is a value type so
// grants can be compared and stored without shared mutable state.
type Scope struct {
	Kind     ScopeKind `toml:"-" json:"kind"`
	Host     string    `toml:"host" json:"host,omitempty"`
	Session  string    `toml:"session" json:"session,omitempty"`
	Field    string    `toml:"field" json:"field,omitempty"`
	Event    string    `toml:"event" json:"event,omitempty"`
	Path     string    `toml:"path" json:"path,omitempty"`
	Key      string    `toml:"key" json:"key,omitempty"`
	Provider string    `toml:"provider" json:"provider,omitempty"`
	Access   string    `toml:"access" json:"access,omitempty"`
	Ports    []int     `toml:"ports" json:"ports,omitempty"`
	Protocol string    `toml:"protocol" json:"protocol,omitempty"`
	TLS      string    `toml:"tls" json:"tls,omitempty"`
	// ServerName is the exact TLS server name (SNI and certificate name) a
	// network grant names. Empty means the endpoint Host, so grants written
	// before this field existed keep their original meaning.
	ServerName string   `toml:"server_name" json:"server_name,omitempty"`
	ViaHost    string   `toml:"via_host" json:"via_host,omitempty"`
	ALPN       []string `toml:"alpn" json:"alpn,omitempty"`
	Exact      bool     `toml:"exact" json:"exact,omitempty"`
	Program    string   `toml:"program" json:"program,omitempty"`
	Digest     string   `toml:"digest" json:"digest,omitempty"`
	ArgPolicy  string   `toml:"arg_policy" json:"arg_policy,omitempty"`
	Arguments  []string `toml:"arguments" json:"arguments,omitempty"`
	Service    string   `toml:"service" json:"service,omitempty"`
	Version    string   `toml:"version" json:"version,omitempty"`
}

// IsZero reports whether the scope is the unscoped zero value.
func (s Scope) IsZero() bool {
	return s.Kind == ScopeNone && s.Host == "" && s.Session == "" && s.Field == "" &&
		s.Event == "" && s.Path == "" && s.Key == "" && s.Provider == "" &&
		s.Access == "" && len(s.Ports) == 0 && s.Protocol == "" && s.TLS == "" &&
		s.ServerName == "" && s.ViaHost == "" && len(s.ALPN) == 0 && !s.Exact &&
		s.Program == "" && s.Digest == "" && s.ArgPolicy == "" && len(s.Arguments) == 0 &&
		s.Service == "" && s.Version == ""
}

// IsServicePrefix reports whether a services scope names the provider's own
// namespace prefix ("plugin.<plugin-id>.") rather than one exact service. The
// trailing dot is the prefix marker; an exact service name never ends in one.
func (s Scope) IsServicePrefix() bool {
	return s.Kind == ScopeServices && strings.HasSuffix(s.Service, ".")
}

// Equal reports whether two scopes bind the same resource.
func (s Scope) Equal(other Scope) bool {
	if s.Kind != other.Kind || s.Host != other.Host || s.Session != other.Session ||
		s.Field != other.Field || s.Event != other.Event || s.Path != other.Path ||
		s.Key != other.Key || s.Provider != other.Provider || s.Access != other.Access ||
		s.Protocol != other.Protocol || s.TLS != other.TLS ||
		s.ServerName != other.ServerName || s.ViaHost != other.ViaHost ||
		s.Exact != other.Exact || s.Program != other.Program || s.Digest != other.Digest ||
		s.ArgPolicy != other.ArgPolicy || s.Service != other.Service ||
		s.Version != other.Version || len(s.Ports) != len(other.Ports) ||
		len(s.ALPN) != len(other.ALPN) || len(s.Arguments) != len(other.Arguments) {
		return false
	}
	for i := range s.Ports {
		if s.Ports[i] != other.Ports[i] {
			return false
		}
	}
	for i := range s.ALPN {
		if s.ALPN[i] != other.ALPN[i] {
			return false
		}
	}
	for i := range s.Arguments {
		if s.Arguments[i] != other.Arguments[i] {
			return false
		}
	}
	return true
}

var (
	pathHasWildcard = regexp.MustCompile(`[*?\[\]{}]`)
	windowsAbsPath  = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// Validate checks a scope against its kind. It rejects wildcards, relative or
// escaping paths, empty resources, and unknown access classes.
func (s Scope) Validate() error {
	if s.Kind == ScopeNone {
		if !s.IsZero() {
			return fmt.Errorf("a permission without a resource scope declares no scope fields")
		}
		return nil
	}
	if err := s.validateKindFields(); err != nil {
		return err
	}
	if err := checkNoWildcard("host", s.Host); err != nil {
		return err
	}
	if err := checkNoWildcard("session", s.Session); err != nil {
		return err
	}
	if err := checkNoWildcard("field", s.Field); err != nil {
		return err
	}
	if err := checkNoWildcard("event", s.Event); err != nil {
		return err
	}
	if err := checkNoWildcard("key", s.Key); err != nil {
		return err
	}
	if err := checkNoWildcard("provider", s.Provider); err != nil {
		return err
	}
	if err := checkNoWildcard("service", s.Service); err != nil {
		return err
	}
	if err := checkNoWildcard("via_host", s.ViaHost); err != nil {
		return err
	}
	if err := validateNetworkServerName(s.ServerName); err != nil {
		return err
	}
	if err := checkNoWildcard("program", s.Program); err != nil {
		return err
	}
	if err := checkNoWildcard("digest", s.Digest); err != nil {
		return err
	}
	for _, protocol := range s.ALPN {
		if err := checkNoWildcard("alpn", protocol); err != nil {
			return err
		}
	}
	for _, argument := range s.Arguments {
		if strings.ContainsRune(argument, 0) {
			return fmt.Errorf("process argument contains a NUL byte")
		}
	}

	switch s.Kind {
	case ScopeHost:
		if strings.TrimSpace(s.Host) == "" {
			return fmt.Errorf("host scope requires a Host ID")
		}
	case ScopeSession:
		if strings.TrimSpace(s.Session) == "" && strings.TrimSpace(s.Host) == "" {
			return fmt.Errorf("session scope requires a Session ID or a Host ID")
		}
		if strings.TrimSpace(s.Session) != "" && strings.TrimSpace(s.Host) != "" {
			return fmt.Errorf("session scope binds either one Session or one Host, not both")
		}
	case ScopeVault:
		if strings.TrimSpace(s.Host) == "" || strings.TrimSpace(s.Field) == "" {
			return fmt.Errorf("vault scope requires a Host ID and a field ID")
		}
	case ScopeFiles:
		if err := validateScopePath(s.Path); err != nil {
			return err
		}
		if err := validateFileAccess(s.Access); err != nil {
			return err
		}
	case ScopeRemoteFiles:
		if strings.TrimSpace(s.Host) == "" {
			return fmt.Errorf("remote file scope requires an exact Host ID")
		}
		if err := validateScopePath(s.Path); err != nil {
			return err
		}
		if !strings.HasPrefix(s.Path, "/") {
			return fmt.Errorf("remote file scope path %q must be absolute", s.Path)
		}
		if err := validateFileAccess(s.Access); err != nil {
			return err
		}
	case ScopeNetwork:
		if strings.TrimSpace(s.Host) == "" {
			return fmt.Errorf("network scope requires an exact host")
		}
		// A network grant names one host, never a CIDR block or a socket
		// path; both spellings carry a separator that no exact host does.
		if strings.ContainsAny(s.Host, "/\\") {
			return fmt.Errorf("network scope host %q is not an exact host; CIDR blocks and socket paths are not accepted", s.Host)
		}
		if len(s.Ports) == 0 {
			return fmt.Errorf("network scope requires at least one port")
		}
		for _, port := range s.Ports {
			if port < 1 || port > 65535 {
				return fmt.Errorf("network scope port %d is outside 1-65535", port)
			}
		}
		switch s.Protocol {
		case NetworkProtocolTCP:
			if s.TLS != "" && s.TLS != TLSPolicyNone {
				return fmt.Errorf("tcp scope cannot declare TLS policy %q", s.TLS)
			}
			if s.ServerName != "" {
				return fmt.Errorf("tcp scope cannot declare a TLS server name")
			}
		case NetworkProtocolTLS, NetworkProtocolStartTLS:
			switch s.TLS {
			case TLSPolicyVerify, TLSPolicySystem, TLSPolicyNone:
			default:
				return fmt.Errorf("%s scope requires a TLS policy of verify, system, or none", s.Protocol)
			}
		default:
			return fmt.Errorf("network scope protocol must be tcp, tls, or starttls")
		}
		seenALPN := make(map[string]bool, len(s.ALPN))
		for _, protocol := range s.ALPN {
			if strings.TrimSpace(protocol) == "" {
				return fmt.Errorf("network scope ALPN names must not be empty")
			}
			if seenALPN[protocol] {
				return fmt.Errorf("network scope lists ALPN %q more than once", protocol)
			}
			seenALPN[protocol] = true
		}
	case ScopeProcess:
		if strings.TrimSpace(s.Host) == "" {
			return fmt.Errorf("process scope requires an exact Host ID")
		}
		if strings.TrimSpace(s.Program) == "" {
			return fmt.Errorf("process scope requires a program identifier")
		}
		if strings.TrimSpace(s.Digest) == "" {
			return fmt.Errorf("process scope requires an artifact digest")
		}
		switch s.ArgPolicy {
		case ArgPolicyExact, ArgPolicyPrefix:
		case ArgPolicyAny:
			if len(s.Arguments) != 0 {
				return fmt.Errorf("process scope with the any argument policy declares no arguments")
			}
		default:
			return fmt.Errorf("process scope argument policy must be exact, prefix, or any")
		}
	case ScopeEvents:
		if strings.TrimSpace(s.Event) == "" {
			return fmt.Errorf("events scope requires an event type name")
		}
	case ScopeSettings:
		if strings.TrimSpace(s.Key) == "" {
			return fmt.Errorf("settings scope requires a settings key")
		}
	case ScopeProvider:
		if strings.TrimSpace(s.Provider) == "" {
			return fmt.Errorf("provider scope requires a provider plugin ID")
		}
		switch s.Access {
		case AccessReadOnly, AccessReadWrite, AccessFull:
		default:
			return fmt.Errorf("provider scope access must be read-only, read-write, or full")
		}
	case ScopeServices:
		if strings.TrimSpace(s.Service) == "" {
			return fmt.Errorf("services scope requires a service name")
		}
		switch s.Access {
		case ServiceAccessRead, ServiceAccessWrite:
		default:
			return fmt.Errorf("services scope access must be read or write")
		}
		if s.Version != "" && !ValidRange(s.Version) {
			return fmt.Errorf("services scope version %q is not a supported semver range", s.Version)
		}
	default:
		return fmt.Errorf("unknown scope kind %q", s.Kind)
	}
	return nil
}

// validateKindFields rejects fields that do not belong to the scope kind, so a
// host grant cannot smuggle a path and a session grant cannot carry a port.
func (s Scope) validateKindFields() error {
	fields := []struct {
		name    string
		value   string
		allowed bool
	}{
		{"host", s.Host, s.Kind == ScopeHost || s.Kind == ScopeVault ||
			s.Kind == ScopeNetwork || s.Kind == ScopeSession ||
			s.Kind == ScopeRemoteFiles || s.Kind == ScopeProcess},
		{"session", s.Session, s.Kind == ScopeSession},
		{"field", s.Field, s.Kind == ScopeVault},
		{"event", s.Event, s.Kind == ScopeEvents},
		{"path", s.Path, s.Kind == ScopeFiles || s.Kind == ScopeRemoteFiles},
		{"key", s.Key, s.Kind == ScopeSettings},
		{"provider", s.Provider, s.Kind == ScopeProvider || s.Kind == ScopeServices},
		{"access", s.Access, s.Kind == ScopeProvider || s.Kind == ScopeServices ||
			s.Kind == ScopeFiles || s.Kind == ScopeRemoteFiles},
		{"protocol", s.Protocol, s.Kind == ScopeNetwork},
		{"tls", s.TLS, s.Kind == ScopeNetwork},
		{"server_name", s.ServerName, s.Kind == ScopeNetwork},
		{"via_host", s.ViaHost, s.Kind == ScopeNetwork},
		{"alpn", strings.Join(s.ALPN, ","), s.Kind == ScopeNetwork},
		{"program", s.Program, s.Kind == ScopeProcess},
		{"digest", s.Digest, s.Kind == ScopeProcess},
		{"arg_policy", s.ArgPolicy, s.Kind == ScopeProcess},
		{"service", s.Service, s.Kind == ScopeServices},
		{"version", s.Version, s.Kind == ScopeServices},
	}
	for _, field := range fields {
		if field.value != "" && !field.allowed {
			return fmt.Errorf("%s scope does not take field %q", s.Kind, field.name)
		}
	}
	if s.Exact && s.Kind != ScopeFiles && s.Kind != ScopeRemoteFiles {
		return fmt.Errorf("%s scope does not take an exact-resource flag", s.Kind)
	}
	if len(s.Arguments) > 0 && s.Kind != ScopeProcess {
		return fmt.Errorf("%s scope does not take process arguments", s.Kind)
	}
	if len(s.Ports) > 0 && s.Kind != ScopeNetwork {
		return fmt.Errorf("%s scope does not take ports", s.Kind)
	}
	return nil
}

func validateFileAccess(access string) error {
	switch access {
	case "", FileAccessRead, FileAccessWrite, FileAccessReadWrite:
		return nil
	default:
		return fmt.Errorf("file scope access must be read, write, or read-write")
	}
}

// validateNetworkServerName rejects a server name that is not one exact DNS
// name or IP literal. SNI is matched exactly; a wildcard can never stand for
// another name.
func validateNetworkServerName(value string) error {
	if value == "" {
		return nil
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("network server name %q has leading or trailing whitespace", value)
	}
	if strings.ContainsAny(value, " \t\r\n\x00*/?\\,") {
		return fmt.Errorf("network server name %q is not an exact name", value)
	}
	return nil
}

func checkNoWildcard(field, value string) error {
	if value == "" {
		return nil
	}
	if strings.Contains(value, "*") || strings.Contains(value, "?") {
		return fmt.Errorf("%s %q is a wildcard; activation wildcards are not allowed", field, value)
	}
	return nil
}

func validateScopePath(raw string) error {
	path := strings.TrimSpace(raw)
	if path == "" {
		return fmt.Errorf("files scope requires a directory path")
	}
	if pathHasWildcard.MatchString(path) {
		return fmt.Errorf("files scope path %q contains a glob", raw)
	}
	if strings.ContainsRune(path, 0) {
		return fmt.Errorf("files scope path contains a NUL byte")
	}
	if !strings.HasPrefix(path, "/") && !windowsAbsPath.MatchString(path) {
		return fmt.Errorf("files scope path %q must be absolute", raw)
	}
	normalized := strings.ReplaceAll(path, "\\", "/")
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." || segment == "." {
			return fmt.Errorf("files scope path %q must be canonical and may not contain %q", raw, segment)
		}
	}
	return nil
}
