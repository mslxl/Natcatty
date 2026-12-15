package plugin_test

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	"github.com/mslxl/natcatty/application/plugin/fake"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// consentStub records every host-rendered consent request and answers with one
// fixed decision. It never blocks, so a data-path test can prove the prompt was
// not reached.
type consentStub struct {
	mu       sync.Mutex
	requests []domainplugin.ConsentRequest
	decision domainplugin.ConsentDecision
}

func (s *consentStub) ConfirmConsent(ctx context.Context,
	request domainplugin.ConsentRequest) (domainplugin.ConsentDecision, error) {
	if err := ctx.Err(); err != nil {
		return domainplugin.ConsentDecision{}, err
	}
	s.mu.Lock()
	s.requests = append(s.requests, request)
	decision := s.decision
	s.mu.Unlock()
	return decision, nil
}

func (s *consentStub) snapshot() []domainplugin.ConsentRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domainplugin.ConsentRequest(nil), s.requests...)
}

// pickerStub returns one queued resource per call. When concurrent is
// non-zero, the first concurrent calls wait for each other so two real pickers
// overlap instead of completing in sequence.
type pickerStub struct {
	mu         sync.Mutex
	calls      int
	picked     []domainplugin.PickedResource
	concurrent int
	release    chan struct{}
	released   bool
	requests   []domainplugin.PickRequest
}

func (s *pickerStub) PickResource(ctx context.Context,
	request domainplugin.PickRequest) (domainplugin.PickedResource, error) {
	s.mu.Lock()
	index := s.calls
	s.calls++
	s.requests = append(s.requests, request)
	if s.concurrent > 0 && s.calls >= s.concurrent && !s.released {
		s.released = true
		close(s.release)
	}
	release := s.release
	s.mu.Unlock()
	if s.concurrent > 0 {
		select {
		case <-release:
		case <-ctx.Done():
			return domainplugin.PickedResource{}, ctx.Err()
		}
	}
	if index >= len(s.picked) {
		return domainplugin.PickedResource{}, errors.New("picker has no queued resource")
	}
	return s.picked[index], nil
}

type multiGrantFixture struct {
	host      *appplugin.HostServices
	session   *appplugin.ServiceSession
	authority *appplugin.Authority
	audit     *recordingAudit
	ref       appplugin.PluginRef
	hosts     *appplugin.MemoryHostCatalog
	network   *appplugin.MemoryNetworkBroker
	remote    *appplugin.MemoryRemoteFiles
	consent   *consentStub
	picker    *pickerStub
	now       time.Time
}

func newMultiGrantFixture(t *testing.T, hosts ...appplugin.HostSummary) *multiGrantFixture {
	t.Helper()
	return newMultiGrantFixtureWith(t, nil, hosts...)
}

func newMultiGrantFixtureWith(t *testing.T, customize func(*appplugin.ServiceDeps),
	hosts ...appplugin.HostSummary) *multiGrantFixture {
	t.Helper()
	now := time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC)
	audit := &recordingAudit{}
	authority := appplugin.NewAuthority()
	ref := appplugin.PluginRef{
		ID: "acme.multi", Name: "Acme Multi", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	fiber := domainplugin.NewFiberID("installed", ref.ID, 1)
	hostsCatalog := appplugin.NewMemoryHostCatalog(hosts...)
	network := &appplugin.MemoryNetworkBroker{Addresses: map[string][]netip.Addr{}}
	remote := appplugin.NewMemoryRemoteFiles()
	consent := &consentStub{decision: domainplugin.ConsentDecision{Allow: true}}
	picker := &pickerStub{release: make(chan struct{})}
	deps := appplugin.ServiceDeps{
		Authority:   authority,
		Audit:       audit,
		Now:         func() time.Time { return now },
		Hosts:       hostsCatalog,
		Network:     network,
		RemoteFiles: remote,
		Consent:     consent,
		Picker:      picker,
		Limits:      appplugin.DefaultServiceLimits(),
	}
	if customize != nil {
		customize(&deps)
	}
	host := appplugin.NewHostServices(deps)
	session := host.Open(ref, fiber, nil)
	session.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	t.Cleanup(func() { host.CloseAll() })
	return &multiGrantFixture{
		host: host, session: session, authority: authority, audit: audit,
		ref: ref, hosts: hostsCatalog, network: network, remote: remote,
		consent: consent, picker: picker, now: now,
	}
}

func (f *multiGrantFixture) subject() appplugin.AuthoritySubject {
	return appplugin.SubjectForRef(f.ref)
}

func (f *multiGrantFixture) grant(permission domainplugin.Permission,
	scope domainplugin.Scope) domainplugin.PermissionGrant {
	return f.authority.AddGrant(f.subject(), domainplugin.PermissionGrant{
		Permission:  permission,
		Scope:       scope,
		Persistence: domainplugin.GrantPersistenceSession,
		Origin:      domainplugin.GrantOriginConsent,
		GrantedAt:   f.now,
	})
}

func canonicalDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp dir: %v", err)
	}
	return dir
}

func TestHostsListIteratesEveryHostGrant(t *testing.T) {
	fixture := newMultiGrantFixture(t,
		appplugin.HostSummary{ID: "host-a", Label: "A"},
		appplugin.HostSummary{ID: "host-b", Label: "B"},
		appplugin.HostSummary{ID: "host-c", Label: "C"},
	)
	fixture.grant(domainplugin.PermissionHostsRead, domainplugin.Scope{
		Kind: domainplugin.ScopeHost, Host: "host-a",
	})
	fixture.grant(domainplugin.PermissionHostsRead, domainplugin.Scope{
		Kind: domainplugin.ScopeHost, Host: "host-b",
	})
	list, err := fixture.session.HostsList()
	if err != nil {
		t.Fatalf("HostsList: %v", err)
	}
	if len(list) != 2 || list[0].ID != "host-a" || list[1].ID != "host-b" {
		t.Fatalf("HostsList = %+v, want host-a and host-b", list)
	}
}

func TestTwoEndpointGrantsAreUsableConcurrently(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	fixture.network.Addresses["one.example"] = []netip.Addr{netip.MustParseAddr("10.0.0.1")}
	fixture.network.Addresses["two.example"] = []netip.Addr{netip.MustParseAddr("10.0.0.2")}
	var socketsMu sync.Mutex
	var sockets []*testSocket
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		socket := newTestSocket("")
		socketsMu.Lock()
		sockets = append(sockets, socket)
		socketsMu.Unlock()
		return socket, nil
	}
	fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "one.example", Ports: []int{1111},
		Protocol: domainplugin.NetworkProtocolTCP,
	})
	fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "two.example", Ports: []int{2222},
		Protocol: domainplugin.NetworkProtocolTCP,
	})

	first, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "one.example", Port: 1111, Protocol: domainplugin.NetworkProtocolTCP,
	})
	if err != nil {
		t.Fatalf("dial first endpoint: %v", err)
	}
	second, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "two.example", Port: 2222, Protocol: domainplugin.NetworkProtocolTCP,
	})
	if err != nil {
		t.Fatalf("dial second endpoint: %v", err)
	}
	if first.Handle == 0 || second.Handle == 0 || first.Handle == second.Handle {
		t.Fatalf("handles = %d, %d", first.Handle, second.Handle)
	}
	if _, err := fixture.session.NetworkWrite(context.Background(), first.Handle, []byte("one")); err != nil {
		t.Fatalf("write first endpoint: %v", err)
	}
	if _, err := fixture.session.NetworkWrite(context.Background(), second.Handle, []byte("two")); err != nil {
		t.Fatalf("write second endpoint: %v", err)
	}
	socketsMu.Lock()
	defer socketsMu.Unlock()
	if len(sockets) != 2 || string(sockets[0].writes) != "one" || string(sockets[1].writes) != "two" {
		t.Fatalf("dials = %d sockets", len(sockets))
	}
}

func TestTwoFileRootsAreUsableConcurrently(t *testing.T) {
	first := canonicalDir(t)
	second := canonicalDir(t)
	fixture := newMultiGrantFixture(t)
	if err := os.WriteFile(filepath.Join(first, "one.txt"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second, "two.txt"), []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: first,
	})
	fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: second,
	})
	preopens, err := fixture.session.FilePreopens()
	if err != nil {
		t.Fatalf("FilePreopens: %v", err)
	}
	if len(preopens) != 2 {
		t.Fatalf("preopens = %+v, want two roots", preopens)
	}
	firstHandle, err := fixture.session.FileOpen(filepath.Join(first, "one.txt"), appplugin.FileModeRead)
	if err != nil {
		t.Fatalf("open first root: %v", err)
	}
	secondHandle, err := fixture.session.FileOpen(filepath.Join(second, "two.txt"), appplugin.FileModeRead)
	if err != nil {
		t.Fatalf("open second root: %v", err)
	}
	data, _, err := fixture.session.FileRead(firstHandle, 0, 16)
	if err != nil || string(data) != "one" {
		t.Fatalf("first read = %q, %v", data, err)
	}
	data, _, err = fixture.session.FileRead(secondHandle, 0, 16)
	if err != nil || string(data) != "two" {
		t.Fatalf("second read = %q, %v", data, err)
	}
}

func TestTwoRemoteFileGrantsStayBoundToOneHostEach(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	if err := fixture.remote.Mkdir(context.Background(), "host-a", "/srv"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.remote.Mkdir(context.Background(), "host-b", "/srv"); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.remote.Write(context.Background(), "host-a", "/srv/data", 0, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.remote.Write(context.Background(), "host-b", "/srv/data", 0, []byte("b")); err != nil {
		t.Fatal(err)
	}
	fixture.grant(domainplugin.PermissionFilesRemoteRead, domainplugin.Scope{
		Kind: domainplugin.ScopeRemoteFiles, Host: "host-a", Path: "/srv",
	})
	fixture.grant(domainplugin.PermissionFilesRemoteRead, domainplugin.Scope{
		Kind: domainplugin.ScopeRemoteFiles, Host: "host-b", Path: "/srv",
	})
	for host, want := range map[string]string{"host-a": "a", "host-b": "b"} {
		data, _, err := fixture.session.RemoteRead(host, "/srv/data", 0, 16)
		if err != nil {
			t.Fatalf("read %s: %v", host, err)
		}
		if string(data) != want {
			t.Fatalf("read %s = %q, want %q", host, data, want)
		}
	}
	if _, _, err := fixture.session.RemoteRead("host-c", "/srv/data", 0, 16); err == nil {
		t.Fatal("a Host with no grant was readable")
	}
}

func TestTwoProcessGrantsCoexistAndAuditNoArguments(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	first, err := fixture.session.HostsProcessAuthorize(context.Background(),
		appplugin.ProcessAuthorizeSpec{
			Host: "host-a", Program: "worker", Digest: "1111111111111111111111111111111111111111111111111111111111111111",
			ArgPolicy: domainplugin.ArgPolicyExact, Arguments: []string{"--token", "s3cr3t"},
		})
	if err != nil {
		t.Fatalf("authorize first process: %v", err)
	}
	second, err := fixture.session.HostsProcessAuthorize(context.Background(),
		appplugin.ProcessAuthorizeSpec{
			Host: "host-b", Program: "worker", Digest: "2222222222222222222222222222222222222222222222222222222222222222",
			ArgPolicy: domainplugin.ArgPolicyExact, Arguments: []string{"--once"},
		})
	if err != nil {
		t.Fatalf("authorize second process: %v", err)
	}
	if first.StableID() == second.StableID() {
		t.Fatal("two process grants shared one stable id")
	}
	grants := fixture.authority.GrantsFor(fixture.subject(), domainplugin.PermissionHostsProcess)
	if len(grants) != 2 {
		t.Fatalf("process grants = %d, want 2", len(grants))
	}
	for _, scope := range []domainplugin.Scope{
		{Kind: domainplugin.ScopeProcess, Host: "host-a", Program: "worker",
			Digest: "1111111111111111111111111111111111111111111111111111111111111111", ArgPolicy: domainplugin.ArgPolicyExact,
			Arguments: []string{"--token", "s3cr3t"}},
		{Kind: domainplugin.ScopeProcess, Host: "host-b", Program: "worker",
			Digest: "2222222222222222222222222222222222222222222222222222222222222222", ArgPolicy: domainplugin.ArgPolicyExact,
			Arguments: []string{"--once"}},
	} {
		if _, err := fixture.authority.Match(fixture.subject(),
			domainplugin.PermissionHostsProcess, scope); err != nil {
			t.Fatalf("process %+v is not granted: %v", scope, err)
		}
	}
	requests := fixture.consent.snapshot()
	if len(requests) != 2 {
		t.Fatalf("consent requests = %d, want 2", len(requests))
	}
	if requests[0].PluginID != fixture.ref.ID || requests[0].PluginName != fixture.ref.Name ||
		requests[0].Risk != domainplugin.ConsentRiskRemoteCommand {
		t.Fatalf("consent request = %+v", requests[0])
	}
	fixture.audit.mu.Lock()
	defer fixture.audit.mu.Unlock()
	for _, event := range fixture.audit.events {
		if event.Permission != domainplugin.PermissionHostsProcess {
			continue
		}
		if event.Scope != nil && len(event.Scope.Arguments) != 0 {
			t.Fatalf("audit %s leaked process arguments: %+v", event.Event, event.Scope)
		}
	}
}

func TestPerGrantRevocationClosesOnlyItsResources(t *testing.T) {
	firstRoot := canonicalDir(t)
	secondRoot := canonicalDir(t)
	fixture := newMultiGrantFixture(t)
	fixture.network.Addresses["one.example"] = []netip.Addr{netip.MustParseAddr("10.0.0.1")}
	fixture.network.Addresses["two.example"] = []netip.Addr{netip.MustParseAddr("10.0.0.2")}
	var socketsMu sync.Mutex
	var sockets []*testSocket
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		socket := newTestSocket("")
		socketsMu.Lock()
		sockets = append(sockets, socket)
		socketsMu.Unlock()
		return socket, nil
	}
	firstEndpoint := fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "one.example", Ports: []int{1111},
		Protocol: domainplugin.NetworkProtocolTCP,
	})
	fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "two.example", Ports: []int{2222},
		Protocol: domainplugin.NetworkProtocolTCP,
	})
	firstConn, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "one.example", Port: 1111, Protocol: domainplugin.NetworkProtocolTCP,
	})
	if err != nil {
		t.Fatal(err)
	}
	secondConn, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "two.example", Port: 2222, Protocol: domainplugin.NetworkProtocolTCP,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(firstRoot, "one.txt"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secondRoot, "two.txt"), []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstFileGrant := fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: firstRoot,
	})
	fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: secondRoot,
	})
	firstFile, err := fixture.session.FileOpen(filepath.Join(firstRoot, "one.txt"), appplugin.FileModeRead)
	if err != nil {
		t.Fatal(err)
	}
	secondFile, err := fixture.session.FileOpen(filepath.Join(secondRoot, "two.txt"), appplugin.FileModeRead)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), firstEndpoint.StableID()); !ok {
		t.Fatal("the first endpoint grant was not revoked")
	}
	if _, err := fixture.session.NetworkWrite(context.Background(), firstConn.Handle, []byte("x")); err == nil {
		t.Fatal("a write under the revoked grant succeeded")
	}
	if _, err := fixture.session.NetworkWrite(context.Background(), secondConn.Handle, []byte("y")); err != nil {
		t.Fatalf("the untouched endpoint grant failed: %v", err)
	}

	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), firstFileGrant.StableID()); !ok {
		t.Fatal("the first file grant was not revoked")
	}
	if _, _, err := fixture.session.FileRead(firstFile, 0, 8); err == nil {
		t.Fatal("a read under the revoked file grant succeeded")
	}
	data, _, err := fixture.session.FileRead(secondFile, 0, 8)
	if err != nil || string(data) != "two" {
		t.Fatalf("the untouched file grant failed: %q, %v", data, err)
	}
	if len(fixture.authority.GrantsFor(fixture.subject(),
		domainplugin.PermissionFilesRead)) != 1 {
		t.Fatal("revoking one file grant removed another")
	}

	socketsMu.Lock()
	firstSocketClosed := sockets[0].closed
	socketsMu.Unlock()
	if !firstSocketClosed {
		t.Fatal("revocation did not close the first live connection")
	}
	if _, ok := fixture.audit.last(domainplugin.AuditRevoke); ok {
		t.Fatal("a low-level RevokeGrant should not synthesize a manager audit event")
	}
}

func TestDataPathWithoutGrantReturnsConsentRequiredWithoutPrompting(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	dir := canonicalDir(t)
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := fixture.session.FileOpen(path, appplugin.FileModeRead)
	if err == nil {
		t.Fatal("ungranted FileOpen succeeded")
	}
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("FileOpen code = %q, want consent-required", code)
	}
	var service *appplugin.ServiceError
	if !errors.As(err, &service) || service.Scope.Path != path {
		t.Fatalf("consent-required error = %+v", err)
	}
	fixture.network.Addresses["one.example"] = []netip.Addr{netip.MustParseAddr("10.0.0.1")}
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		t.Fatal("an uncovered dial reached the transport")
		return nil, nil
	}
	_, err = fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "one.example", Port: 1111, Protocol: domainplugin.NetworkProtocolTCP,
	})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("NetworkDial code = %q, want consent-required", code)
	}
	_, _, err = fixture.session.RemoteRead("host-a", "/srv/data", 0, 8)
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("RemoteRead code = %q, want consent-required", code)
	}
	if requests := fixture.consent.snapshot(); len(requests) != 0 {
		t.Fatalf("data-path calls prompted %d times", len(requests))
	}
	if len(fixture.network.Dials()) != 0 {
		t.Fatal("data-path denial dialed the network")
	}
}

// timeoutConsent never answers; it waits for the prompt deadline so the test
// proves an unanswered consent is a denial.
type timeoutConsent struct{}

func (timeoutConsent) ConfirmConsent(ctx context.Context,
	_ domainplugin.ConsentRequest) (domainplugin.ConsentDecision, error) {
	<-ctx.Done()
	return domainplugin.ConsentDecision{}, ctx.Err()
}

func TestConsentTimeoutDeniesAndAddsNoGrant(t *testing.T) {
	fixture := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Consent = timeoutConsent{}
		limits := appplugin.DefaultServiceLimits()
		limits.ConsentTimeout = 20 * time.Millisecond
		deps.Limits = limits
	})
	_, err := fixture.session.NetworkAuthorize(context.Background(), appplugin.NetworkDialSpec{
		Host: "one.example", Port: 443, Protocol: domainplugin.NetworkProtocolTLS,
	})
	if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("NetworkAuthorize code = %q, want denied", code)
	}
	if grants := fixture.authority.GrantsFor(fixture.subject(),
		domainplugin.PermissionNetworkDial); len(grants) != 0 {
		t.Fatalf("timed-out consent added %d grants", len(grants))
	}
	fixture.audit.mu.Lock()
	defer fixture.audit.mu.Unlock()
	found := false
	for _, event := range fixture.audit.events {
		if event.Event == domainplugin.AuditDeny &&
			event.Permission == domainplugin.PermissionNetworkDial &&
			event.Reason == "consent:timeout" {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit events = %+v, want a consent:timeout denial", fixture.audit.events)
	}
}

func TestManagerPersistsMultipleGrantsAndRevokesOne(t *testing.T) {
	manifest := managerManifest("acme.persist", []string{"commands"}, nil, nil)
	audit := &recordingAudit{}
	manager, store, validator, _ := managerFixture(t, manifest, nil, nil, audit)
	record := installForManager(t, manager, validator)
	if err := manager.Enable(context.Background(), record.ID,
		[]domainplugin.PermissionDecision{
			{Permission: domainplugin.PermissionCommands, Allow: true},
		}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	subject := appplugin.SubjectForInstalled(domainplugin.SourceLocalFile, record.ID)
	firstRoot := canonicalDir(t)
	secondRoot := canonicalDir(t)
	now := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	first := domainplugin.PermissionGrant{
		Permission:  domainplugin.PermissionFilesRead,
		Scope:       domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: firstRoot},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   now,
	}
	second := domainplugin.PermissionGrant{
		Permission:  domainplugin.PermissionFilesRead,
		Scope:       domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: secondRoot},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   now,
	}
	for _, grant := range []domainplugin.PermissionGrant{first, second} {
		stored := manager.Authority().AddGrant(subject, grant)
		if err := manager.SaveGrant(context.Background(), subject, stored); err != nil {
			t.Fatalf("SaveGrant: %v", err)
		}
	}
	if err := manager.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	restarted := appplugin.NewManager(fake.New(), fixedManifests{manifest: manifest},
		&registrar{}, validator, store, appplugin.WithAudit(audit))
	t.Cleanup(func() { _ = restarted.Close(context.Background()) })
	if err := restarted.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	for _, root := range []string{firstRoot, secondRoot} {
		if _, err := restarted.Authority().Match(subject,
			domainplugin.PermissionFilesRead,
			domainplugin.Scope{Kind: domainplugin.ScopeFiles,
				Path: filepath.Join(root, "file.txt")}); err != nil {
			t.Fatalf("restored grant for %s: %v", root, err)
		}
	}
	persisted := store.records[record.ID]
	if len(persisted.GrantsFor(domainplugin.PermissionFilesRead)) != 2 {
		t.Fatalf("persisted grants = %+v", persisted.Grants)
	}
	for _, grant := range persisted.GrantsFor(domainplugin.PermissionFilesRead) {
		if grant.ID == "" || grant.Persistence != domainplugin.GrantPersistencePersistent ||
			grant.Instance != string(subject) {
			t.Fatalf("persisted grant metadata = %+v", grant)
		}
	}
	if err := restarted.RevokeGrant(context.Background(), record.ID, first.StableID()); err != nil {
		t.Fatalf("RevokeGrant: %v", err)
	}
	if _, err := restarted.Authority().Match(subject, domainplugin.PermissionFilesRead,
		domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: firstRoot}); err == nil {
		t.Fatal("the revoked grant still matched")
	}
	if _, err := restarted.Authority().Match(subject, domainplugin.PermissionFilesRead,
		domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: secondRoot}); err != nil {
		t.Fatalf("revoking one grant removed the other: %v", err)
	}
	persisted = store.records[record.ID]
	if got := persisted.GrantsFor(domainplugin.PermissionFilesRead); len(got) != 1 ||
		got[0].StableID() != second.StableID() {
		t.Fatalf("persisted grants after revoke = %+v", got)
	}
	revoked, ok := audit.last(domainplugin.AuditRevoke)
	if !ok {
		t.Fatal("per-grant revocation was not audited")
	}
	if revoked.Permission != domainplugin.PermissionFilesRead ||
		revoked.Scope == nil || revoked.Scope.Path != firstRoot {
		t.Fatalf("revoke audit = %+v", revoked)
	}
}

func TestManagerRestoreMigratesALegacySingleGrantRecord(t *testing.T) {
	manifest := managerManifest("acme.legacy", []string{"commands"}, nil, nil)
	audit := &recordingAudit{}
	manager, store, validator, _ := managerFixture(t, manifest, nil, nil, audit)
	record := installForManager(t, manager, validator)
	if err := manager.Enable(context.Background(), record.ID,
		[]domainplugin.PermissionDecision{
			{Permission: domainplugin.PermissionCommands, Allow: true},
		}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	record = store.records[record.ID]
	legacyRoot := canonicalDir(t)
	legacy := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesRead,
		Scope:      domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: legacyRoot},
	}
	record.Grants = append(record.Grants, legacy)
	if err := store.SaveRecord(context.Background(), record); err != nil {
		t.Fatalf("SaveRecord: %v", err)
	}
	if err := manager.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	restarted := appplugin.NewManager(fake.New(), fixedManifests{manifest: manifest},
		&registrar{}, validator, store, appplugin.WithAudit(audit))
	t.Cleanup(func() { _ = restarted.Close(context.Background()) })
	if err := restarted.Restore(context.Background()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	persisted := store.records[record.ID]
	subject := appplugin.SubjectForInstalled(domainplugin.SourceLocalFile, record.ID)
	grant, ok := persisted.GrantByID(domainplugin.StableGrantID(
		string(subject), legacy.Permission, legacy.Scope))
	if !ok {
		t.Fatalf("legacy grant was not migrated: %+v", persisted.Grants)
	}
	if grant.ID == "" || grant.Instance != string(subject) ||
		grant.Persistence != domainplugin.GrantPersistencePersistent ||
		grant.Origin != domainplugin.GrantOriginConsent {
		t.Fatalf("migrated grant = %+v", grant)
	}
	if !grant.Scope.Equal(legacy.Scope) {
		t.Fatalf("migration changed the scope: %+v", grant.Scope)
	}
}

func TestTwoConcurrentPickersAddTwoGrants(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	firstRoot := canonicalDir(t)
	secondRoot := canonicalDir(t)
	fixture.picker.concurrent = 2
	fixture.picker.picked = []domainplugin.PickedResource{
		{Path: firstRoot},
		{Path: secondRoot},
	}
	var wait sync.WaitGroup
	grants := make([]domainplugin.PermissionGrant, 2)
	errs := make([]error, 2)
	for index := range grants {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			grants[index], errs[index] = fixture.session.FilesPick(
				context.Background(), domainplugin.PermissionFilesRead)
		}(index)
	}
	wait.Wait()
	for index, err := range errs {
		if err != nil {
			t.Fatalf("concurrent pick %d: %v", index, err)
		}
	}
	if grants[0].StableID() == grants[1].StableID() {
		t.Fatal("two picks shared one grant id")
	}
	if count := len(fixture.authority.GrantsFor(fixture.subject(),
		domainplugin.PermissionFilesRead)); count != 2 {
		t.Fatalf("file grants = %d, want 2", count)
	}
	requests := fixture.picker.requests
	if len(requests) != 2 {
		t.Fatalf("picker calls = %d, want 2", len(requests))
	}
	consents := fixture.consent.snapshot()
	if len(consents) != 2 {
		t.Fatalf("consent prompts = %d, want 2", len(consents))
	}
	for _, consent := range consents {
		if consent.Origin != domainplugin.GrantOriginPicker ||
			consent.Risk != domainplugin.ConsentRiskRead ||
			consent.Scope.Kind != domainplugin.ScopeFiles {
			t.Fatalf("picker consent = %+v", consent)
		}
	}
}

func TestRemotePickerAddsOneExactRemotePathGrant(t *testing.T) {
	fixture := newMultiGrantFixture(t,
		appplugin.HostSummary{ID: "host-a", Label: "Alpha"})
	fixture.picker.picked = []domainplugin.PickedResource{
		{Host: "host-a", Path: "srv/./data/../data/db.file", Exact: true},
	}
	grant, err := fixture.session.FilesRemotePick(context.Background(),
		domainplugin.PermissionFilesRemoteWrite, "host-a")
	if err != nil {
		t.Fatalf("FilesRemotePick: %v", err)
	}
	if grant.Origin != domainplugin.GrantOriginPicker ||
		grant.Scope.Kind != domainplugin.ScopeRemoteFiles ||
		grant.Scope.Host != "host-a" || grant.Scope.Path != "/srv/data/db.file" ||
		grant.Scope.Access != domainplugin.FileAccessWrite || !grant.Scope.Exact {
		t.Fatalf("remote picker grant = %+v", grant)
	}
	requests := fixture.picker.requests
	if len(requests) != 1 || requests[0].Kind != domainplugin.ScopeRemoteFiles ||
		requests[0].Host != "host-a" || requests[0].Access != domainplugin.FileAccessWrite {
		t.Fatalf("picker request = %+v", requests)
	}
	consents := fixture.consent.snapshot()
	if len(consents) != 1 || !consents[0].Scope.Equal(grant.Scope) {
		t.Fatalf("remote picker consent = %+v, grant = %+v", consents, grant.Scope)
	}

	// The picked grant covers exactly the picked path, never a sibling.
	if _, err := fixture.session.RemoteWrite("host-a", "/srv/data/db.file", 0, []byte("page")); err != nil {
		t.Fatalf("write through the picked grant: %v", err)
	}
	// A sibling falls outside the exact path, so it needs its own consent
	// instead of reusing the picked grant.
	if _, err := fixture.session.RemoteWrite("host-a", "/srv/data/sibling", 0, []byte("x")); err == nil {
		t.Fatal("a remote sibling path outside the exact grant was accepted")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("sibling write code = %q, want consent-required", code)
	}
}

// TestWritePickGrantsTheParentDirectoryAndReturnsTheChosenFile proves a save
// destination pick authorizes the write handle the guest will open: the grant
// covers the parent directory (temporary siblings included), while the picker
// response still names the chosen file.
func TestWritePickGrantsTheParentDirectoryAndReturnsTheChosenFile(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	target := filepath.Join(root, "out.csv")
	fixture.picker.picked = []domainplugin.PickedResource{{Path: target, Exact: true}}
	chosen, grant, err := fixture.session.FilesPickFile(context.Background(),
		domainplugin.PermissionFilesWrite)
	if err != nil {
		t.Fatalf("FilesPickFile: %v", err)
	}
	if chosen != filepath.Clean(target) {
		t.Fatalf("chosen path = %q, want the picked file %q", chosen, target)
	}
	if grant.Scope.Path != root || grant.Scope.Exact ||
		grant.Scope.Access != domainplugin.FileAccessWrite {
		t.Fatalf("write pick grant = %+v, want the parent directory", grant.Scope)
	}
	handle, err := fixture.session.FileOpen(target, "write")
	if err != nil {
		t.Fatalf("open the picked destination: %v", err)
	}
	if err := fixture.session.FileClose(handle); err != nil {
		t.Fatalf("close the picked destination: %v", err)
	}
	// The sibling the write path may create is inside the same grant.
	sibling, err := fixture.session.FileOpen(filepath.Join(root, ".out.csv.tmp"), "write")
	if err != nil {
		t.Fatalf("open a temporary sibling: %v", err)
	}
	if err := fixture.session.FileClose(sibling); err != nil {
		t.Fatalf("close the temporary sibling: %v", err)
	}
	// The same user action authorizes reading the chosen file itself. The
	// read-back is exact: the parent directory the write grant covers is not
	// silently opened for reading.
	read, err := fixture.session.FileOpen(target, "read")
	if err != nil {
		t.Fatalf("read back the picked destination: %v", err)
	}
	if err := fixture.session.FileClose(read); err != nil {
		t.Fatalf("close the read-back handle: %v", err)
	}
	readGrant := grantsWith(fixture, domainplugin.PermissionFilesRead)
	if len(readGrant) != 1 {
		t.Fatalf("read grants = %+v, want exactly the chosen file", readGrant)
	}
	if readGrant[0].Scope.Path != filepath.Clean(target) || !readGrant[0].Scope.Exact ||
		readGrant[0].Scope.Access != domainplugin.FileAccessRead {
		t.Fatalf("read-back grant = %+v, want the exact chosen file", readGrant[0].Scope)
	}
	if readGrant[0].Origin != domainplugin.GrantOriginPicker {
		t.Fatalf("read-back origin = %q, want the picker", readGrant[0].Origin)
	}
	// A journal sibling in the same directory stays outside the read grant.
	journalPath := filepath.Join(root, "out.csv-journal")
	if err := os.WriteFile(journalPath, nil, 0o644); err != nil {
		t.Fatalf("write journal sibling: %v", err)
	}
	if _, err := fixture.session.FileOpen(journalPath, "read"); err == nil {
		t.Fatal("a journal sibling became readable through a save pick")
	}
	if !multiGrantAuditHasReason(fixture, "files.pick.read-back") {
		t.Fatalf("the read-back grant was not audited: %+v", fixture.audit.events)
	}
}

// grantsWith returns every grant of one permission the fixture's plugin holds.
func grantsWith(fixture *multiGrantFixture,
	permission domainplugin.Permission) []domainplugin.PermissionGrant {
	var out []domainplugin.PermissionGrant
	for _, grant := range fixture.authority.Grants(fixture.subject()) {
		if grant.Permission == permission {
			out = append(out, grant)
		}
	}
	return out
}

// auditHasReason reports whether the recorded audit carries one reason.
func multiGrantAuditHasReason(fixture *multiGrantFixture, reason string) bool {
	fixture.audit.mu.Lock()
	defer fixture.audit.mu.Unlock()
	for _, event := range fixture.audit.events {
		if strings.Contains(event.Reason, reason) {
			return true
		}
	}
	return false
}

// TestFileAuthorizeWidensAWriteToItsDirectoryAndGrantsReadBack proves the
// in-place save consent: the user names an existing file, the host widens the
// write grant to its directory (a write handle may create siblings), and the
// only read companion is the chosen file itself.
func TestFileAuthorizeWidensAWriteToItsDirectoryAndGrantsReadBack(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	target := filepath.Join(root, "in-place.sql")
	if err := os.WriteFile(target, []byte("select 1;\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	grant, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite)
	if err != nil {
		t.Fatalf("FilesAuthorize: %v", err)
	}
	if grant.Scope.Path != root || grant.Scope.Exact ||
		grant.Scope.Access != domainplugin.FileAccessWrite {
		t.Fatalf("authorize grant = %+v, want the parent directory", grant.Scope)
	}
	readGrant := grantsWith(fixture, domainplugin.PermissionFilesRead)
	if len(readGrant) != 1 || readGrant[0].Scope.Path != target ||
		!readGrant[0].Scope.Exact {
		t.Fatalf("authorize read-back = %+v, want the exact chosen file", readGrant)
	}
	if readGrant[0].Origin != domainplugin.GrantOriginConsent {
		t.Fatalf("read-back origin = %q, want consent", readGrant[0].Origin)
	}
	if !multiGrantAuditHasReason(fixture, "files.authorize.read-back") {
		t.Fatalf("the authorize read-back was not audited: %+v", fixture.audit.events)
	}
	// The consent modal discloses the read companion beside the write scope.
	consents := fixture.consent.snapshot()
	if len(consents) != 1 {
		t.Fatalf("consent prompts = %d, want 1", len(consents))
	}
	disclosed := false
	for _, detail := range consents[0].Details {
		if detail.Value == target && strings.Contains(strings.ToLower(detail.Name), "read") {
			disclosed = true
		}
	}
	if !disclosed {
		t.Fatalf("the write consent did not disclose the read companion: %+v", consents[0].Details)
	}
	handle, err := fixture.session.FileOpen(target, "read")
	if err != nil {
		t.Fatalf("read back the authorized file: %v", err)
	}
	if err := fixture.session.FileClose(handle); err != nil {
		t.Fatalf("close the read-back handle: %v", err)
	}
	// A journal sibling in the same directory is not covered by the exact
	// read-back.
	journalPath := filepath.Join(root, "in-place.sql-journal")
	if err := os.WriteFile(journalPath, nil, 0o644); err != nil {
		t.Fatalf("write journal sibling: %v", err)
	}
	if _, err := fixture.session.FileOpen(journalPath, "read"); err == nil {
		t.Fatal("a journal sibling became readable through an in-place save")
	}
	if _, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, "relative.sql", ""); err == nil {
		t.Fatal("a relative path was authorized")
	}
	if _, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, root+"/../escape.sql", ""); err == nil {
		t.Fatal("an unclean path was authorized")
	}
}

// TestFileAuthorizeCanRequestTheParentReadBackForCompanionFiles proves the
// disclosed parent option: a writer that creates companion files beside its
// destination names the directory it must read, and the consent prompt shows
// that directory rather than only the chosen file.
func TestFileAuthorizeCanRequestTheParentReadBackForCompanionFiles(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	target := filepath.Join(root, "snapshot.db")
	grant, err := fixture.session.FilesAuthorizeReadBack(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite, "parent")
	if err != nil {
		t.Fatalf("FilesAuthorizeReadBack: %v", err)
	}
	if grant.Scope.Path != root || grant.Scope.Exact ||
		grant.Scope.Access != domainplugin.FileAccessWrite {
		t.Fatalf("authorize grant = %+v, want the parent directory", grant.Scope)
	}
	readGrants := grantsWith(fixture, domainplugin.PermissionFilesRead)
	if len(readGrants) != 1 || readGrants[0].Scope.Path != root ||
		readGrants[0].Scope.Exact {
		t.Fatalf("parent read-back = %+v, want the disclosed directory", readGrants)
	}
	if readGrants[0].Origin != domainplugin.GrantOriginConsent {
		t.Fatalf("read-back origin = %q, want consent", readGrants[0].Origin)
	}
	consents := fixture.consent.snapshot()
	if len(consents) != 1 {
		t.Fatalf("consent prompts = %d, want 1", len(consents))
	}
	disclosed := false
	for _, detail := range consents[0].Details {
		if detail.Value == root && strings.Contains(strings.ToLower(detail.Name), "read") {
			disclosed = true
		}
	}
	if !disclosed {
		t.Fatalf("the write consent did not disclose the parent read: %+v", consents[0].Details)
	}
	// A companion the writer creates beside its destination is readable.
	companion := filepath.Join(root, "snapshot-1700.db-journal")
	if err := os.WriteFile(companion, nil, 0o644); err != nil {
		t.Fatalf("write companion: %v", err)
	}
	handle, err := fixture.session.FileOpen(companion, "read")
	if err != nil {
		t.Fatalf("read a companion beside the destination: %v", err)
	}
	if err := fixture.session.FileClose(handle); err != nil {
		t.Fatalf("close the companion handle: %v", err)
	}
	// The grant stays inside the disclosed directory.
	outsideDir := canonicalDir(t)
	outside := filepath.Join(outsideDir, "elsewhere.db")
	if err := os.WriteFile(outside, nil, 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if _, err := fixture.session.FileOpen(outside, "read"); err == nil {
		t.Fatal("the parent read-back covered a different directory")
	}
	// Only the two known read-back shapes are accepted, and only for a write.
	if _, err := fixture.session.FilesAuthorizeReadBack(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite,
		"everything"); err == nil {
		t.Fatal("an unknown read-back was accepted")
	}
	if _, err := fixture.session.FilesAuthorizeReadBack(context.Background(),
		domainplugin.PermissionFilesRead, target, domainplugin.FileAccessRead,
		"parent"); err == nil {
		t.Fatal("a read request was given a write read-back")
	}
}

// TestFileAuthorizeIsIdempotentAndScopedToItsCaller proves the new capability
// does not re-prompt or duplicate grants, does not leak another plugin's grant,
// and does not authorize a path outside the consented resource.
func TestFileAuthorizeIsIdempotentAndScopedToItsCaller(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	target := filepath.Join(root, "in-place.sql")
	if err := os.WriteFile(target, []byte("select 1;\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	first, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite)
	if err != nil {
		t.Fatalf("first authorize: %v", err)
	}
	before := fixture.authority.Grants(fixture.subject())
	second, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite)
	if err != nil {
		t.Fatalf("second authorize: %v", err)
	}
	if first.StableID() != second.StableID() {
		t.Fatalf("second authorize returned grant %q, want %q", second.StableID(), first.StableID())
	}
	after := fixture.authority.Grants(fixture.subject())
	if len(after) != len(before) {
		t.Fatalf("grants grew from %d to %d on a repeat authorize", len(before), len(after))
	}
	if prompts := len(fixture.consent.snapshot()); prompts != 1 {
		t.Fatalf("consent prompts = %d, want 1 for two identical authorizes", prompts)
	}

	// A path outside the consented directory is not covered by either grant;
	// the data path reports consent-required instead of opening it.
	outsideRoot := canonicalDir(t)
	outsidePath := filepath.Join(outsideRoot, "away.sql")
	if _, err := fixture.session.FileOpen(outsidePath, "write"); err == nil {
		t.Fatal("a path outside the consented directory was authorized")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("outside write code = %q, want consent-required", code)
	}
	if _, err := fixture.session.FileOpen(outsidePath, "read"); err == nil {
		t.Fatal("reading a path outside the consented file was authorized")
	}

	// Another plugin never matches this plugin's grant.
	otherRef := appplugin.PluginRef{
		ID: "acme.other", Name: "Other", Version: "1.0.0",
		Source: domainplugin.SourceLocalFile,
	}
	otherFiber := domainplugin.NewFiberID("installed", otherRef.ID, 1)
	other := fixture.host.Open(otherRef, otherFiber, nil)
	other.BindHandles(appplugin.NewHandleTable(appplugin.MaxHandles))
	if _, err := other.FileOpen(target, "read"); err == nil {
		t.Fatal("another plugin used this plugin's authorize grant")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeConsentRequired {
		t.Fatalf("another plugin's read code = %q, want consent-required", code)
	}
}

// TestAuthorizingAReadBackWhenAWriteGrantAlreadyCoversPrompts proves the read
// half is never minted silently: when an earlier write grant already covers
// the path, the host asks for the read on its own prompt instead of
// AddGrant'ing it without the user seeing it.
func TestAuthorizingAReadBackWhenAWriteGrantAlreadyCoversPrompts(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	target := filepath.Join(root, "in-place.sql")
	if err := os.WriteFile(target, []byte("select 1;\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	// An earlier directory write grant (install scope or an allow-always
	// authorize) already covers the file.
	existing := fixture.grant(domainplugin.PermissionFilesWrite, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: root,
		Access: domainplugin.FileAccessWrite,
	})
	grant, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite)
	if err != nil {
		t.Fatalf("FilesAuthorize: %v", err)
	}
	if grant.StableID() != existing.StableID() {
		t.Fatalf("authorize replaced the covering write grant: %+v", grant)
	}
	consents := fixture.consent.snapshot()
	if len(consents) != 1 {
		t.Fatalf("consent prompts = %d, want one prompt for the read", len(consents))
	}
	if consents[0].Permission != domainplugin.PermissionFilesRead {
		t.Fatalf("the prompt asked for %q, not the undisclosed read", consents[0].Permission)
	}
	disclosed := false
	for _, detail := range consents[0].Details {
		if detail.Value == target {
			disclosed = true
		}
	}
	if !disclosed {
		t.Fatalf("the read prompt did not name its path: %+v", consents[0].Details)
	}
	readGrant := grantsWith(fixture, domainplugin.PermissionFilesRead)
	if len(readGrant) != 1 || readGrant[0].Scope.Path != target || !readGrant[0].Scope.Exact ||
		readGrant[0].Origin != domainplugin.GrantOriginConsent {
		t.Fatalf("read-back grant = %+v, want an exact consent grant", readGrant)
	}
}

// TestRevokingAnAuthorizedGrantClosesItsHandles proves revoking either half of
// an in-place save stops the already-open handles, not just future opens.
func TestRevokingAnAuthorizedGrantClosesItsHandles(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	target := filepath.Join(root, "in-place.sql")
	if err := os.WriteFile(target, []byte("select 1;\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	writeGrant, err := fixture.session.FilesAuthorize(context.Background(),
		domainplugin.PermissionFilesWrite, target, domainplugin.FileAccessWrite)
	if err != nil {
		t.Fatalf("FilesAuthorize: %v", err)
	}
	readGrants := grantsWith(fixture, domainplugin.PermissionFilesRead)
	if len(readGrants) != 1 {
		t.Fatalf("read grants = %+v", readGrants)
	}
	readHandle, err := fixture.session.FileOpen(target, "read")
	if err != nil {
		t.Fatalf("open read: %v", err)
	}
	writeHandle, err := fixture.session.FileOpen(target, "write")
	if err != nil {
		t.Fatalf("open write: %v", err)
	}
	if _, _, err := fixture.session.FileRead(readHandle, 0, 1); err != nil {
		t.Fatalf("read before revoke: %v", err)
	}
	if _, err := fixture.session.FileWrite(writeHandle, 0, []byte("x")); err != nil {
		t.Fatalf("write before revoke: %v", err)
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), readGrants[0].ID); !ok {
		t.Fatalf("revoke read grant %q", readGrants[0].ID)
	}
	if _, _, err := fixture.session.FileRead(readHandle, 0, 1); err == nil {
		t.Fatal("a revoked read grant still read the open handle")
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), writeGrant.ID); !ok {
		t.Fatalf("revoke write grant %q", writeGrant.ID)
	}
	if _, err := fixture.session.FileWrite(writeHandle, 0, []byte("x")); err == nil {
		t.Fatal("a revoked write grant still wrote the open handle")
	}
}

func TestSessionsConnectPromptsConsentForPickedHost(t *testing.T) {
	sessions := appplugin.NewMemorySessionCatalog()
	fixture := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Sessions = sessions
	},
		appplugin.HostSummary{ID: "host-a", Label: "Prod A", Hostname: "a.example", Port: 22, Protocol: "ssh"},
		appplugin.HostSummary{ID: "host-b", Label: "Prod B", Hostname: "b.example", Port: 22, Protocol: "ssh"},
	)
	fixture.picker.picked = []domainplugin.PickedResource{{Host: "host-a"}}
	fixture.consent.decision = domainplugin.ConsentDecision{Allow: true, Persist: true}

	// Connecting to a Host without hosts.read fails without prompting consent.
	if _, err := fixture.session.SessionsConnectContext(context.Background(), "host-a"); err == nil {
		t.Fatal("connecting before hosts.pick succeeded")
	}
	if got := len(fixture.consent.snapshot()); got != 0 {
		t.Fatalf("consent prompts before hosts.pick = %d, want 0", got)
	}

	// Picking host-a grants hosts.read for host-a.
	picked, _, err := fixture.session.HostsPick(context.Background())
	if err != nil || picked.ID != "host-a" {
		t.Fatalf("HostsPick = %+v, %v", picked, err)
	}
	promptsAfterPick := len(fixture.consent.snapshot())

	// First connect prompts once for sessions.control scoped to host-a.
	session, err := fixture.session.SessionsConnectContext(context.Background(), "host-a")
	if err != nil || session.HostID != "host-a" {
		t.Fatalf("SessionsConnectContext(host-a) = %+v, %v", session, err)
	}
	if got := len(fixture.consent.snapshot()); got != promptsAfterPick+1 {
		t.Fatalf("consent prompts after first connect = %d, want %d", got, promptsAfterPick+1)
	}

	// Second connect reuses the host-scoped grant without prompting again.
	if _, err := fixture.session.SessionsConnectContext(context.Background(), "host-a"); err != nil {
		t.Fatalf("second SessionsConnectContext(host-a): %v", err)
	}
	if got := len(fixture.consent.snapshot()); got != promptsAfterPick+1 {
		t.Fatalf("consent prompts after second connect = %d, want %d", got, promptsAfterPick+1)
	}

	// Connecting to an unpicked Host (host-b) is still denied without prompting.
	if _, err := fixture.session.SessionsConnectContext(context.Background(), "host-b"); err == nil {
		t.Fatal("connecting to unpicked host-b succeeded")
	}
	if got := len(fixture.consent.snapshot()); got != promptsAfterPick+1 {
		t.Fatalf("consent prompts after denied host-b = %d, want %d", got, promptsAfterPick+1)
	}
}
