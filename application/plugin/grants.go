package plugin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// DefaultConsentTimeout is how long one host-rendered consent or picker prompt
// may wait. A consent timeout is a denial; a picker timeout is a cancelled
// pick.
const DefaultConsentTimeout = 2 * time.Minute

// GrantStore persists allow-always runtime grants outside the live authority.
// The Manager implements it over the install record; a nil store keeps grants
// for the life of the process.
type GrantStore interface {
	SaveGrant(ctx context.Context, subject AuthoritySubject, grant domainplugin.PermissionGrant) error
	DeleteGrant(ctx context.Context, subject AuthoritySubject, grantID string) error
}

// GrantUsageStore optionally persists the last successful use of a grant. The
// Manager implements it over the install record; a store that does not keeps
// LastUsedAt in memory for the life of the process. Updating usage is
// best-effort and never changes authorization.
type GrantUsageStore interface {
	TouchGrant(ctx context.Context, subject AuthoritySubject, grantID string, at time.Time) error
}

// consentRequiredError is the typed data-path status for an uncovered
// resource. It names the permission and exact descriptor so the guest can call
// the matching pre-authorization method; it never prompts.
func consentRequiredError(service, method string, permission domainplugin.Permission,
	scope domainplugin.Scope, cause error) *ServiceError {
	problem := "consent is required for this resource"
	return &ServiceError{
		Service: service, Method: method, Code: ServiceCodeConsentRequired,
		Permission: permission, Scope: scope, Message: problem, Cause: cause,
	}
}

// requireScope is the data-path check for one exact resource. It matches any
// covering grant and records last use; when nothing covers the resource it
// returns consent-required (when a consent surface is wired) without prompting.
func (s *ServiceSession) requireScope(service, method string,
	permission domainplugin.Permission, required domainplugin.Scope) (domainplugin.PermissionGrant, error) {
	if s == nil || s.host == nil || s.host.authority == nil {
		return domainplugin.PermissionGrant{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeFault,
			Permission: permission, Scope: required,
			Message: ErrServiceUnavailable.Error(), Cause: ErrServiceUnavailable,
		}
	}
	if s.isClosed() {
		return domainplugin.PermissionGrant{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeInvalid,
			Permission: permission, Scope: required,
			Message: "the plugin instance is closed",
		}
	}
	grant, err := s.host.authority.Match(s.subject, permission, required)
	if err == nil {
		s.touchGrant(grant)
		return grant, nil
	}
	code := ServiceCodeDenied
	if s.host.consent != nil {
		code = ServiceCodeConsentRequired
		s.record(service, method, permission, required, code)
		return domainplugin.PermissionGrant{}, consentRequiredError(service, method, permission, required, err)
	}
	s.record(service, method, permission, required, code)
	return domainplugin.PermissionGrant{}, &ServiceError{
		Service: service, Method: method, Code: code,
		Permission: permission, Scope: required, Message: err.Error(), Cause: err,
	}
}

// requireAllScopes checks several resources in one data-path call. A caller
// that needs both a source and a destination grant fails unless every one is
// covered; the first uncovered resource is reported.
func (s *ServiceSession) requireAllScopes(service, method string,
	permission domainplugin.Permission,
	resources []domainplugin.Scope) error {
	for _, required := range resources {
		if _, err := s.requireScope(service, method, permission, required); err != nil {
			return err
		}
	}
	return nil
}

// requireCoveringGrantIDs re-resolves the grants that cover one required
// resource after a permission check. It closes the window between a check and
// a handle being issued: a concurrent per-grant revocation leaves no covering
// grant, so the caller must deny the handle instead of tagging it with nothing.
func (s *ServiceSession) requireCoveringGrantIDs(service, method string,
	permission domainplugin.Permission,
	required domainplugin.Scope) ([]string, error) {
	grantIDs := s.coveringGrantIDs(permission, required)
	if len(grantIDs) > 0 {
		return grantIDs, nil
	}
	cause := fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
	s.record(service, method, permission, required, ServiceCodeDenied)
	return nil, &ServiceError{
		Service: service, Method: method, Code: ServiceCodeDenied,
		Permission: permission, Scope: required, Message: cause.Error(), Cause: cause,
	}
}

// authorizeGrant is the shared pre-authorization path: it returns a covering
// grant when one exists, otherwise prompts through the host-rendered consent
// surface and adds a new grant. It never replaces another grant.
func (s *ServiceSession) authorizeGrant(ctx context.Context, service, method string,
	permission domainplugin.Permission, scope domainplugin.Scope,
	origin domainplugin.GrantOrigin, risk domainplugin.ConsentRisk,
	reason string, details ...domainplugin.ConsentDetail) (domainplugin.PermissionGrant, error) {
	if s == nil || s.host == nil || s.host.authority == nil {
		return domainplugin.PermissionGrant{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeFault,
			Permission: permission, Scope: scope,
			Message: ErrServiceUnavailable.Error(), Cause: ErrServiceUnavailable,
		}
	}
	if s.isClosed() {
		return domainplugin.PermissionGrant{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeInvalid,
			Permission: permission, Scope: scope, Message: "the plugin instance is closed",
		}
	}
	if err := scope.Validate(); err != nil {
		return domainplugin.PermissionGrant{}, s.recordFailure(service, method, permission, scope,
			workspaceInvalid("%v", err))
	}
	if grant, err := s.host.authority.Match(s.subject, permission, scope); err == nil {
		s.touchGrant(grant)
		s.recordSuccess(service, method, permission, scope)
		return grant, nil
	}
	if s.host.consent == nil {
		s.record(service, method, permission, scope, ServiceCodeDenied)
		return domainplugin.PermissionGrant{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeDenied,
			Permission: permission, Scope: scope,
			Message: "no host consent surface is available",
			Cause:   fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission),
		}
	}
	request := domainplugin.ConsentRequest{
		Instance:    string(s.subject),
		PluginID:    s.ref.ID,
		PluginName:  s.ref.Name,
		Permission:  permission,
		Scope:       scope,
		Persistence: domainplugin.GrantPersistenceSession,
		Origin:      origin,
		Risk:        risk,
		Reason:      reason,
		Details:     append([]domainplugin.ConsentDetail(nil), details...),
	}
	persistence, err := s.confirmConsent(ctx, service, method, request)
	if err != nil {
		return domainplugin.PermissionGrant{}, err
	}
	grant := domainplugin.PermissionGrant{
		Permission:  permission,
		Scope:       scope,
		Persistence: persistence,
		Origin:      origin,
		Instance:    string(s.subject),
		GrantedAt:   s.host.now().UTC(),
	}
	stored := s.host.authority.AddGrant(s.subject, grant)
	if stored.Persistence == domainplugin.GrantPersistencePersistent && s.host.grantStore != nil {
		if err := s.host.grantStore.SaveGrant(ctx, s.subject, stored); err != nil {
			_, _ = s.host.authority.RevokeGrant(s.subject, stored.ID)
			return domainplugin.PermissionGrant{}, s.recordFailure(service, method, permission, scope,
				&workspaceFailure{Code: ServiceCodeFault,
					Problem: "the persistent grant could not be saved", Cause: err})
		}
	}
	s.auditGrant(permission, scope, stored, "authorize:"+reason)
	s.recordSuccess(service, method, permission, scope)
	return stored, nil
}

// confirmConsent blocks on the host consent prompt and returns the chosen
// persistence. A timeout, cancellation, or denial is audited and returned as
// a typed denial. The persistence is returned rather than stored on the
// session so concurrent prompts cannot overwrite each other's answer.
func (s *ServiceSession) confirmConsent(ctx context.Context, service, method string,
	request domainplugin.ConsentRequest) (domainplugin.GrantPersistence, error) {
	workCtx, cancelWork := s.workContext(ctx)
	defer cancelWork()
	promptCtx, cancel := context.WithTimeout(workCtx, s.host.limits.ConsentTimeout)
	defer cancel()
	decision, err := s.host.consent.ConfirmConsent(promptCtx, request)
	if err != nil {
		reason := "consent:deny"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "consent:timeout"
		}
		s.auditDeny(request.Permission, request.Scope, reason)
		s.record(service, method, request.Permission, request.Scope, ServiceCodeDenied)
		cause := fmt.Errorf("%w: consent was denied", ErrPermissionNotGranted)
		return "", &ServiceError{
			Service: service, Method: method, Code: ServiceCodeDenied,
			Permission: request.Permission, Scope: request.Scope,
			Message: "consent was denied", Cause: cause,
		}
	}
	if !decision.Allow {
		s.auditDeny(request.Permission, request.Scope, "consent:deny")
		s.record(service, method, request.Permission, request.Scope, ServiceCodeDenied)
		cause := fmt.Errorf("%w: consent was denied", ErrPermissionNotGranted)
		return "", &ServiceError{
			Service: service, Method: method, Code: ServiceCodeDenied,
			Permission: request.Permission, Scope: request.Scope,
			Message: "consent was denied", Cause: cause,
		}
	}
	if decision.Persist {
		return domainplugin.GrantPersistencePersistent, nil
	}
	return domainplugin.GrantPersistenceSession, nil
}

// pickResource asks the host picker for one exact resource and converts the
// answer into the permission's resource family.
func (s *ServiceSession) pickResource(ctx context.Context, service, method string,
	request domainplugin.PickRequest) (domainplugin.PickedResource, error) {
	if s == nil || s.host == nil {
		return domainplugin.PickedResource{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeFault,
			Message: ErrServiceUnavailable.Error(), Cause: ErrServiceUnavailable,
		}
	}
	if s.host.picker == nil {
		s.record(service, method, request.Permission, domainplugin.Scope{}, ServiceCodeFault)
		return domainplugin.PickedResource{}, &ServiceError{
			Service: service, Method: method, Code: ServiceCodeFault,
			Permission: request.Permission,
			Message:    "no host resource picker is available",
			Cause:      ErrServiceUnavailable,
		}
	}
	request.Instance = string(s.subject)
	request.PluginID = s.ref.ID
	request.PluginName = s.ref.Name
	workCtx, cancelWork := s.workContext(ctx)
	defer cancelWork()
	promptCtx, cancel := context.WithTimeout(workCtx, s.host.limits.ConsentTimeout)
	defer cancel()
	picked, err := s.host.picker.PickResource(promptCtx, request)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			// A cancelled or timed-out picker is a denial. Nothing was picked,
			// so the audit names only the requested family and the non-secret
			// narrowing fields; no candidate path or command ever enters it.
			reason := "picker:cancel"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "picker:timeout"
			}
			scope := pickerScope(request)
			s.auditDeny(request.Permission, scope, reason)
			s.record(service, method, request.Permission, scope, ServiceCodeDenied)
			return domainplugin.PickedResource{}, &ServiceError{
				Service: service, Method: method, Code: ServiceCodeDenied,
				Permission: request.Permission, Scope: scope,
				Message: "the picker was cancelled",
				Cause:   fmt.Errorf("%w: picker cancelled", ErrPermissionNotGranted),
			}
		}
		return domainplugin.PickedResource{}, s.recordFailure(service, method, request.Permission,
			domainplugin.Scope{}, err)
	}
	return picked, nil
}

// pickerScope describes a pick request for a denial audit. The picker never
// returned a resource, so only the requested family and its non-secret Host or
// access narrowing are known.
func pickerScope(request domainplugin.PickRequest) domainplugin.Scope {
	scope := domainplugin.Scope{Kind: request.Kind, Access: request.Access}
	switch request.Kind {
	case domainplugin.ScopeHost, domainplugin.ScopeRemoteFiles, domainplugin.ScopeProcess:
		scope.Host = strings.TrimSpace(request.Host)
	}
	return scope
}

// scopeFromPick converts a picked resource into the exact descriptor for the
// requested resource family.
func scopeFromPick(kind domainplugin.ScopeKind,
	picked domainplugin.PickedResource, access string) (domainplugin.Scope, error) {
	scope := domainplugin.Scope{Kind: kind}
	switch kind {
	case domainplugin.ScopeHost:
		scope.Host = strings.TrimSpace(picked.Host)
	case domainplugin.ScopeFiles:
		scope.Path = strings.TrimSpace(picked.Path)
		scope.Access = access
		scope.Exact = picked.Exact
	case domainplugin.ScopeRemoteFiles:
		scope.Host = strings.TrimSpace(picked.Host)
		scope.Path = strings.TrimSpace(picked.Path)
		scope.Access = access
		scope.Exact = picked.Exact
	case domainplugin.ScopeProcess:
		scope.Host = strings.TrimSpace(picked.Host)
		scope.Program = strings.TrimSpace(picked.Program)
		scope.Digest = strings.TrimSpace(picked.Digest)
		scope.ArgPolicy = strings.TrimSpace(picked.ArgPolicy)
		scope.Arguments = append([]string(nil), picked.Arguments...)
	default:
		return domainplugin.Scope{}, fmt.Errorf("scope kind %q is not picked", kind)
	}
	if err := scope.Validate(); err != nil {
		return domainplugin.Scope{}, err
	}
	return scope, nil
}

// touchGrant records one successful use in memory and, when the grant store
// supports usage updates, in the install record too. A data path never fails
// because usage could not be persisted.
func (s *ServiceSession) touchGrant(grant domainplugin.PermissionGrant) {
	if s == nil || s.host == nil || grant.ID == "" {
		return
	}
	now := s.host.now()
	s.host.authority.Touch(s.subject, grant.ID, now)
	if store, ok := s.host.grantStore.(GrantUsageStore); ok {
		_ = store.TouchGrant(context.Background(), s.subject, grant.ID, now)
	}
}

// auditGrant records one grant creation with a closed reason. The scope is
// stored without process arguments so no secret can enter the audit log.
func (s *ServiceSession) auditGrant(permission domainplugin.Permission,
	scope domainplugin.Scope, grant domainplugin.PermissionGrant, reason string) {
	if s == nil || s.host == nil || s.host.audit == nil {
		return
	}
	s.host.audit.Record(domainplugin.AuditEvent{
		Time:       s.host.now().UTC(),
		Event:      domainplugin.AuditGrant,
		PluginID:   s.ref.ID,
		Source:     s.ref.Source,
		Version:    s.ref.Version,
		Permission: permission,
		Scope:      auditScopePointer(scope),
		Reason:     reason + ":" + grant.Persistence.String(),
	})
}

// auditDeny records one consent denial or timeout.
func (s *ServiceSession) auditDeny(permission domainplugin.Permission,
	scope domainplugin.Scope, reason string) {
	if s == nil || s.host == nil || s.host.audit == nil {
		return
	}
	s.host.audit.Record(domainplugin.AuditEvent{
		Time:       s.host.now().UTC(),
		Event:      domainplugin.AuditDeny,
		PluginID:   s.ref.ID,
		Source:     s.ref.Source,
		Version:    s.ref.Version,
		Permission: permission,
		Scope:      auditScopePointer(scope),
		Reason:     reason,
	})
}

// auditScopePointer returns a copy safe for the append-only log. Process
// arguments are omitted because they may contain secret material.
func auditScopePointer(scope domainplugin.Scope) *domainplugin.Scope {
	if scope.IsZero() {
		return nil
	}
	copy := scope
	copy.Arguments = nil
	return &copy
}

// revokeGrant closes every live resource tagged with one grant id: local
// files, network connections, terminal taps, event subscriptions, and secret
// leases. Handles issued under other grants stay usable, and a handle
// authorized by several grants stays live while one of them remains.
func (s *ServiceSession) revokeGrant(grantID string) {
	if s == nil || grantID == "" {
		return
	}
	s.mu.Lock()
	var fileHandles []Handle
	var fileResources []*localFileHandle
	for handle, file := range s.files {
		if file.readGrantID == grantID || file.writeGrantID == grantID {
			delete(s.files, handle)
			fileHandles = append(fileHandles, handle)
			fileResources = append(fileResources, file)
		}
	}
	var networkHandles []Handle
	var connections []*networkConnection
	for handle, conn := range s.network {
		revocation, found := conn.removeGrant(grantID)
		if !found {
			continue
		}
		// A connection stays live only while a remaining grant covers the
		// scope it currently requires. While an upgrade is in flight that is
		// the upgrade scope; otherwise it is the dial scope or, after a
		// committed upgrade, the upgrade scope. Removing one grant from a
		// connection whose other grant only covered a narrower old scope must
		// close it, not keep it alive on a stale authorization.
		if revocation.inFlight {
			if !s.grantIDsCoverLocked(revocation.upgradeScope,
				revocation.grantIDs, revocation.upgradeGrantIDs) {
				delete(s.network, handle)
				networkHandles = append(networkHandles, handle)
				connections = append(connections, conn)
			}
			continue
		}
		if revocation.fromCommitted &&
			!s.grantIDsCoverLocked(revocation.scope, revocation.grantIDs) {
			delete(s.network, handle)
			networkHandles = append(networkHandles, handle)
			connections = append(connections, conn)
		}
	}
	var terminalHandles []Handle
	var taps []*terminalTap
	for handle, tap := range s.terminals {
		if !tap.authorizedBy(grantID) {
			continue
		}
		// A tap authorized by several grants stays live while another covering
		// grant remains; only the last authorizing grant closes it.
		if tap.removeGrant(grantID) {
			delete(s.terminals, handle)
			terminalHandles = append(terminalHandles, handle)
			taps = append(taps, tap)
		}
	}
	var eventHandles []Handle
	var subscriptions []*eventSubscription
	for handle, subscription := range s.events {
		if !subscription.authorizedBy(grantID) {
			continue
		}
		if subscription.removeGrant(grantID) {
			delete(s.events, handle)
			eventHandles = append(eventHandles, handle)
			subscriptions = append(subscriptions, subscription)
		}
	}
	var leaseHandles []Handle
	var leases []*secretLease
	for handle, lease := range s.leases {
		if !lease.authorizedBy(grantID) {
			continue
		}
		if lease.removeGrant(grantID) {
			delete(s.leases, handle)
			leaseHandles = append(leaseHandles, handle)
			leases = append(leases, lease)
		}
	}
	// An Open that is still in flight is not in s.processes yet, so the live
	// sweep below cannot see it. Revoking its authorizing grant must cancel
	// the port call here; admission revalidates the same grant set under this
	// lock, so a stream returned after revocation is closed without a handle.
	for reservation := range s.pendingLaunches {
		if !containsGrantID(reservation.grantIDs, grantID) {
			continue
		}
		reservation.grantIDs = withoutGrantID(reservation.grantIDs, grantID)
		if s.processGrantIDsCoverLocked(reservation.scope, reservation.grantIDs) {
			continue
		}
		reservation.revoke()
		delete(s.pendingLaunches, reservation)
	}
	var processHandles []Handle
	var processes []*remoteProcess
	for handle, process := range s.processes {
		if !containsGrantID(process.grantIDs, grantID) {
			continue
		}
		process.grantIDs = withoutGrantID(process.grantIDs, grantID)
		// A process authorized by several grants stays live while another
		// covering grant remains; the last one terminates it.
		if s.processGrantIDsCoverLocked(process.scope, process.grantIDs) {
			continue
		}
		delete(s.processes, handle)
		processHandles = append(processHandles, handle)
		processes = append(processes, process)
	}
	handles := s.handles
	s.mu.Unlock()
	for index, handle := range fileHandles {
		if handles != nil {
			_ = handles.Release(handle)
		}
		fileResources[index].close()
	}
	for index, handle := range networkHandles {
		if handles != nil {
			_ = handles.Release(handle)
		}
		connections[index].close()
	}
	for index, handle := range terminalHandles {
		if handles != nil {
			_ = handles.Release(handle)
		}
		taps[index].close()
	}
	for index, handle := range eventHandles {
		if handles != nil {
			_ = handles.Release(handle)
		}
		subscriptions[index].close()
	}
	for index, handle := range leaseHandles {
		if handles != nil {
			_ = handles.Release(handle)
		}
		leases[index].clear()
	}
	for index, handle := range processHandles {
		if handles != nil {
			_ = handles.Release(handle)
		}
		processes[index].terminate("revoked")
	}
}

func containsGrantID(grantIDs []string, grantID string) bool {
	for _, id := range grantIDs {
		if id == grantID {
			return true
		}
	}
	return false
}

func withoutGrantID(grantIDs []string, grantID string) []string {
	out := grantIDs[:0]
	for _, id := range grantIDs {
		if id != grantID {
			out = append(out, id)
		}
	}
	return out
}
