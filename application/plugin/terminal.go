package plugin

import (
	"context"
	"strings"
	"sync"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// TerminalObserve opens a lossy, read-only output tap on one Session. The tap
// owns a bounded buffer; if the guest does not read fast enough, the oldest
// bytes are dropped and counted, never retained without limit. Observation
// grants no filesystem or network capability: it calls only the terminal port.
func (s *ServiceSession) TerminalObserve(sessionID string) (Handle, error) {
	if strings.TrimSpace(sessionID) == "" {
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, domainplugin.Scope{},
			workspaceInvalid("session id must not be empty"))
	}
	scope, grantIDs, providerCreated, err := s.checkTerminalSession(ServiceTerminal, "observe",
		domainplugin.PermissionTerminalObserve, sessionID)
	if err != nil {
		return 0, err
	}
	if s.host.terminalCatalog == nil {
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope, unavailableTerminal())
	}
	observation, err := s.host.terminalCatalog.Observe(context.Background(), sessionID)
	if err != nil {
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope, err)
	}
	tap := newTerminalTap(sessionID, grantIDs, providerCreated, observation,
		s.host.limits.TerminalQueueBytes)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		tap.close()
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope,
			workspaceInvalid("the plugin instance was closed while observing"))
	}
	if len(s.terminals) >= s.host.limits.TerminalObservations {
		s.mu.Unlock()
		tap.close()
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope,
			workspaceLimit("at most %d terminal observations per plugin instance",
				s.host.limits.TerminalObservations))
	}
	if s.handles == nil {
		s.mu.Unlock()
		tap.close()
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope,
			&workspaceFailure{Code: ServiceCodeFault, Problem: "handle table is not bound",
				Cause: ErrServiceUnavailable})
	}
	// A per-grant revocation can land while the slow host Observe call above
	// runs. Its sweep cannot see this tap yet, so re-resolve the authorizing
	// grants inside the same critical section that inserts the tap. A tap is
	// never inserted without a live grant, and the revoked grant can never
	// authorize data.
	grantIDs = s.liveTerminalGrantIDsLocked(
		domainplugin.PermissionTerminalObserve, sessionID, providerCreated)
	if len(grantIDs) == 0 {
		s.mu.Unlock()
		tap.close()
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope,
			revokedServiceError(ServiceTerminal, "observe", s.subject,
				domainplugin.PermissionTerminalObserve, scope,
				"the terminal observation grant was revoked while observing"))
	}
	tap.grantIDs = grantIDs
	handle, err := s.handles.Issue(tap)
	if err != nil {
		s.mu.Unlock()
		tap.close()
		return 0, s.recordFailure(ServiceTerminal, "observe",
			domainplugin.PermissionTerminalObserve, scope, err)
	}
	if s.terminals == nil {
		s.terminals = make(map[Handle]*terminalTap)
	}
	s.terminals[handle] = tap
	s.mu.Unlock()
	s.recordSuccess(ServiceTerminal, "observe", domainplugin.PermissionTerminalObserve, scope)
	return handle, nil
}

// TerminalRead drains up to limit buffered bytes from one observation. It
// blocks until output arrives, the tap closes, or ctx is cancelled. dropped is
// the cumulative number of bytes the bounded buffer discarded; closed reports
// that the tap reached its end and the next read has no more output.
func (s *ServiceSession) TerminalRead(ctx context.Context, handle Handle, limit int) ([]byte, uint64, bool, error) {
	tap, err := s.terminalTap(handle)
	if err != nil {
		return nil, 0, false, s.recordFailure(ServiceTerminal, "read",
			domainplugin.PermissionTerminalObserve, domainplugin.Scope{}, err)
	}
	// A tap must still be authorized at every read. The per-grant sweep closes
	// it atomically, but a read that raced that sweep must never observe data
	// under a grant that is already gone.
	if !s.terminalTapAuthorized(tap) {
		s.dropTerminalTap(handle, tap)
		return nil, 0, false, s.recordFailure(ServiceTerminal, "read",
			domainplugin.PermissionTerminalObserve, sessionScope(tap.sessionID),
			revokedServiceError(ServiceTerminal, "read", s.subject,
				domainplugin.PermissionTerminalObserve, sessionScope(tap.sessionID),
				"the terminal observation grant was revoked"))
	}
	if limit < 0 || limit > s.host.limits.TerminalQueueBytes {
		return nil, 0, false, s.recordFailure(ServiceTerminal, "read",
			domainplugin.PermissionTerminalObserve, sessionScope(tap.sessionID),
			workspaceLimit("read length must be between 0 and %d bytes", s.host.limits.TerminalQueueBytes))
	}
	if limit == 0 {
		limit = s.host.limits.TerminalQueueBytes
	}
	data, dropped, closed, err := tap.read(ctx, limit)
	if err != nil {
		return nil, dropped, closed, s.recordFailure(ServiceTerminal, "read",
			domainplugin.PermissionTerminalObserve, sessionScope(tap.sessionID), err)
	}
	s.recordSuccess(ServiceTerminal, "read", domainplugin.PermissionTerminalObserve,
		sessionScope(tap.sessionID))
	return data, dropped, closed, nil
}

// TerminalClose closes one observation tap and releases its handle.
func (s *ServiceSession) TerminalClose(handle Handle) error {
	s.mu.Lock()
	tap, ok := s.terminals[handle]
	var handles *HandleTable
	if ok {
		delete(s.terminals, handle)
		handles = s.handles
	}
	s.mu.Unlock()
	if !ok {
		return s.recordFailure(ServiceTerminal, "close", "", domainplugin.Scope{},
			workspaceInvalid("handle is not a terminal observation"))
	}
	if handles != nil {
		_ = handles.Release(handle)
	}
	tap.close()
	s.recordSuccess(ServiceTerminal, "close", "", domainplugin.Scope{})
	return nil
}

// TerminalWrite sends input to one Session. It requires the exact
// terminal.write session scope; observation read access never implies input.
func (s *ServiceSession) TerminalWrite(sessionID string, data []byte) error {
	if strings.TrimSpace(sessionID) == "" {
		return s.recordFailure(ServiceTerminal, "write",
			domainplugin.PermissionTerminalWrite, domainplugin.Scope{},
			workspaceInvalid("session id must not be empty"))
	}
	if len(data) > s.host.limits.FileChunkBytes {
		return s.recordFailure(ServiceTerminal, "write",
			domainplugin.PermissionTerminalWrite, sessionScope(sessionID),
			workspaceLimit("write length must not exceed %d bytes", s.host.limits.FileChunkBytes))
	}
	scope := sessionScope(sessionID)
	if err := s.check(ServiceTerminal, "write", domainplugin.PermissionTerminalWrite, scope); err != nil {
		return err
	}
	if s.host.terminalCatalog == nil {
		return s.recordFailure(ServiceTerminal, "write",
			domainplugin.PermissionTerminalWrite, scope, unavailableTerminal())
	}
	if err := s.host.terminalCatalog.Write(context.Background(), sessionID, data); err != nil {
		return s.recordFailure(ServiceTerminal, "write",
			domainplugin.PermissionTerminalWrite, scope, err)
	}
	s.recordSuccess(ServiceTerminal, "write", domainplugin.PermissionTerminalWrite, scope)
	return nil
}

// TerminalInfo returns one Session's title, size, and cursor metadata. It
// requires the separate terminal.info session scope.
func (s *ServiceSession) TerminalInfo(sessionID string) (TerminalInfo, error) {
	if strings.TrimSpace(sessionID) == "" {
		return TerminalInfo{}, s.recordFailure(ServiceTerminal, "info",
			domainplugin.PermissionTerminalInfo, domainplugin.Scope{},
			workspaceInvalid("session id must not be empty"))
	}
	scope := sessionScope(sessionID)
	if err := s.check(ServiceTerminal, "info", domainplugin.PermissionTerminalInfo, scope); err != nil {
		return TerminalInfo{}, err
	}
	if s.host.terminalCatalog == nil {
		return TerminalInfo{}, s.recordFailure(ServiceTerminal, "info",
			domainplugin.PermissionTerminalInfo, scope, unavailableTerminal())
	}
	info, ok, err := s.host.terminalCatalog.Info(context.Background(), sessionID)
	if err != nil {
		return TerminalInfo{}, s.recordFailure(ServiceTerminal, "info",
			domainplugin.PermissionTerminalInfo, scope, err)
	}
	if !ok {
		return TerminalInfo{}, s.recordFailure(ServiceTerminal, "info",
			domainplugin.PermissionTerminalInfo, scope, workspaceNotFound("session does not exist"))
	}
	s.recordSuccess(ServiceTerminal, "info", domainplugin.PermissionTerminalInfo, scope)
	return info, nil
}

// checkTerminalSession authorizes one Session for a terminal operation. A
// Session created by the calling plugin's connection provider needs no
// per-session grant; every other Session must be named by the exact scope.
// The returned grant ids are every active grant that authorizes the Session,
// so revoking one grant closes only the taps it exclusively authorized.
func (s *ServiceSession) checkTerminalSession(service, method string,
	permission domainplugin.Permission, sessionID string) (domainplugin.Scope, []string, bool, error) {
	grant, err := s.requireGrant(service, method, permission)
	if err != nil {
		return domainplugin.Scope{}, nil, false, err
	}
	if s.host.sessionCatalog != nil {
		session, ok, err := s.host.sessionCatalog.Get(context.Background(), sessionID)
		if err != nil {
			return domainplugin.Scope{}, nil, false, s.recordFailure(service, method, permission,
				sessionScope(sessionID), err)
		}
		if !ok {
			return domainplugin.Scope{}, nil, false, s.recordFailure(service, method, permission,
				sessionScope(sessionID), workspaceNotFound("session does not exist"))
		}
		if session.ProviderCreatedBy != "" && session.ProviderCreatedBy == s.ref.ID {
			return grant.Scope, s.activeGrantIDs(permission), true, nil
		}
	}
	scope := sessionScope(sessionID)
	if err := s.check(service, method, permission, scope); err != nil {
		return domainplugin.Scope{}, nil, false, err
	}
	grantIDs, err := s.requireCoveringGrantIDs(service, method, permission, scope)
	if err != nil {
		return domainplugin.Scope{}, nil, false, err
	}
	return scope, grantIDs, false, nil
}

// liveTerminalGrantIDsLocked re-resolves the grants that authorize one
// terminal operation. The caller holds s.mu, so the per-grant revocation sweep
// cannot interleave between this check and the tap insertion it guards.
func (s *ServiceSession) liveTerminalGrantIDsLocked(permission domainplugin.Permission,
	sessionID string, providerCreated bool) []string {
	if providerCreated {
		return s.activeGrantIDs(permission)
	}
	return s.coveringGrantIDs(permission, sessionScope(sessionID))
}

// terminalTapAuthorized reports whether at least one grant that authorized the
// tap is still present. A pending grant never authorizes data.
func (s *ServiceSession) terminalTapAuthorized(tap *terminalTap) bool {
	if s == nil || tap == nil {
		return false
	}
	s.mu.Lock()
	grantIDs := append([]string(nil), tap.grantIDs...)
	s.mu.Unlock()
	if len(grantIDs) == 0 || s.host == nil || s.host.authority == nil {
		return false
	}
	for _, grantID := range grantIDs {
		grant, ok := s.host.authority.GrantByID(s.subject, grantID)
		if !ok || grant.Pending || grant.Permission != domainplugin.PermissionTerminalObserve {
			continue
		}
		return true
	}
	return false
}

// dropTerminalTap removes one revoked tap from the handle table and closes its
// host observation. A tap a concurrent sweep already removed is left alone.
func (s *ServiceSession) dropTerminalTap(handle Handle, tap *terminalTap) {
	if s == nil || tap == nil {
		return
	}
	s.mu.Lock()
	current, ok := s.terminals[handle]
	if !ok || current != tap {
		s.mu.Unlock()
		return
	}
	delete(s.terminals, handle)
	handles := s.handles
	s.mu.Unlock()
	if handles != nil {
		_ = handles.Release(handle)
	}
	tap.close()
}

// activeGrantIDs lists every active grant id for one permission. A
// provider-created Session needs no per-session scope, so any active grant of
// the permission authorizes a tap on it.
func (s *ServiceSession) activeGrantIDs(permission domainplugin.Permission) []string {
	grants := s.host.authority.GrantsFor(s.subject, permission)
	ids := make([]string, 0, len(grants))
	for _, grant := range grants {
		if !grant.Pending {
			ids = append(ids, grant.ID)
		}
	}
	return ids
}

// coveringGrantIDs lists every active grant whose scope covers the required
// resource. The tap it authorizes stays live while at least one remains.
func (s *ServiceSession) coveringGrantIDs(permission domainplugin.Permission,
	required domainplugin.Scope) []string {
	grants := s.host.authority.GrantsFor(s.subject, permission)
	ids := make([]string, 0, len(grants))
	for _, grant := range grants {
		if !grant.Pending && grant.Scope.Covers(required) {
			ids = append(ids, grant.ID)
		}
	}
	return ids
}

func (s *ServiceSession) terminalTap(handle Handle) (*terminalTap, error) {
	if s == nil {
		return nil, workspaceInvalid("service session is closed")
	}
	s.mu.Lock()
	tap, ok := s.terminals[handle]
	s.mu.Unlock()
	if !ok {
		return nil, workspaceInvalid("handle is not a terminal observation")
	}
	return tap, nil
}

func unavailableTerminal() error {
	return &workspaceFailure{Code: ServiceCodeFault,
		Problem: "terminal port is not configured", Cause: ErrServiceUnavailable}
}

// terminalTap is one bounded lossy read-only output buffer. A pump goroutine
// drains the host observation so a slow guest drops old bytes instead of
// applying backpressure that would stall the Session.
type terminalTap struct {
	sessionID   string
	observation TerminalObservation
	limit       int

	// grantIDs names every active grant that authorized this tap. It is
	// guarded by the owning ServiceSession mutex, which serializes the
	// per-grant revocation sweep with tap creation.
	grantIDs        []string
	providerCreated bool

	mu      sync.Mutex
	buffer  []byte
	dropped uint64
	closed  bool
	notify  chan struct{}
	done    chan struct{}
	once    sync.Once
}

func newTerminalTap(sessionID string, grantIDs []string, providerCreated bool,
	observation TerminalObservation, limit int) *terminalTap {
	tap := &terminalTap{
		sessionID:       sessionID,
		observation:     observation,
		limit:           limit,
		grantIDs:        grantIDs,
		providerCreated: providerCreated,
		notify:          make(chan struct{}, 1),
		done:            make(chan struct{}),
	}
	go tap.pump()
	return tap
}

// authorizedBy reports whether one grant authorized this tap. The caller holds
// the ServiceSession mutex.
func (t *terminalTap) authorizedBy(grantID string) bool {
	for _, id := range t.grantIDs {
		if id == grantID {
			return true
		}
	}
	return false
}

// removeGrant forgets one authorizing grant and reports whether no grant
// authorizes the tap anymore. The caller holds the ServiceSession mutex.
func (t *terminalTap) removeGrant(grantID string) bool {
	kept := t.grantIDs[:0]
	for _, id := range t.grantIDs {
		if id != grantID {
			kept = append(kept, id)
		}
	}
	t.grantIDs = kept
	return len(t.grantIDs) == 0
}

func (t *terminalTap) pump() {
	buffer := make([]byte, 4096)
	for {
		n, err := t.observation.Read(context.Background(), buffer)
		if n > 0 {
			t.push(buffer[:n])
		}
		if err != nil {
			// io.EOF is the normal end of an observation; any other error also
			// ends the tap, because a terminal stream cannot be resumed after a
			// host-side read failure.
			t.markClosed()
			return
		}
	}
}

func (t *terminalTap) push(data []byte) {
	if len(data) == 0 {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.buffer = append(t.buffer, data...)
	if overflow := len(t.buffer) - t.limit; overflow > 0 {
		copy(t.buffer, t.buffer[overflow:])
		t.buffer = t.buffer[:len(t.buffer)-overflow]
		t.dropped += uint64(overflow)
	}
	t.mu.Unlock()
	select {
	case t.notify <- struct{}{}:
	default:
	}
}

func (t *terminalTap) markClosed() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	close(t.done)
}

func (t *terminalTap) read(ctx context.Context, limit int) ([]byte, uint64, bool, error) {
	for {
		t.mu.Lock()
		if len(t.buffer) > 0 {
			n := limit
			if n > len(t.buffer) {
				n = len(t.buffer)
			}
			data := make([]byte, n)
			copy(data, t.buffer[:n])
			t.buffer = t.buffer[n:]
			dropped := t.dropped
			t.mu.Unlock()
			return data, dropped, false, nil
		}
		closed := t.closed
		dropped := t.dropped
		t.mu.Unlock()
		if closed {
			return nil, dropped, true, nil
		}
		select {
		case <-ctx.Done():
			return nil, dropped, false, ctx.Err()
		case <-t.done:
			// Loop once more to drain a final buffered chunk before reporting
			// closed; the next iteration returns any remaining bytes first.
		case <-t.notify:
		}
	}
}

func (t *terminalTap) close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		t.markClosed()
		_ = t.observation.Close()
	})
}
