package plugin

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// ErrPermissionNotGranted reports a capability check with no matching grant.
var ErrPermissionNotGranted = errors.New("plugin: permission is not granted")

// ErrScopeRequired reports a resource-scoped permission that was consented to
// without a concrete scope. The caller must obtain a first-use scope grant.
var ErrScopeRequired = errors.New("plugin: permission requires a resource scope")

// ErrScopeDenied reports a capability check whose concrete scope does not
// match the granted scope.
var ErrScopeDenied = errors.New("plugin: permission scope does not match the grant")

// CallerKind names who originated a capability check. Every entry point uses
// the same structured permission and scope check; the kind is recorded so a
// host-side caller cannot acquire ambient authority by presenting itself as a
// different surface.
type CallerKind string

const (
	// CallerGuest is a plugin guest calling a host service through the ABI.
	CallerGuest CallerKind = "guest"
	// CallerUI is a host UI surface acting for one plugin, for example a view
	// opening and reading plugin-owned data.
	CallerUI CallerKind = "ui"
	// CallerMCP is an MCP tool invocation routed through the plugin backend.
	CallerMCP CallerKind = "mcp"
	// CallerPlugin is a cross-plugin service call made by another plugin.
	CallerPlugin CallerKind = "plugin"
)

// Caller identifies the authority subject a check is made against and the
// surface that originated it. Subject is always the plugin whose grants are
// consulted; a cross-plugin caller passes the provider's subject and names
// itself in PluginID.
type Caller struct {
	Subject  AuthoritySubject
	Kind     CallerKind
	PluginID string
}

// Authorize applies the same default-deny structured-scope check for every
// caller kind. UI, MCP, and cross-plugin entry points call it exactly as the
// guest host-service boundary does; there is no ambient authority and an empty
// subject is always denied.
func (a *Authority) Authorize(caller Caller, permission domainplugin.Permission,
	scope domainplugin.Scope) error {
	if a == nil || caller.Subject == "" {
		return fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
	}
	return a.Check(caller.Subject, permission, scope)
}

// Granted reports whether one permission has any active grant. It is used by
// enumeration methods such as sessions.list: the exact resource check still
// gates every named resource, while the grant itself proves the plugin was
// consented to the capability at all. Multi-resource callers use GrantsFor.
func (a *Authority) Granted(subject AuthoritySubject, permission domainplugin.Permission) (domainplugin.PermissionGrant, bool) {
	if a == nil {
		return domainplugin.PermissionGrant{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	grants := activeGrantsLocked(a.stateLocked(subject), permission)
	if len(grants) == 0 {
		return domainplugin.PermissionGrant{}, false
	}
	return grants[0], true
}

// GrantsFor returns every active grant for one permission in stable id order.
func (a *Authority) GrantsFor(subject AuthoritySubject,
	permission domainplugin.Permission) []domainplugin.PermissionGrant {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return activeGrantsLocked(a.stateLocked(subject), permission)
}

// GrantByID returns one grant by stable id. Callers that authorize a resource
// must reject a pending grant.
func (a *Authority) GrantByID(subject AuthoritySubject, id string) (domainplugin.PermissionGrant, bool) {
	if a == nil || id == "" {
		return domainplugin.PermissionGrant{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	grant, ok := a.stateLocked(subject).grants[id]
	return grant, ok
}

// Match returns the first active grant whose scope covers the required
// resource. It is the multi-grant Check: any covering grant authorizes the
// resource, and the returned grant id identifies which one was used.
func (a *Authority) Match(subject AuthoritySubject, permission domainplugin.Permission,
	required domainplugin.Scope) (domainplugin.PermissionGrant, error) {
	if a == nil {
		return domainplugin.PermissionGrant{}, ErrPermissionNotGranted
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return matchLocked(a.stateLocked(subject), permission, required)
}

// AuthoritySubject identifies the authority domain of one Plugin Instance. It
// combines the install source (or development loader) with the plugin id, so a
// development copy and an installed package that share an id have independent
// grants and independent revocation epochs.
type AuthoritySubject string

// SubjectForInstalled returns the authority subject for an installed package.
func SubjectForInstalled(source domainplugin.Source, id string) AuthoritySubject {
	return AuthoritySubject(string(source) + "/" + id)
}

// SubjectForDevelopment returns the authority subject for an unpacked
// development directory.
func SubjectForDevelopment(id string) AuthoritySubject {
	return SubjectForInstalled(domainplugin.SourceDevelopment, id)
}

// SubjectForRef returns the authority subject for a loaded plugin identity.
func SubjectForRef(ref PluginRef) AuthoritySubject {
	return SubjectForInstalled(ref.Source, ref.ID)
}

// CapabilityRevokedError reports a handle issued under an authority epoch
// that a revocation superseded, or a handle whose specific grant was removed.
type CapabilityRevokedError struct {
	Subject    AuthoritySubject
	Permission domainplugin.Permission
	GrantID    string
}

func (e *CapabilityRevokedError) Error() string {
	if e.Permission == "" {
		return fmt.Sprintf("plugin %s: capability was revoked", e.Subject)
	}
	if e.GrantID != "" {
		return fmt.Sprintf("plugin %s: capability %s grant %s was revoked",
			e.Subject, e.Permission, e.GrantID)
	}
	return fmt.Sprintf("plugin %s: capability %s was revoked", e.Subject, e.Permission)
}

// Authority is the host-side default-deny capability authority. Grants are a
// list per permission with stable grant ids; a check succeeds when any active
// grant covers the resource. Permission-wide revocation bumps the plugin's
// epoch and invalidates every outstanding handle. Revoking one grant removes
// only that grant and only the handles issued under it.
type Authority struct {
	mu     sync.Mutex
	states map[AuthoritySubject]*authorityState
	// onEpochChange runs after a grant replacement, permission-wide
	// revocation, or reset. The host-service layer uses it to destroy every
	// stateful handle issued under the old epoch.
	onEpochChange func(AuthoritySubject)
	// onGrantRevoked runs after RevokeGrant removes one grant. The host-service
	// layer uses it to close live resources tagged with that grant id.
	onGrantRevoked func(AuthoritySubject, domainplugin.PermissionGrant)
}

type authorityState struct {
	epoch  uint64
	grants map[string]domainplugin.PermissionGrant
}

// NewAuthority returns an empty default-deny authority.
func NewAuthority() *Authority {
	return &Authority{states: make(map[AuthoritySubject]*authorityState)}
}

// SetGrants replaces one plugin's grants and starts a fresh epoch. Every older
// handle is invalidated. Grants written by older builds are normalized in
// place: exact permissions and scopes are preserved, while a stable id,
// instance, persistence class, and origin are filled in.
func (a *Authority) SetGrants(subject AuthoritySubject, grants []domainplugin.PermissionGrant) {
	if a == nil {
		return
	}
	a.mu.Lock()
	state := a.stateLocked(subject)
	state.epoch++
	state.grants = make(map[string]domainplugin.PermissionGrant, len(grants))
	for _, grant := range grants {
		normalized := normalizeGrant(subject, grant)
		state.grants[normalized.ID] = normalized
	}
	a.mu.Unlock()
	a.notifyEpochChange(subject)
}

// SetEpochHook installs the observer invoked whenever a subject's epoch
// advances. The host-service layer registers one to invalidate live handles.
// The hook runs without the authority lock held.
func (a *Authority) SetEpochHook(fn func(AuthoritySubject)) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.onEpochChange = fn
	a.mu.Unlock()
}

// SetGrantRevokedHook installs the observer invoked when one grant is removed
// by RevokeGrant. Live resources tagged with the grant id are closed there.
func (a *Authority) SetGrantRevokedHook(fn func(AuthoritySubject, domainplugin.PermissionGrant)) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.onGrantRevoked = fn
	a.mu.Unlock()
}

func (a *Authority) notifyEpochChange(subject AuthoritySubject) {
	if a == nil {
		return
	}
	a.mu.Lock()
	hook := a.onEpochChange
	a.mu.Unlock()
	if hook != nil {
		hook(subject)
	}
}

func (a *Authority) notifyGrantRevoked(subject AuthoritySubject, grant domainplugin.PermissionGrant) {
	if a == nil {
		return
	}
	a.mu.Lock()
	hook := a.onGrantRevoked
	a.mu.Unlock()
	if hook != nil {
		hook(subject, grant)
	}
}

// Grant adds one grant. An existing grant with the same stable id is replaced
// (allow-always upgrades allow-once in place); every other grant for the
// permission is left untouched. It leaves the epoch alone.
func (a *Authority) Grant(subject AuthoritySubject, grant domainplugin.PermissionGrant) {
	if a == nil {
		return
	}
	grant = normalizeGrant(subject, grant)
	a.mu.Lock()
	a.stateLocked(subject).grants[grant.ID] = grant
	a.mu.Unlock()
}

// AddGrant is Grant with the normalized grant returned so the caller can
// persist the exact stored id.
func (a *Authority) AddGrant(subject AuthoritySubject,
	grant domainplugin.PermissionGrant) domainplugin.PermissionGrant {
	if a == nil {
		return grant
	}
	grant = normalizeGrant(subject, grant)
	a.mu.Lock()
	a.stateLocked(subject).grants[grant.ID] = grant
	a.mu.Unlock()
	return grant
}

// Touch records the last successful use of one grant. It never changes the
// scope, persistence, or epoch.
func (a *Authority) Touch(subject AuthoritySubject, grantID string, now time.Time) {
	if a == nil || grantID == "" {
		return
	}
	a.mu.Lock()
	state := a.stateLocked(subject)
	if grant, ok := state.grants[grantID]; ok {
		grant.LastUsedAt = now.UTC()
		state.grants[grantID] = grant
	}
	a.mu.Unlock()
}

// Revoke removes every grant for one permission and increments the plugin's
// epoch, invalidating every issued handle for the plugin. It reports whether
// any grant existed.
func (a *Authority) Revoke(subject AuthoritySubject, permission domainplugin.Permission) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	state := a.stateLocked(subject)
	state.epoch++
	existed := false
	for id, grant := range state.grants {
		if grant.Permission == permission {
			delete(state.grants, id)
			existed = true
		}
	}
	a.mu.Unlock()
	a.notifyEpochChange(subject)
	return existed
}

// RevokeGrant removes exactly one grant by stable id. The epoch is left alone
// so unrelated handles remain valid; handles issued under the removed grant
// fail because their grant id is no longer present. The removed grant is
// returned so the caller can audit and close matching live resources.
func (a *Authority) RevokeGrant(subject AuthoritySubject, grantID string) (domainplugin.PermissionGrant, bool) {
	if a == nil || grantID == "" {
		return domainplugin.PermissionGrant{}, false
	}
	a.mu.Lock()
	state := a.stateLocked(subject)
	grant, ok := state.grants[grantID]
	if ok {
		delete(state.grants, grantID)
	}
	a.mu.Unlock()
	if ok {
		a.notifyGrantRevoked(subject, grant)
	}
	return grant, ok
}

// Epoch returns the current generation for a plugin. Tests and diagnostics use
// it to prove a revocation advanced.
func (a *Authority) Epoch(subject AuthoritySubject) uint64 {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stateLocked(subject).epoch
}

// Grants returns a copy of one subject's grants in permission then grant-id
// order. The diagnostics view uses it to render the grant table; it never
// issues a capability handle.
func (a *Authority) Grants(subject AuthoritySubject) []domainplugin.PermissionGrant {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.stateLocked(subject)
	out := make([]domainplugin.PermissionGrant, 0, len(state.grants))
	for _, grant := range state.grants {
		out = append(out, grant)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Permission != out[j].Permission {
			return out[i].Permission < out[j].Permission
		}
		return out[i].StableID() < out[j].StableID()
	})
	return out
}

// Reset drops every grant and starts a fresh epoch for a plugin.
func (a *Authority) Reset(subject AuthoritySubject) {
	if a == nil {
		return
	}
	a.mu.Lock()
	state := a.stateLocked(subject)
	state.epoch++
	state.grants = make(map[string]domainplugin.PermissionGrant)
	a.mu.Unlock()
	a.notifyEpochChange(subject)
}

// Check verifies a concrete resource check against the current grants without
// issuing a handle. Any active grant whose descriptor covers the resource
// authorizes it.
func (a *Authority) Check(subject AuthoritySubject, permission domainplugin.Permission,
	scope domainplugin.Scope) error {
	if a == nil {
		return ErrPermissionNotGranted
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err := matchLocked(a.stateLocked(subject), permission, scope)
	return err
}

// CheckNetwork verifies one concrete network endpoint against a network
// grant. The grant may name several ports; the dialed port must be one of
// them. Host, protocol, TLS policy, via-Host, and ALPN still match. No
// wildcard, CIDR, or range is accepted.
func (a *Authority) CheckNetwork(subject AuthoritySubject,
	permission domainplugin.Permission, required domainplugin.Scope) error {
	if required.Kind != domainplugin.ScopeNetwork || len(required.Ports) != 1 {
		if a == nil {
			return ErrPermissionNotGranted
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(activeGrantsLocked(a.stateLocked(subject), permission)) == 0 {
			return fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
		}
		return fmt.Errorf("%w: %s", ErrScopeDenied, permission)
	}
	return a.Check(subject, permission, required)
}

// CheckService verifies one services.scope. Unlike Scope.Equal, a services
// grant matches semantically: services.provide accepts the plugin's own
// namespace prefix, services.invoke requires the exact service and provider
// identity, a grant's access class covers read when it is write, and a grant's
// semver range must contain the requested version. A grant never matches a
// different provider, and any covering grant is enough.
func (a *Authority) CheckService(subject AuthoritySubject, permission domainplugin.Permission,
	required domainplugin.Scope, prefixAllowed bool) error {
	if a == nil {
		return ErrPermissionNotGranted
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.stateLocked(subject)
	grants := grantsForLocked(state, permission)
	if len(grants) == 0 {
		return fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
	}
	pending := false
	for _, grant := range grants {
		if grant.Pending {
			pending = true
			continue
		}
		if serviceGrantCovers(grant.Scope, required, prefixAllowed) {
			return nil
		}
	}
	if pending && len(activeGrantsLocked(state, permission)) == 0 {
		return fmt.Errorf("%w: %s", ErrScopeRequired, permission)
	}
	return fmt.Errorf("%w: %s", ErrScopeDenied, permission)
}

// HasServiceGrant reports whether a services grant covers the required scope.
func (a *Authority) HasServiceGrant(subject AuthoritySubject,
	permission domainplugin.Permission, required domainplugin.Scope,
	prefixAllowed bool) bool {
	return a.CheckService(subject, permission, required, prefixAllowed) == nil
}

// serviceGrantCovers is the semantic services match with the optional
// namespace-prefix rule for services.provide.
func serviceGrantCovers(scope, required domainplugin.Scope, prefixAllowed bool) bool {
	if scope.Kind != domainplugin.ScopeServices || required.Kind != domainplugin.ScopeServices {
		return false
	}
	copy := scope
	if !prefixAllowed && copy.IsServicePrefix() {
		return false
	}
	return copy.Covers(required)
}

// serviceAccessCovers reports whether a granted access class covers a
// required one. A write grant may invoke read methods; a read grant never
// invokes a write method.
func serviceAccessCovers(granted, required string) bool {
	if granted == required {
		return true
	}
	return granted == domainplugin.ServiceAccessWrite && required == domainplugin.ServiceAccessRead
}

// CapabilityHandle is one issued capability. Check fails after a
// permission-wide revocation of the plugin's authority, including one for
// another permission, and after the specific grant it was issued under is
// removed.
type CapabilityHandle struct {
	authority  *Authority
	subject    AuthoritySubject
	permission domainplugin.Permission
	scope      domainplugin.Scope
	grantID    string
	epoch      uint64
}

// Issue returns a generation-tagged handle for a granted permission and
// resource. It fails when no active grant covers the resource.
func (a *Authority) Issue(subject AuthoritySubject, permission domainplugin.Permission,
	scope domainplugin.Scope) (*CapabilityHandle, error) {
	if a == nil {
		return nil, ErrPermissionNotGranted
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.stateLocked(subject)
	grant, err := matchLocked(state, permission, scope)
	if err != nil {
		return nil, err
	}
	return &CapabilityHandle{
		authority:  a,
		subject:    subject,
		permission: permission,
		scope:      scope,
		grantID:    grant.StableID(),
		epoch:      state.epoch,
	}, nil
}

// Check verifies that the handle's epoch is still current and that the exact
// grant it was issued under still covers the resource.
func (h *CapabilityHandle) Check() error {
	if h == nil || h.authority == nil {
		return ErrPermissionNotGranted
	}
	h.authority.mu.Lock()
	defer h.authority.mu.Unlock()
	state := h.authority.stateLocked(h.subject)
	if state.epoch != h.epoch {
		return &CapabilityRevokedError{Subject: h.subject, Permission: h.permission, GrantID: h.grantID}
	}
	grant, ok := state.grants[h.grantID]
	if !ok || grant.Pending || grant.Permission != h.permission || !grant.Scope.Covers(h.scope) {
		return &CapabilityRevokedError{Subject: h.subject, Permission: h.permission, GrantID: h.grantID}
	}
	return nil
}

// Permission returns the permission the handle carries.
func (h *CapabilityHandle) Permission() domainplugin.Permission {
	if h == nil {
		return ""
	}
	return h.permission
}

// Scope returns the scope the handle carries.
func (h *CapabilityHandle) Scope() domainplugin.Scope {
	if h == nil {
		return domainplugin.Scope{}
	}
	return h.scope
}

// GrantID returns the stable id of the grant the handle was issued under.
func (h *CapabilityHandle) GrantID() string {
	if h == nil {
		return ""
	}
	return h.grantID
}

func (a *Authority) stateLocked(subject AuthoritySubject) *authorityState {
	state, ok := a.states[subject]
	if !ok {
		state = &authorityState{grants: make(map[string]domainplugin.PermissionGrant)}
		a.states[subject] = state
	}
	return state
}

func normalizeGrant(subject AuthoritySubject, grant domainplugin.PermissionGrant) domainplugin.PermissionGrant {
	if grant.Instance == "" {
		grant.Instance = string(subject)
	}
	return grant.Normalize()
}

// grantsForLocked returns every grant for permission in stable id order,
// including pending grants.
func grantsForLocked(state *authorityState, permission domainplugin.Permission) []domainplugin.PermissionGrant {
	out := make([]domainplugin.PermissionGrant, 0, len(state.grants))
	for _, grant := range state.grants {
		if grant.Permission == permission {
			out = append(out, grant)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StableID() < out[j].StableID() })
	return out
}

func activeGrantsLocked(state *authorityState,
	permission domainplugin.Permission) []domainplugin.PermissionGrant {
	grants := grantsForLocked(state, permission)
	out := grants[:0]
	for _, grant := range grants {
		if !grant.Pending {
			out = append(out, grant)
		}
	}
	return out
}

func matchLocked(state *authorityState, permission domainplugin.Permission,
	required domainplugin.Scope) (domainplugin.PermissionGrant, error) {
	grants := grantsForLocked(state, permission)
	if len(grants) == 0 {
		return domainplugin.PermissionGrant{}, fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
	}
	pending := false
	for _, grant := range grants {
		if grant.Pending {
			pending = true
			continue
		}
		if grant.Scope.Covers(required) {
			return grant, nil
		}
	}
	if pending && len(activeGrantsLocked(state, permission)) == 0 {
		return domainplugin.PermissionGrant{}, fmt.Errorf("%w: %s", ErrScopeRequired, permission)
	}
	return domainplugin.PermissionGrant{}, fmt.Errorf("%w: %s", ErrScopeDenied, permission)
}
