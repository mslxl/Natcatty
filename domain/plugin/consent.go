package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Source identifies where a plugin came from. The consent screen and the
// plugin list label every plugin with its source; a development directory is
// never reported as a registry-installed package.
type Source string

const (
	// SourceLocalFile is a package side-loaded from the user's filesystem.
	SourceLocalFile Source = "local-file"
	// SourceRegistry is a package downloaded from the static registry.
	SourceRegistry Source = "registry"
	// SourceDevelopment is an unpacked directory loaded in developer mode.
	SourceDevelopment Source = "development"
	// SourceBuiltIn is a first-party plugin compiled into the app.
	SourceBuiltIn Source = "built-in"
	// SourceAppDirectory is an unpacked package discovered read-only under the
	// install-relative plugins directory. It is not a built-in: first enable
	// requires user approval and records a digest.
	SourceAppDirectory Source = "app-directory"
)

// Valid reports whether s is a defined source.
func (s Source) Valid() bool {
	switch s {
	case SourceLocalFile, SourceRegistry, SourceDevelopment, SourceBuiltIn,
		SourceAppDirectory:
		return true
	default:
		return false
	}
}

// Install record reason codes. A denial or revocation is stored as a stable
// code plus the permission name so the UI localizes it; application code does
// not build user-facing copy (ADR-0009).
const (
	ReasonPermissionDenied  = "permission-denied"
	ReasonPermissionRevoked = "permission-revoked"
	// ReasonConfigInvalid marks a plugin that is enabled but inactive because
	// its stored configuration does not validate. The reason carries the
	// first field error for the plugin list; the diagnostics view carries the
	// full SettingsValidationError.
	ReasonConfigInvalid = "config-invalid"
	// ReasonInjectionMissing marks a plugin that is enabled but waiting for a
	// required injected service. The reason names the missing services.
	ReasonInjectionMissing = "injection-missing"
	// Cross-plugin service PENDING codes. Each names the condition that kept a
	// required injection from binding; the detail lists the services.
	ReasonServiceMissing         = "service-missing"
	ReasonServiceVersionMismatch = "service-version-mismatch"
	ReasonServiceConflict        = "service-conflict"
	// App-directory states. Each is a stable code so the UI localizes it.
	// ReasonPackageChanged means the package digest no longer matches the
	// approved digest and the plugin stays unloaded until re-approval.
	ReasonPackageChanged = "package-changed"
	// ReasonPackageConflict means a higher-precedence copy of the same plugin
	// id exists, so this app-directory copy is listed but not loaded.
	ReasonPackageConflict = "package-conflict"
	// ReasonPackageMalformed means the package failed structural validation.
	ReasonPackageMalformed = "package-malformed"
	// ReasonPackageMissing means a previously approved package is no longer in
	// the app directory.
	ReasonPackageMissing = "package-missing"
	// ReasonPlatformUnavailable means the host has no plugin runtime on this
	// platform. The plugin stays listed and unavailable.
	ReasonPlatformUnavailable = "platform-unavailable"
	// ReasonApprovalRequired means the current package has no approved digest
	// or lacks a required grant, so enabling needs a consent review.
	ReasonApprovalRequired = "approval-required"
	// ReasonReservedNamespace rejects a registry or local-file install whose id
	// starts with "natcatty.". Built-in and app-directory packages may use it.
	ReasonReservedNamespace = "reserved-namespace"
	// ReasonReadOnlyInstallDirectory rejects update or uninstall of an
	// app-directory package when the install root is read-only.
	ReasonReadOnlyInstallDirectory = "read-only-install-directory"
)

// ServiceInjectionReason formats a cross-plugin service PENDING reason. The
// services are sorted so the reason is deterministic.
func ServiceInjectionReason(code string, services []string) string {
	if len(services) == 0 {
		return code
	}
	names := append([]string(nil), services...)
	sort.Strings(names)
	return code + ": " + strings.Join(names, ",")
}

// ParseServiceInjectionReason splits a cross-plugin service reason into its
// closed code and the service names it names.
func ParseServiceInjectionReason(reason string) (code string, services []string, ok bool) {
	code, detail, found := strings.Cut(reason, ": ")
	switch code {
	case ReasonServiceMissing, ReasonServiceVersionMismatch, ReasonServiceConflict,
		ReasonPermissionDenied:
	default:
		return "", nil, false
	}
	if !found || detail == "" {
		return code, nil, true
	}
	return code, strings.Split(detail, ","), true
}

// ConfigReason formats a stored configuration reason. The detail is the
// readable validation error, not user content.
func ConfigReason(detail string) string {
	if detail == "" {
		return ReasonConfigInvalid
	}
	return ReasonConfigInvalid + ": " + detail
}

// PermissionReason formats a permission reason code for an install record.
func PermissionReason(code string, permission Permission) string {
	return code + ":" + string(permission)
}

// ParsePermissionReason splits a stored permission reason code. It returns
// false for reasons that are not permission codes, such as an activation
// error.
func ParsePermissionReason(reason string) (code string, permission Permission, ok bool) {
	code, name, found := strings.Cut(reason, ":")
	if !found || name == "" {
		return "", "", false
	}
	switch code {
	case ReasonPermissionDenied, ReasonPermissionRevoked:
		return code, Permission(name), true
	default:
		return "", "", false
	}
}

// PermissionRequest is one manifest permission request. A resource-scoped
// permission must declare a concrete Scope; the manifest validator rejects a
// missing or mismatched scope. First-use consent reuses that declared scope.
type PermissionRequest struct {
	Permission Permission `json:"permission" toml:"-"`
	Scope      Scope      `json:"scope,omitempty" toml:"-"`
}

// PermissionConsent is one row of the enable consent screen.
type PermissionConsent struct {
	Permission Permission `json:"permission"`
	Scope      Scope      `json:"scope,omitempty"`
	Required   bool       `json:"required"`
}

// ConsentReview is the read-only consent screen content for one package. It
// names the package source so a local unverified file is never mistaken for a
// registry install.
type ConsentReview struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Version  string              `json:"version"`
	Source   Source              `json:"source"`
	Required []PermissionConsent `json:"required"`
	Optional []PermissionConsent `json:"optional"`
	// Path, Digest, PreviousDigest, and Views describe an app-directory
	// package. They are empty for an installed package, whose consent screen
	// already names its source and version.
	Path           string                `json:"path,omitempty"`
	Digest         string                `json:"digest,omitempty"`
	PreviousDigest string                `json:"previous_digest,omitempty"`
	Views          []ViewConsent         `json:"views,omitempty"`
	VaultSections  []VaultSectionConsent `json:"vault_sections,omitempty"`
	Commands       []CommandConsent      `json:"commands,omitempty"`
}

// ViewConsent is one View Contribution shown on an app-directory approval
// screen. The user approves the package before any guest code runs, so the
// declared views are part of what is being approved.
type ViewConsent struct {
	ID         string      `json:"id"`
	Title      string      `json:"title"`
	Placements []Placement `json:"placements,omitempty"`
}

// VaultSectionConsent is one Vault navigation contribution included in the
// approval review. It names the local View the section may open.
type VaultSectionConsent struct {
	ID       string `json:"id"`
	View     string `json:"view"`
	Title    string `json:"title"`
	TitleKey string `json:"title_key,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Order    int    `json:"order,omitempty"`
}

// CommandConsent is one Command Contribution shown on an app-directory
// approval screen. Commands are registered statically, so they are part of
// what the user approves before any guest code runs.
type CommandConsent struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// PermissionDecision is the user's answer for one permission row. Remember
// only applies to optional permissions and stores the grant for the same
// scope, so the next use does not prompt again.
type PermissionDecision struct {
	Permission Permission `json:"permission"`
	Scope      Scope      `json:"scope,omitempty"`
	Allow      bool       `json:"allow"`
	Remember   bool       `json:"remember,omitempty"`
}

// GrantPersistence says how long a runtime grant lives. A session grant ends
// when the plugin instance unloads; a persistent grant survives restarts and
// upgrades and is listed in settings.
type GrantPersistence string

const (
	// GrantPersistenceSession is an allow-once grant bound to the live plugin
	// instance.
	GrantPersistenceSession GrantPersistence = "session"
	// GrantPersistencePersistent is an allow-always grant written to the
	// install record.
	GrantPersistencePersistent GrantPersistence = "persistent"
)

// Valid reports whether p is a defined persistence class.
func (p GrantPersistence) Valid() bool {
	return p == GrantPersistenceSession || p == GrantPersistencePersistent
}

// String returns the stable storage name.
func (p GrantPersistence) String() string { return string(p) }

// GrantOrigin names the host surface that created a grant. A grant is never
// created by the guest directly.
type GrantOrigin string

const (
	// GrantOriginConsent is a grant created by a host-rendered consent prompt.
	GrantOriginConsent GrantOrigin = "consent"
	// GrantOriginPicker is a grant created by a host-rendered resource picker.
	GrantOriginPicker GrantOrigin = "picker"
)

// Valid reports whether o is a defined origin.
func (o GrantOrigin) Valid() bool {
	return o == GrantOriginConsent || o == GrantOriginPicker
}

// String returns the stable storage name.
func (o GrantOrigin) String() string { return string(o) }

// ConsentRisk is a closed, host-localizable risk code shown on a consent
// prompt. It never carries secret material.
type ConsentRisk string

const (
	ConsentRiskRead           ConsentRisk = "read"
	ConsentRiskWrite          ConsentRisk = "write"
	ConsentRiskDirectoryWrite ConsentRisk = "directory-write"
	ConsentRiskRemoteRead     ConsentRisk = "remote-read"
	ConsentRiskRemoteWrite    ConsentRisk = "remote-write"
	ConsentRiskNetwork        ConsentRisk = "network"
	ConsentRiskTLSDisabled    ConsentRisk = "tls-disabled"
	ConsentRiskRemoteCommand  ConsentRisk = "remote-command"
	// ConsentRiskSchedule marks a host-initiated timer job: the plugin asks the
	// host to run its own contribution later and repeatedly.
	ConsentRiskSchedule ConsentRisk = "schedule"
)

// ConsentRequest is one host-rendered consent prompt. It names the plugin, the
// exact resource descriptor, the persistence choices, and a closed risk code.
// The prompt is modal to the requesting plugin only.
type ConsentRequest struct {
	// Instance is the stable plugin instance identifier the grant belongs to.
	Instance string `json:"instance"`
	PluginID string `json:"plugin_id"`
	// PluginName is display-only and never part of an authorization decision.
	PluginName  string           `json:"plugin_name,omitempty"`
	Permission  Permission       `json:"permission"`
	Scope       Scope            `json:"scope"`
	Persistence GrantPersistence `json:"persistence"`
	Origin      GrantOrigin      `json:"origin"`
	Risk        ConsentRisk      `json:"risk"`
	// Reason is a closed method or action name, used for audit only.
	Reason string `json:"reason,omitempty"`
	// Details are display-only facts the host consent surface renders beside
	// the permission and scope. They never widen or change authorization.
	Details []ConsentDetail `json:"details,omitempty"`
}

// ConsentDetail is one host-rendered line in a consent prompt. Name is a
// closed host label, Value is already-sanitized display text; neither is
// copied to the audit log or persisted with the grant.
type ConsentDetail struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ConsentDecision is the user's answer to a consent prompt. Allow once creates
// a session grant; Persist creates a persistent grant. A timeout is a denial.
type ConsentDecision struct {
	Allow   bool `json:"allow"`
	Persist bool `json:"persist,omitempty"`
}

// ConsentPrompter is the host-rendered consent surface. Implementations block
// until the user answers, the context ends, or the host timeout expires; a
// timeout is a denial.
type ConsentPrompter interface {
	ConfirmConsent(ctx context.Context, request ConsentRequest) (ConsentDecision, error)
}

// PickRequest asks the host to pick one exact resource. The plugin cannot
// supply or widen the result.
type PickRequest struct {
	Instance   string     `json:"instance"`
	PluginID   string     `json:"plugin_id"`
	PluginName string     `json:"plugin_name,omitempty"`
	Permission Permission `json:"permission"`
	Kind       ScopeKind  `json:"kind"`
	// Host narrows a remote picker when the plugin already has a Host grant.
	Host   string `json:"host,omitempty"`
	Access string `json:"access,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// PickedResource is the host's choice for one picker request. Fields not used
// by the requested resource family stay empty.
type PickedResource struct {
	Host      string   `json:"host,omitempty"`
	Path      string   `json:"path,omitempty"`
	Exact     bool     `json:"exact,omitempty"`
	Program   string   `json:"program,omitempty"`
	Digest    string   `json:"digest,omitempty"`
	ArgPolicy string   `json:"arg_policy,omitempty"`
	Arguments []string `json:"arguments,omitempty"`
}

// ResourcePicker is the host-rendered exact-resource picker. Implementations
// block until the user picks or cancels; a cancelled picker is a denial.
type ResourcePicker interface {
	PickResource(ctx context.Context, request PickRequest) (PickedResource, error)
}

// PermissionGrant is one active or remembered authority grant. Grants are a
// list per permission: ID is the stable grant identity and Scope the exact
// resource descriptor. Persistence, Origin, Instance, GrantedAt, and
// LastUsedAt describe how and when the grant was created and used.
type PermissionGrant struct {
	ID         string     `json:"id,omitempty"`
	Permission Permission `json:"permission"`
	Scope      Scope      `json:"scope,omitempty"`
	Optional   bool       `json:"optional,omitempty"`
	// Pending is a defensive state for install records written by older builds
	// that allowed scope-pending consent. Current manifests require a declared
	// scope, so the manager never creates a pending grant; the authority still
	// rejects one and it authorizes nothing.
	Pending     bool             `json:"pending,omitempty"`
	Persistence GrantPersistence `json:"persistence,omitempty"`
	Origin      GrantOrigin      `json:"origin,omitempty"`
	Instance    string           `json:"instance,omitempty"`
	GrantedAt   time.Time        `json:"granted_at,omitempty"`
	LastUsedAt  time.Time        `json:"last_used_at,omitempty"`
}

// StableGrantID returns the deterministic identity of the resource a grant
// names. Two grants for the same plugin instance, permission, and exact
// resource share an id: allow-always upgrades the allow-once grant in place
// instead of creating a duplicate. The id is derived only from non-secret
// descriptor fields.
func StableGrantID(instance string, permission Permission, scope Scope) string {
	payload, _ := json.Marshal(struct {
		Permission Permission `json:"permission"`
		Scope      Scope      `json:"scope"`
	}{Permission: permission, Scope: scope})
	sum := sha256.Sum256([]byte(instance + "\x00" + string(payload)))
	return "grant-" + hex.EncodeToString(sum[:16])
}

// Normalize fills the defaults every runtime grant carries. It is safe to call
// on a grant loaded from an older record; the descriptor is never changed.
func (g PermissionGrant) Normalize() PermissionGrant {
	if !g.Persistence.Valid() {
		g.Persistence = GrantPersistenceSession
	}
	if !g.Origin.Valid() {
		g.Origin = GrantOriginConsent
	}
	if g.ID == "" {
		g.ID = StableGrantID(g.Instance, g.Permission, g.Scope)
	}
	return g
}

// StableID returns the grant's id after filling its stable default.
func (g PermissionGrant) StableID() string {
	if g.ID != "" {
		return g.ID
	}
	return StableGrantID(g.Instance, g.Permission, g.Scope)
}

// RememberedGrant is an optional permission the user allowed for one scope
// and asked the host to remember.
type RememberedGrant struct {
	Permission Permission `json:"permission"`
	Scope      Scope      `json:"scope,omitempty"`
	GrantedAt  time.Time  `json:"granted_at,omitempty"`
}

// InstallRecord is the host-owned install metadata stored beside the versioned
// package directory. It never lives inside the package.
type InstallRecord struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Version       string    `json:"version"`
	Source        Source    `json:"source"`
	PackageSHA256 string    `json:"package_sha256"`
	InstalledAt   time.Time `json:"installed_at"`
	Enabled       bool      `json:"enabled"`
	Reason        string    `json:"reason,omitempty"`
	// TrustedSource is the trust-on-first-use pin for the plugin id. A source
	// change requires explicit confirmation before it is replaced.
	TrustedSource string              `json:"trusted_source,omitempty"`
	Required      []PermissionRequest `json:"required"`
	Optional      []PermissionRequest `json:"optional"`
	Dependencies  []Dependency        `json:"dependencies,omitempty"`
	Grants        []PermissionGrant   `json:"grants,omitempty"`
	Remembered    []RememberedGrant   `json:"remembered,omitempty"`
	// VaultSections is the approved navigation snapshot. The Vault reads this
	// record instead of an unapproved on-disk manifest.
	VaultSections []VaultSection `json:"vault_sections,omitempty"`
	// Previous is the one retained version that rollback restores.
	Previous *PreviousInstall `json:"previous,omitempty"`
}

// PreviousInstall is the retained version metadata for rollback. Grants are
// retained so a rollback can restore permissions the update revoked, subject
// to the same permission diff and consent rules as an update.
type PreviousInstall struct {
	Name          string              `json:"name"`
	Version       string              `json:"version"`
	PackageSHA256 string              `json:"package_sha256"`
	Required      []PermissionRequest `json:"required"`
	Optional      []PermissionRequest `json:"optional"`
	Dependencies  []Dependency        `json:"dependencies,omitempty"`
	Grants        []PermissionGrant   `json:"grants,omitempty"`
	Remembered    []RememberedGrant   `json:"remembered,omitempty"`
}

// DependsOn reports whether the record declares at least one dependency on id.
func (r InstallRecord) DependsOn(id string) bool {
	for _, dependency := range r.Dependencies {
		if dependency.ID == id {
			return true
		}
	}
	return false
}

// SatisfiesDependency reports whether every dependency on id from this record
// is satisfied by version.
func (r InstallRecord) SatisfiesDependency(id, version string) bool {
	parsed, ok := ParseSemver(version)
	if !ok {
		return false
	}
	found := false
	for _, dependency := range r.Dependencies {
		if dependency.ID != id {
			continue
		}
		found = true
		if !RangeContains(dependency.Version, parsed) {
			return false
		}
	}
	return found
}

// Grant returns the first grant for permission, if any. Enumeration callers
// use GrantsFor; this accessor keeps the legacy "is the capability granted at
// all" question.
func (r InstallRecord) Grant(permission Permission) (PermissionGrant, bool) {
	for _, grant := range r.Grants {
		if grant.Permission == permission {
			return grant, true
		}
	}
	return PermissionGrant{}, false
}

// GrantsFor returns every grant for permission in stable id order.
func (r InstallRecord) GrantsFor(permission Permission) []PermissionGrant {
	out := make([]PermissionGrant, 0, len(r.Grants))
	for _, grant := range r.Grants {
		if grant.Permission == permission {
			out = append(out, grant)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StableID() < out[j].StableID() })
	return out
}

// GrantByID returns the grant with the stable id.
func (r InstallRecord) GrantByID(id string) (PermissionGrant, bool) {
	if id == "" {
		return PermissionGrant{}, false
	}
	for _, grant := range r.Grants {
		if grant.StableID() == id {
			return grant, true
		}
	}
	return PermissionGrant{}, false
}

// HasScopeGrant reports whether the record grants permission for exactly
// scope. A pending grant authorizes nothing. The check is exact so an install
// decision is not silently widened by an unrelated grant.
func (r InstallRecord) HasScopeGrant(permission Permission, scope Scope) bool {
	for _, grant := range r.GrantsFor(permission) {
		if !grant.Pending && grant.Scope.Equal(scope) {
			return true
		}
	}
	return false
}

// HasCoveringGrant reports whether any active grant for permission covers the
// required resource.
func (r InstallRecord) HasCoveringGrant(permission Permission, required Scope) bool {
	for _, grant := range r.GrantsFor(permission) {
		if !grant.Pending && grant.Scope.Covers(required) {
			return true
		}
	}
	return false
}

// AddGrant inserts one grant or replaces the existing grant with the same
// stable id. It is the multi-grant path used by pickers and authorize methods.
func (r *InstallRecord) AddGrant(grant PermissionGrant) {
	id := grant.StableID()
	for i := range r.Grants {
		if r.Grants[i].StableID() == id {
			r.Grants[i] = grant
			return
		}
	}
	r.Grants = append(r.Grants, grant)
}

// SetGrant replaces every existing grant for the permission with this one. It
// is the install-time consent path, where the manifest declares at most one
// scope for the permission. Runtime grants use AddGrant so several coexist.
func (r *InstallRecord) SetGrant(grant PermissionGrant) {
	out := r.Grants[:0]
	for _, existing := range r.Grants {
		if existing.Permission != grant.Permission {
			out = append(out, existing)
		}
	}
	r.Grants = append(out, grant)
}

// RemoveGrant drops every grant for one permission.
func (r *InstallRecord) RemoveGrant(permission Permission) {
	out := r.Grants[:0]
	for _, grant := range r.Grants {
		if grant.Permission != permission {
			out = append(out, grant)
		}
	}
	r.Grants = out
}

// RemoveGrantByID drops one grant and leaves the rest untouched. It reports
// whether the grant existed.
func (r *InstallRecord) RemoveGrantByID(id string) bool {
	if id == "" {
		return false
	}
	for i, grant := range r.Grants {
		if grant.StableID() == id {
			r.Grants = append(r.Grants[:i], r.Grants[i+1:]...)
			return true
		}
	}
	return false
}

// NormalizeGrants fills the stable id, instance, persistence, and origin of
// every stored grant. Record files written by an older build carry none of
// these fields; migration keeps the exact scope and permission unchanged. A
// stored grant was approved at install time, so an absent persistence class is
// migrated to persistent rather than to the runtime session default.
func (r *InstallRecord) NormalizeGrants(instance string) {
	for i := range r.Grants {
		if r.Grants[i].Instance == "" {
			r.Grants[i].Instance = instance
		}
		if !r.Grants[i].Persistence.Valid() {
			r.Grants[i].Persistence = GrantPersistencePersistent
		}
		r.Grants[i] = r.Grants[i].Normalize()
	}
}

// Remember stores an optional grant for first-use reuse.
func (r *InstallRecord) Remember(grant RememberedGrant) {
	for _, existing := range r.Remembered {
		if existing.Permission == grant.Permission && existing.Scope.Equal(grant.Scope) {
			return
		}
	}
	r.Remembered = append(r.Remembered, grant)
}

// WasRemembered reports whether an optional grant was remembered for scope.
func (r InstallRecord) WasRemembered(permission Permission, scope Scope) bool {
	for _, grant := range r.Remembered {
		if grant.Permission == permission && grant.Scope.Equal(scope) {
			return true
		}
	}
	return false
}

// Request evaluates the review rows for one package.
func (r InstallRecord) Request() (required, optional []PermissionRequest) {
	return append([]PermissionRequest(nil), r.Required...), append([]PermissionRequest(nil), r.Optional...)
}

// ConsentReview builds the consent screen model for one installed record.
func (r InstallRecord) ConsentReview() ConsentReview {
	review := ConsentReview{
		ID:      r.ID,
		Name:    r.Name,
		Version: r.Version,
		Source:  r.Source,
	}
	for _, request := range r.Required {
		review.Required = append(review.Required, PermissionConsent{
			Permission: request.Permission, Scope: request.Scope, Required: true,
		})
	}
	for _, request := range r.Optional {
		review.Optional = append(review.Optional, PermissionConsent{
			Permission: request.Permission, Scope: request.Scope,
		})
	}
	return review
}
