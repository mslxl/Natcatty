package plugin

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

func newReservationTestSession(t *testing.T) *ServiceSession {
	t.Helper()
	host := NewHostServices(ServiceDeps{})
	t.Cleanup(host.CloseAll)
	ref := PluginRef{
		ID: "acme.reservations", Name: "Acme Reservations",
		Version: "1.0.0", Source: domainplugin.SourceLocalFile,
	}
	session := host.Open(ref, domainplugin.NewFiberID("installed", ref.ID, 1), nil)
	if session == nil {
		t.Fatal("opening the reservation test session failed")
	}
	session.BindHandles(NewHandleTable(MaxHandles))
	return session
}

func pendingProcessCounts(session *ServiceSession) (total, host int) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.pendingProcess, session.pendingProcessHost["host-a"]
}

func reservationIsReleased(session *ServiceSession, reservation *processReservation) bool {
	session.mu.Lock()
	defer session.mu.Unlock()
	return reservation.released
}

// TestRevocationConsumesPendingReservations proves a revocation marks every
// captured reservation released under the same lock that resets the counters.
// A late old-epoch releaseReservation or admitProcess is then a no-op and can
// never decrement the pending count of a reservation admitted in the new
// epoch. The loop runs 150 iterations so the ordering is exercised under -race.
func TestRevocationConsumesPendingReservations(t *testing.T) {
	session := newReservationTestSession(t)
	ctx := context.Background()
	scope := domainplugin.Scope{
		Kind: domainplugin.ScopeProcess, Host: "host-a",
		Program: "bin/agent", Digest: "sha256:" + "0" + "0",
		ArgPolicy: domainplugin.ArgPolicyAny,
	}
	const iterations = 150
	for iteration := 0; iteration < iterations; iteration++ {
		old, ok := session.reserveProcess(ctx, "host-a", scope, []string{"grant-old"})
		if !ok {
			t.Fatalf("iteration %d: reserveProcess before revocation was refused", iteration)
		}
		session.revokeHandles()
		if !reservationIsReleased(session, old) {
			t.Fatalf("iteration %d: revocation left the reservation unreleased", iteration)
		}

		fresh, ok := session.reserveProcess(ctx, "host-a", scope, []string{"grant-fresh"})
		if !ok {
			t.Fatalf("iteration %d: reserveProcess after revocation was refused", iteration)
		}
		if total, host := pendingProcessCounts(session); total != 1 || host != 1 {
			t.Fatalf("iteration %d: fresh pending counts = %d/%d, want 1/1",
				iteration, total, host)
		}

		// Both late old-epoch callbacks must consume the stale reservation
		// without touching the live new-epoch pending slot. Call admission first
		// so the epoch check in admitProcess is exercised independently of the
		// released marker that releaseReservation sets.
		session.admitProcess(&remoteProcess{host: "host-a"}, old)
		if total, host := pendingProcessCounts(session); total != 1 || host != 1 {
			t.Fatalf("iteration %d: late old admission changed fresh pending counts to %d/%d, want 1/1",
				iteration, total, host)
		}
		session.releaseReservation(old)
		if total, host := pendingProcessCounts(session); total != 1 || host != 1 {
			t.Fatalf("iteration %d: late old release changed fresh pending counts to %d/%d, want 1/1",
				iteration, total, host)
		}

		session.releaseReservation(fresh)
		if total, host := pendingProcessCounts(session); total != 0 || host != 0 {
			t.Fatalf("iteration %d: released pending counts = %d/%d, want 0/0",
				iteration, total, host)
		}
		// Repeated stale callbacks must also leave the counters non-negative.
		session.releaseReservation(old)
		session.admitProcess(&remoteProcess{host: "host-a"}, old)
		if total, host := pendingProcessCounts(session); total < 0 || host < 0 {
			t.Fatalf("iteration %d: pending counts went negative: %d/%d",
				iteration, total, host)
		}
	}
}

// inertRemoteStream is an opened remote process whose output stays empty. The
// launch test only needs the stream to stay live until Close or ExitCode is
// observed.
type inertRemoteStream struct {
	closed    chan struct{}
	closeOnce sync.Once
}

func newInertRemoteStream() *inertRemoteStream {
	return &inertRemoteStream{closed: make(chan struct{})}
}

func (s *inertRemoteStream) Read([]byte) (int, error) {
	<-s.closed
	return 0, io.EOF
}

func (s *inertRemoteStream) Write(data []byte) (int, error) {
	return len(data), nil
}

func (s *inertRemoteStream) Stderr() io.Reader { return nil }

func (s *inertRemoteStream) CloseWrite() error { return nil }

func (s *inertRemoteStream) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func (s *inertRemoteStream) ExitCode() (int, bool) {
	<-s.closed
	return 0, false
}

// queuedOpenGate holds one armed Open until the test releases it. The port
// deliberately ignores the Open context so the transport can return after the
// reservation was revoked and the epoch was reset, which is the late-callback
// ordering under test.
type queuedOpenGate struct {
	entered chan struct{}
	release chan struct{}
	stream  *inertRemoteStream
}

// queuedOpenPort returns one armed gate per Open. An unarmed Open fails
// immediately, so a launch that wrongly gets past the pending quota cannot
// hang the test.
type queuedOpenPort struct {
	mu    sync.Mutex
	gates []*queuedOpenGate
	opens int
}

func (p *queuedOpenPort) arm() *queuedOpenGate {
	gate := &queuedOpenGate{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		stream:  newInertRemoteStream(),
	}
	p.mu.Lock()
	p.gates = append(p.gates, gate)
	p.mu.Unlock()
	return gate
}

func (p *queuedOpenPort) openCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opens
}

func (p *queuedOpenPort) Upload(_ context.Context, _ string, content io.Reader,
	_ int64, digest string) (RemoteArtifact, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return RemoteArtifact{}, err
	}
	return RemoteArtifact{Path: "/remote/" + digest}, nil
}

func (p *queuedOpenPort) Open(_ context.Context,
	_ RemoteProcessSpec) (RemoteProcessStream, error) {
	p.mu.Lock()
	p.opens++
	if len(p.gates) == 0 {
		p.mu.Unlock()
		return nil, errors.New("remote process opened without an armed gate")
	}
	gate := p.gates[0]
	p.gates = p.gates[1:]
	p.mu.Unlock()
	close(gate.entered)
	<-gate.release
	return gate.stream, nil
}

func onlyPendingReservation(t *testing.T,
	session *ServiceSession) *processReservation {
	t.Helper()
	session.mu.Lock()
	defer session.mu.Unlock()
	if len(session.pendingLaunches) != 1 {
		t.Fatalf("pending launches = %d, want 1", len(session.pendingLaunches))
	}
	for reservation := range session.pendingLaunches {
		return reservation
	}
	t.Fatal("pending launch map had no reservation")
	return nil
}

func waitForGateEntered(t *testing.T, gate *queuedOpenGate,
	iteration int, label string) {
	t.Helper()
	select {
	case <-gate.entered:
	case <-time.After(3 * time.Second):
		t.Fatalf("iteration %d: launch %s never reached the remote Open", iteration, label)
	}
}

func waitForReservationConsumed(t *testing.T, session *ServiceSession,
	reservation *processReservation, iteration int, label string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !reservationIsReleased(session, reservation) {
		if time.Now().After(deadline) {
			t.Fatalf("iteration %d: late launch %s was never consumed", iteration, label)
		}
		time.Sleep(time.Millisecond)
	}
}

type internalLaunchResult struct {
	handle Handle
	err    error
}

func awaitInternalLaunch(t *testing.T, done <-chan internalLaunchResult,
	iteration int, label string) internalLaunchResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(3 * time.Second):
		t.Fatalf("iteration %d: launch %s did not return", iteration, label)
		return internalLaunchResult{}
	}
}

// TestRemoteProcessLateReleaseAfterGrantAndEpochRevocationCannotStealSlot
// reproduces the round-four quota defect: a pending reservation is removed from
// pendingLaunches by a per-grant revocation but is not marked released; a
// permission-wide epoch reset then cannot see it and resets the counters. A
// fresh-epoch launch takes the only slot, and the old Open's late teardown must
// not decrement that fresh pending count. This launch-level regression drives
// releaseReservation through the real finishLateProcessOpen path; the direct
// admitProcess epoch guard is covered by
// TestEpochResetConsumesGrantRevokedPendingReservations. The test loops 150
// times so the interleaving runs repeatedly under -race.
func TestRemoteProcessLateReleaseAfterGrantAndEpochRevocationCannotStealSlot(t *testing.T) {
	limits := ServiceLimits{
		ProcessConcurrency:     1,
		ProcessHostConcurrency: 1,
	}
	port := &queuedOpenPort{}
	authority := NewAuthority()
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	host := NewHostServices(ServiceDeps{
		Authority:     authority,
		RemoteProcess: port,
		Limits:        limits,
		Now:           func() time.Time { return now },
	})
	t.Cleanup(host.CloseAll)
	ref := PluginRef{
		ID: "acme.pending", Name: "Acme Pending",
		Version: "1.0.0", Source: domainplugin.SourceLocalFile,
	}
	session := host.Open(ref, domainplugin.NewFiberID("installed", ref.ID, 1), nil)
	if session == nil {
		t.Fatal("opening the pending-launch test session failed")
	}
	session.BindHandles(NewHandleTable(MaxHandles))
	subject := SubjectForRef(ref)
	digest := strings.Repeat("ab", 32)
	scope := domainplugin.Scope{
		Kind: domainplugin.ScopeProcess, Host: "host-a",
		Program: "bin/agent", Digest: digest,
		ArgPolicy: domainplugin.ArgPolicyAny,
	}
	grantProcess := func() domainplugin.PermissionGrant {
		return authority.AddGrant(subject, domainplugin.PermissionGrant{
			Permission:  domainplugin.PermissionHostsProcess,
			Scope:       scope,
			Persistence: domainplugin.GrantPersistenceSession,
			Origin:      domainplugin.GrantOriginConsent,
			GrantedAt:   now,
		})
	}
	cacheArtifact := func(t *testing.T) string {
		t.Helper()
		host.dropArtifacts(ref.ID)
		token, err := newArtifactToken()
		if err != nil {
			t.Fatalf("new artifact token: %v", err)
		}
		cached, err := host.cacheArtifact(&cachedArtifact{
			Token: token, PluginID: ref.ID, Host: scope.Host,
			Program: scope.Program, Digest: scope.Digest,
			Path: "/remote/" + token, Size: 1, Scope: scope,
			Source: ref.Source, Version: ref.Version,
		})
		if err != nil {
			t.Fatalf("cache artifact: %v", err)
		}
		return cached.Token
	}
	launchSpec := func(token string) ProcessLaunchSpec {
		return ProcessLaunchSpec{Host: scope.Host, Artifact: token}
	}
	startLaunch := func(token string) <-chan internalLaunchResult {
		done := make(chan internalLaunchResult, 1)
		go func() {
			handle, err := session.HostsProcessLaunch(context.Background(), launchSpec(token))
			done <- internalLaunchResult{handle: handle, err: err}
		}()
		return done
	}

	const iterations = 150
	for iteration := 0; iteration < iterations; iteration++ {
		oldGrant := grantProcess()
		oldToken := cacheArtifact(t)
		oldGate := port.arm()
		oldDone := startLaunch(oldToken)
		waitForGateEntered(t, oldGate, iteration, "A")
		oldReservation := onlyPendingReservation(t, session)

		if _, ok := authority.RevokeGrant(subject, oldGrant.ID); !ok {
			t.Fatalf("iteration %d: per-grant revocation did not remove the old grant", iteration)
		}
		// Per-grant revocation removes the reservation from the map but leaves
		// its pending accounting in place while the Open is still in flight.
		session.mu.Lock()
		_, stillPending := session.pendingLaunches[oldReservation]
		session.mu.Unlock()
		if stillPending {
			t.Fatalf("iteration %d: per-grant revocation kept the reservation in pendingLaunches", iteration)
		}
		if total, hostCount := pendingProcessCounts(session); total != 1 || hostCount != 1 {
			t.Fatalf("iteration %d: pending counts after per-grant revocation = %d/%d, want 1/1",
				iteration, total, hostCount)
		}
		oldResult := awaitInternalLaunch(t, oldDone, iteration, "A")
		if oldResult.err == nil {
			t.Fatalf("iteration %d: revoking the launch grant did not fail the launch", iteration)
		}

		// The permission-wide revocation advances the epoch and resets the
		// counters. The removed reservation is invisible to that sweep.
		authority.Revoke(subject, domainplugin.PermissionHostsProcess)

		grantProcess()
		freshToken := cacheArtifact(t)
		freshGate := port.arm()
		freshDone := startLaunch(freshToken)
		waitForGateEntered(t, freshGate, iteration, "B")
		if total, hostCount := pendingProcessCounts(session); total != 1 || hostCount != 1 {
			t.Fatalf("iteration %d: fresh pending counts = %d/%d, want 1/1",
				iteration, total, hostCount)
		}

		// The old Open now returns after the epoch reset. Its late teardown
		// must consume the old reservation without touching the fresh count.
		close(oldGate.release)
		waitForReservationConsumed(t, session, oldReservation, iteration, "A")
		if total, hostCount := pendingProcessCounts(session); total != 1 || hostCount != 1 {
			t.Fatalf("iteration %d: late old teardown changed fresh pending counts to %d/%d, want 1/1",
				iteration, total, hostCount)
		}

		// With the pending slot intact this launch is refused before the port.
		before := port.openCount()
		if _, err := session.HostsProcessLaunch(context.Background(),
			launchSpec(freshToken)); err == nil {
			t.Fatalf("iteration %d: third launch started while the only slot was pending", iteration)
		} else {
			var service *ServiceError
			if !errors.As(err, &service) || service.Code != ServiceCodeLimit {
				t.Fatalf("iteration %d: third launch error = %v, want typed limit", iteration, err)
			}
		}
		if after := port.openCount(); after != before {
			t.Fatalf("iteration %d: third launch reached the remote port (%d opens, want %d)",
				iteration, after, before)
		}

		close(freshGate.release)
		freshResult := awaitInternalLaunch(t, freshDone, iteration, "B")
		if freshResult.err != nil {
			t.Fatalf("iteration %d: fresh launch failed: %v", iteration, freshResult.err)
		}
		if total, hostCount := pendingProcessCounts(session); total != 0 || hostCount != 0 {
			t.Fatalf("iteration %d: admitted pending counts = %d/%d, want 0/0",
				iteration, total, hostCount)
		}
		if err := session.HostsProcessClose(freshResult.handle); err != nil {
			t.Fatalf("iteration %d: close fresh process: %v", iteration, err)
		}
		if total, hostCount := processRunningCounts(session); total != 0 || hostCount != 0 {
			t.Fatalf("iteration %d: running process counts = %d/%d, want 0/0",
				iteration, total, hostCount)
		}

		// Clear the fresh grant and its artifact so the next iteration starts
		// from an empty epoch and cache.
		authority.Revoke(subject, domainplugin.PermissionHostsProcess)
	}
}

func processRunningCounts(session *ServiceSession) (total, host int) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.processRunning, session.processHostRunning["host-a"]
}

// TestEpochResetConsumesGrantRevokedPendingReservations isolates the state the
// round-four defect leaves behind: a per-grant revocation removed the
// reservation from pendingLaunches without marking it released, so a later
// epoch reset cannot see it. Both late callbacks must notice the epoch mismatch
// before any decrement and consume the stale reservation instead of the fresh
// pending slot. Each callback runs 150 iterations so the assertions execute
// repeatedly under -race.
func TestEpochResetConsumesGrantRevokedPendingReservations(t *testing.T) {
	for _, callback := range []string{"admit", "release"} {
		t.Run(callback, func(t *testing.T) {
			session := newReservationTestSession(t)
			ctx := context.Background()
			scope := domainplugin.Scope{
				Kind: domainplugin.ScopeProcess, Host: "host-a",
				Program: "bin/agent", Digest: strings.Repeat("cd", 32),
				ArgPolicy: domainplugin.ArgPolicyAny,
			}
			const iterations = 150
			for iteration := 0; iteration < iterations; iteration++ {
				old, ok := session.reserveProcess(ctx, "host-a", scope, []string{"grant-old"})
				if !ok {
					t.Fatalf("iteration %d: reserveProcess before revocation was refused", iteration)
				}
				// Match revokeGrant: remove the in-flight reservation without
				// marking it released.
				session.mu.Lock()
				delete(session.pendingLaunches, old)
				session.mu.Unlock()

				session.revokeHandles()
				if reservationIsReleased(session, old) {
					t.Fatalf("iteration %d: removed reservation was unexpectedly marked released", iteration)
				}
				fresh, ok := session.reserveProcess(ctx, "host-a", scope, []string{"grant-fresh"})
				if !ok {
					t.Fatalf("iteration %d: reserveProcess after revocation was refused", iteration)
				}
				if total, host := pendingProcessCounts(session); total != 1 || host != 1 {
					t.Fatalf("iteration %d: fresh pending counts = %d/%d, want 1/1",
						iteration, total, host)
				}

				if callback == "admit" {
					session.admitProcess(&remoteProcess{host: "host-a"}, old)
				} else {
					session.releaseReservation(old)
				}
				if total, host := pendingProcessCounts(session); total != 1 || host != 1 {
					t.Fatalf("iteration %d: late old %s changed fresh pending counts to %d/%d, want 1/1",
						iteration, callback, total, host)
				}

				session.releaseReservation(fresh)
				if total, host := pendingProcessCounts(session); total != 0 || host != 0 {
					t.Fatalf("iteration %d: released pending counts = %d/%d, want 0/0",
						iteration, total, host)
				}
				if callback == "admit" {
					session.admitProcess(&remoteProcess{host: "host-a"}, old)
				} else {
					session.releaseReservation(old)
				}
				if total, host := pendingProcessCounts(session); total < 0 || host < 0 {
					t.Fatalf("iteration %d: pending counts went negative: %d/%d",
						iteration, total, host)
				}
			}
		})
	}
}
