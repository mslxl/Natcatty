package plugin_test

import (
	"context"
	"encoding/json"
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

// jsonlAuditSink serializes audit events as JSON lines, matching the
// append-only adapter's encoding. It lives here because the application layer
// may not import adapters; the adapter's own writer is covered separately.
type jsonlAuditSink struct {
	mu    sync.Mutex
	lines []string
	err   error
}

func (s *jsonlAuditSink) Record(event domainplugin.AuditEvent) {
	data, err := json.Marshal(event)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.err = err
		return
	}
	s.lines = append(s.lines, string(data))
}

func (s *jsonlAuditSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *jsonlAuditSink) text(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		t.Fatalf("marshal audit event: %v", s.err)
	}
	if len(s.lines) == 0 {
		t.Fatal("the audit JSONL is empty")
	}
	return strings.Join(s.lines, "\n")
}

// TestPerGrantRevocationClosesOnlyItsTerminalTap proves that a tap is tagged
// with the grants that authorized it and that revoking one grant closes only
// the taps it alone authorized.
func TestPerGrantRevocationClosesOnlyItsTerminalTap(t *testing.T) {
	fixture := newWorkspaceFixture(t, defaultServiceLimits(), workspaceOptions{
		sessions: []appplugin.SessionSummary{
			{ID: "s1", Kind: "ssh", Title: "one"},
			{ID: "s2", Kind: "ssh", Title: "two"},
		},
		terminalInfos: []appplugin.TerminalInfo{
			{SessionID: "s1", Title: "one"},
			{SessionID: "s2", Title: "two"},
		},
		terminalChunks: map[string][][]byte{
			"s1": {[]byte("one")},
			"s2": {[]byte("two")},
		},
	})
	fixture.grant(domainplugin.PermissionTerminalObserve, sessionGrant("s1"))
	fixture.grant(domainplugin.PermissionTerminalObserve, sessionGrant("s2"))

	first, err := fixture.session.TerminalObserve("s1")
	if err != nil {
		t.Fatalf("observe s1: %v", err)
	}
	second, err := fixture.session.TerminalObserve("s2")
	if err != nil {
		t.Fatalf("observe s2: %v", err)
	}
	subject := appplugin.SubjectForRef(fixture.ref)
	var firstGrantID string
	for _, grant := range fixture.authority.GrantsFor(subject,
		domainplugin.PermissionTerminalObserve) {
		if grant.Scope.Session == "s1" {
			firstGrantID = grant.ID
		}
	}
	if firstGrantID == "" {
		t.Fatal("the s1 terminal observation grant has no id")
	}
	if _, ok := fixture.authority.RevokeGrant(subject, firstGrantID); !ok {
		t.Fatal("revoking the s1 grant reported no grant")
	}

	if _, _, _, err := fixture.session.TerminalRead(context.Background(), first, 4); err == nil {
		t.Fatal("the revoked grant's terminal tap stayed readable")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("revoked tap code = %q, want invalid", code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	data, _, _, err := fixture.session.TerminalRead(ctx, second, 4)
	if err != nil {
		t.Fatalf("the unrelated terminal tap stopped reading: %v", err)
	}
	if string(data) != "two" {
		t.Fatalf("unrelated tap data = %q, want two", data)
	}
	if count := fixture.terminal.ObservationCount(); count != 1 {
		t.Fatalf("live observations = %d, want only the unrelated tap", count)
	}
}

// TestSessionsListHonorsEveryReadGrant proves that listing uses every active
// sessions.read grant rather than only the first one.
func TestSessionsListHonorsEveryReadGrant(t *testing.T) {
	fixture := newWorkspaceFixture(t, defaultServiceLimits(), workspaceOptions{
		sessions: []appplugin.SessionSummary{
			{ID: "s1", Kind: "ssh", Title: "one"},
			{ID: "s2", Kind: "ssh", Title: "two"},
			{ID: "s3", Kind: "ssh", Title: "three"},
		},
	})
	fixture.grant(domainplugin.PermissionSessionsRead, sessionGrant("s1"))
	fixture.grant(domainplugin.PermissionSessionsRead, sessionGrant("s2"))

	list, err := fixture.session.SessionsList()
	if err != nil {
		t.Fatalf("SessionsList: %v", err)
	}
	ids := make(map[string]bool, len(list))
	for _, session := range list {
		ids[session.ID] = true
	}
	if len(list) != 2 || !ids["s1"] || !ids["s2"] || ids["s3"] {
		t.Fatalf("SessionsList = %+v, want exactly s1 and s2", list)
	}
}

// errorPicker fails every pick with one fixed error.
type errorPicker struct {
	err error
}

func (p *errorPicker) PickResource(context.Context,
	domainplugin.PickRequest) (domainplugin.PickedResource, error) {
	return domainplugin.PickedResource{}, p.err
}

// TestPickerCancelAndTimeoutAreAudited proves that a cancelled or timed-out
// picker is a denial with a non-secret scope in the audit log.
func TestPickerCancelAndTimeoutAreAudited(t *testing.T) {
	cancelled := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Picker = &errorPicker{err: context.Canceled}
	})
	if _, err := cancelled.session.FilesPick(context.Background(),
		domainplugin.PermissionFilesRead); err == nil {
		t.Fatal("a cancelled picker allowed a local file pick")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("cancelled picker code = %q, want denied", code)
	}
	cancelEvent, ok := cancelled.audit.last(domainplugin.AuditDeny)
	if !ok || cancelEvent.Reason != "picker:cancel" {
		t.Fatalf("cancelled picker audit = %+v, want reason picker:cancel", cancelEvent)
	}
	if cancelEvent.Scope == nil || cancelEvent.Scope.Kind != domainplugin.ScopeFiles ||
		cancelEvent.Scope.Access != domainplugin.FileAccessRead ||
		cancelEvent.Scope.Path != "" {
		t.Fatalf("cancelled picker scope = %+v, want only the family and access", cancelEvent.Scope)
	}

	timedOut := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Picker = &errorPicker{err: context.DeadlineExceeded}
	})
	if _, err := timedOut.session.FilesRemotePick(context.Background(),
		domainplugin.PermissionFilesRemoteRead, " host-a "); err == nil {
		t.Fatal("a timed-out picker allowed a remote file pick")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeDenied {
		t.Fatalf("timed-out picker code = %q, want denied", code)
	}
	timeoutEvent, ok := timedOut.audit.last(domainplugin.AuditDeny)
	if !ok || timeoutEvent.Reason != "picker:timeout" {
		t.Fatalf("timed-out picker audit = %+v, want reason picker:timeout", timeoutEvent)
	}
	if timeoutEvent.Scope == nil ||
		timeoutEvent.Scope.Kind != domainplugin.ScopeRemoteFiles ||
		timeoutEvent.Scope.Host != "host-a" ||
		timeoutEvent.Scope.Access != domainplugin.FileAccessRead ||
		timeoutEvent.Scope.Path != "" {
		t.Fatalf("timed-out picker scope = %+v, want the Host, family, and access only",
			timeoutEvent.Scope)
	}
}

// TestProcessArgumentsNeverReachTheAuditJSONL installs, persists, and disables
// a process grant containing secret arguments, then checks the append-only
// JSONL log for either argument value.
func TestProcessArgumentsNeverReachTheAuditJSONL(t *testing.T) {
	const manifestSecret = "manifest-argument-value-5e0d"
	const persistedSecret = "persisted-argument-value-9b7a"
	processScope := domainplugin.Scope{
		Kind: domainplugin.ScopeProcess, Host: "build-host",
		Program: "backup-agent", Digest: "sha256:111111111111",
		ArgPolicy: domainplugin.ArgPolicyExact,
		Arguments: []string{"--token", manifestSecret},
	}
	manifest := managerManifest("acme.audit",
		[]string{"commands", "hosts.process"}, nil,
		map[string]domainplugin.Scope{"hosts.process": processScope})
	writer := &jsonlAuditSink{}
	manager, _, validator, _ := managerFixture(t, manifest, nil, nil, writer)
	record := installForManager(t, manager, validator)
	ctx := context.Background()
	if err := manager.Enable(ctx, record.ID, []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
		{Permission: domainplugin.PermissionHostsProcess, Allow: true},
	}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	subject := appplugin.SubjectForInstalled(domainplugin.SourceLocalFile, record.ID)
	persisted := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionHostsProcess,
		Scope: domainplugin.Scope{
			Kind: domainplugin.ScopeProcess, Host: "restore-host",
			Program: "restore-agent", Digest: "sha256:222222222222",
			ArgPolicy: domainplugin.ArgPolicyPrefix,
			Arguments: []string{"--password=" + persistedSecret},
		},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC),
	}
	if err := manager.SaveGrant(ctx, subject, persisted); err != nil {
		t.Fatalf("SaveGrant: %v", err)
	}
	if err := manager.Disable(ctx, record.ID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	text := writer.text(t)
	if strings.Contains(text, manifestSecret) || strings.Contains(text, persistedSecret) {
		t.Fatalf("audit JSONL contains a process argument value:\n%s", text)
	}
	if strings.Contains(text, `"arguments"`) {
		t.Fatalf("audit JSONL contains a process arguments field:\n%s", text)
	}
	if !strings.Contains(text, "hosts.process") || !strings.Contains(text, "backup-agent") {
		t.Fatalf("audit JSONL lost the non-secret process scope fields:\n%s", text)
	}
}

// TestProcessArgumentsNeverReachTheUpdateAuditJSONL proves that the update
// consent path also records process scopes without their arguments.
func TestProcessArgumentsNeverReachTheUpdateAuditJSONL(t *testing.T) {
	const secret = "update-argument-value-37c1"
	processScope := domainplugin.Scope{
		Kind: domainplugin.ScopeProcess, Host: "build-host",
		Program: "deploy-agent", Digest: "sha256:333333333333",
		ArgPolicy: domainplugin.ArgPolicyExact,
		Arguments: []string{"--key", secret},
	}
	registry, validator := newFakeRegistry(t, "fixture-registry",
		registryPluginSpec{
			id: "acme.audit", name: "Acme Audit", description: "Deploy",
			versions: []registryVersionSpec{
				{version: "1.0.0", channel: domainplugin.ChannelStable,
					required: []string{"commands"}},
				{version: "1.1.0", channel: domainplugin.ChannelStable,
					required: []string{"commands", "hosts.process"},
					scopes:   map[string]domainplugin.Scope{"hosts.process": processScope}},
			},
		},
	)
	writer := &jsonlAuditSink{}
	manager, _ := registryManager(t, registry, validator,
		managerManifest("acme.audit", []string{"commands"}, nil, nil), writer)
	ctx := context.Background()
	if _, err := manager.InstallFromRegistry(ctx, "acme.audit", "1.0.0", nil); err != nil {
		t.Fatalf("install: %v", err)
	}
	enableAll(t, manager, "acme.audit")
	plan, err := manager.PlanUpdate(ctx, "acme.audit")
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if _, err := manager.ApplyUpdate(ctx, plan, []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
		{Permission: domainplugin.PermissionHostsProcess, Allow: true},
	}); err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	text := writer.text(t)
	if strings.Contains(text, secret) {
		t.Fatalf("audit JSONL contains an update process argument value:\n%s", text)
	}
	if strings.Contains(text, `"arguments"`) {
		t.Fatalf("audit JSONL contains a process arguments field:\n%s", text)
	}
	if !strings.Contains(text, "deploy-agent") {
		t.Fatalf("audit JSONL lost the non-secret process scope fields:\n%s", text)
	}
}

// usageGrantStore is a GrantStore that also implements GrantUsageStore, so a
// data-path test can prove the last-use update reaches durable storage.
type usageGrantStore struct {
	mu      sync.Mutex
	saved   []domainplugin.PermissionGrant
	deleted []string
	touched []usageTouch
}

type usageTouch struct {
	subject appplugin.AuthoritySubject
	grantID string
	at      time.Time
}

func (s *usageGrantStore) SaveGrant(_ context.Context, _ appplugin.AuthoritySubject,
	grant domainplugin.PermissionGrant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, grant)
	return nil
}

func (s *usageGrantStore) DeleteGrant(_ context.Context, _ appplugin.AuthoritySubject,
	grantID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, grantID)
	return nil
}

func (s *usageGrantStore) TouchGrant(_ context.Context, subject appplugin.AuthoritySubject,
	grantID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touched = append(s.touched, usageTouch{subject: subject, grantID: grantID, at: at})
	return nil
}

func (s *usageGrantStore) touches() []usageTouch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]usageTouch(nil), s.touched...)
}

// TestDataPathPersistsGrantLastUsedAt proves that a successful exact-resource
// data path updates LastUsedAt in memory and in a usage-aware grant store.
func TestDataPathPersistsGrantLastUsedAt(t *testing.T) {
	store := &usageGrantStore{}
	fixture := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Grants = store
	})
	root := canonicalDir(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	grant := fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: root, Access: domainplugin.FileAccessRead,
	})
	handle, err := fixture.session.FileOpen("a.txt", appplugin.FileModeRead)
	if err != nil {
		t.Fatalf("FileOpen: %v", err)
	}
	if err := fixture.session.FileClose(handle); err != nil {
		t.Fatalf("FileClose: %v", err)
	}

	touches := store.touches()
	if len(touches) != 1 || touches[0].grantID != grant.ID ||
		!touches[0].at.Equal(fixture.now) {
		t.Fatalf("persisted touches = %+v, want one touch for %s at %s",
			touches, grant.ID, fixture.now)
	}
	live, ok := fixture.authority.GrantByID(fixture.subject(), grant.ID)
	if !ok || !live.LastUsedAt.Equal(fixture.now) {
		t.Fatalf("in-memory grant last use = %v, want %s", live.LastUsedAt, fixture.now)
	}
}

// TestDataPathKeepsLastUsedAtInMemoryWithoutAUsageStore documents the fallback:
// without a GrantUsageStore the authority still refreshes LastUsedAt for the
// life of the process.
func TestDataPathKeepsLastUsedAtInMemoryWithoutAUsageStore(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	root := canonicalDir(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	grant := fixture.grant(domainplugin.PermissionFilesRead, domainplugin.Scope{
		Kind: domainplugin.ScopeFiles, Path: root, Access: domainplugin.FileAccessRead,
	})
	handle, err := fixture.session.FileOpen("a.txt", appplugin.FileModeRead)
	if err != nil {
		t.Fatalf("FileOpen: %v", err)
	}
	if err := fixture.session.FileClose(handle); err != nil {
		t.Fatalf("FileClose: %v", err)
	}
	live, ok := fixture.authority.GrantByID(fixture.subject(), grant.ID)
	if !ok || !live.LastUsedAt.Equal(fixture.now) {
		t.Fatalf("in-memory grant last use = %v, want %s", live.LastUsedAt, fixture.now)
	}
}

// TestManagerPersistsLastUsedAtAcrossRestart proves that a persistent grant's
// last use is written to the install record and rehydrated by Restore.
func TestManagerPersistsLastUsedAtAcrossRestart(t *testing.T) {
	manifest := managerManifest("acme.usage", []string{"commands"}, nil, nil)
	manager, store, validator, _ := managerFixture(t, manifest, nil, nil, &recordingAudit{})
	record := installForManager(t, manager, validator)
	ctx := context.Background()
	if err := manager.Enable(ctx, record.ID, []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
	}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	subject := appplugin.SubjectForInstalled(domainplugin.SourceLocalFile, record.ID)
	grant := domainplugin.PermissionGrant{
		Permission:  domainplugin.PermissionClipboardWrite,
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
	}
	if err := manager.SaveGrant(ctx, subject, grant); err != nil {
		t.Fatalf("SaveGrant: %v", err)
	}
	grantID := grant.Normalize().StableID()
	usedAt := time.Date(2026, 11, 12, 9, 30, 0, 0, time.UTC)
	if err := manager.TouchGrant(ctx, subject, grantID, usedAt); err != nil {
		t.Fatalf("TouchGrant: %v", err)
	}
	stored, ok, err := store.Record(ctx, record.ID)
	if err != nil || !ok {
		t.Fatalf("stored record: ok %v, err %v", ok, err)
	}
	storedGrant, ok := stored.GrantByID(grantID)
	if !ok || !storedGrant.LastUsedAt.Equal(usedAt) {
		t.Fatalf("stored last use = %v, want %s", storedGrant.LastUsedAt, usedAt)
	}

	restarted := appplugin.NewManager(
		fake.New(), fixedManifests{manifest: manifest}, &registrar{}, validator, store,
		appplugin.WithAudit(&recordingAudit{}),
		appplugin.WithManagerClock(func() time.Time {
			return time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		}),
	)
	t.Cleanup(func() { _ = restarted.Close(context.Background()) })
	if err := restarted.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	live, ok := restarted.Authority().GrantByID(subject, grantID)
	if !ok || !live.LastUsedAt.Equal(usedAt) {
		t.Fatalf("restored last use = %v, want %s", live.LastUsedAt, usedAt)
	}
}

// TestPerGrantRevocationClosesOnlyItsEventSubscription proves the per-grant
// sweep covers event subscriptions as well as terminal taps.
func TestPerGrantRevocationClosesOnlyItsEventSubscription(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	firstGrant := fixture.grant(domainplugin.PermissionEventsSubscribe, domainplugin.Scope{
		Kind: domainplugin.ScopeEvents, Event: string(domainplugin.EventHostChanged),
	})
	fixture.grant(domainplugin.PermissionEventsSubscribe, domainplugin.Scope{
		Kind: domainplugin.ScopeEvents, Event: string(domainplugin.EventSessionState),
	})
	first, err := fixture.session.EventsSubscribe(string(domainplugin.EventHostChanged))
	if err != nil {
		t.Fatalf("subscribe host.changed: %v", err)
	}
	second, err := fixture.session.EventsSubscribe(string(domainplugin.EventSessionState))
	if err != nil {
		t.Fatalf("subscribe session.state: %v", err)
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), firstGrant.StableID()); !ok {
		t.Fatal("the host.changed grant was not revoked")
	}
	if _, err := fixture.session.EventsPoll(first, 1); err == nil {
		t.Fatal("the revoked grant's subscription stayed readable")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("revoked subscription code = %q, want invalid", code)
	}
	if events, err := fixture.session.EventsPoll(second, 1); err != nil {
		t.Fatalf("the unrelated subscription stopped reading: %v", err)
	} else if len(events) != 0 {
		t.Fatalf("unrelated subscription events = %+v, want none", events)
	}
}

// TestPerGrantRevocationClearsOnlyItsVaultLease proves the per-grant sweep
// clears secret leases issued under the revoked grant.
func TestPerGrantRevocationClearsOnlyItsVaultLease(t *testing.T) {
	vault := appplugin.NewMemoryVaultFields()
	vault.DescriptorsByHost["db"] = []appplugin.VaultFieldDescriptor{
		{HostID: "db", Field: "password", Kind: "password", GuestDeliverable: true},
		{HostID: "db", Field: "token", Kind: "password", GuestDeliverable: true},
	}
	vault.Values["db/password"] = "first-secret"
	vault.Values["db/token"] = "second-secret"
	fixture := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Vault = vault
	})
	firstGrant := fixture.grant(domainplugin.PermissionVaultSecrets, domainplugin.Scope{
		Kind: domainplugin.ScopeVault, Host: "db", Field: "password",
	})
	fixture.grant(domainplugin.PermissionVaultSecrets, domainplugin.Scope{
		Kind: domainplugin.ScopeVault, Host: "db", Field: "token",
	})
	first, err := fixture.session.VaultLeaseIssue(context.Background(), "db", "password", 0, 0)
	if err != nil {
		t.Fatalf("issue password lease: %v", err)
	}
	second, err := fixture.session.VaultLeaseIssue(context.Background(), "db", "token", 0, 0)
	if err != nil {
		t.Fatalf("issue token lease: %v", err)
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), firstGrant.StableID()); !ok {
		t.Fatal("the password lease grant was not revoked")
	}
	if _, err := fixture.session.VaultLeaseRead(context.Background(), first.Handle); err == nil {
		t.Fatal("the revoked grant's lease stayed readable")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("revoked lease code = %q, want invalid", code)
	}
	value, err := fixture.session.VaultLeaseRead(context.Background(), second.Handle)
	if err != nil || string(value.Value) != "second-secret" {
		t.Fatalf("unrelated lease = %q, %v", value.Value, err)
	}
}

// blockingTerminalCatalog parks one Observe call until the test releases it,
// so a revocation can be driven while the host observe is in flight.
type blockingTerminalCatalog struct {
	*appplugin.MemoryTerminalCatalog
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *blockingTerminalCatalog) Observe(ctx context.Context,
	sessionID string) (appplugin.TerminalObservation, error) {
	c.once.Do(func() { close(c.entered) })
	select {
	case <-c.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return c.MemoryTerminalCatalog.Observe(ctx, sessionID)
}

// TestRevokeDuringInFlightObserveLeavesNoReadableTap proves the tap insertion
// revalidates the authorizing grant in the same critical section as the map
// insertion. A revocation whose sweep ran while Observe was blocked cannot
// leave a readable tap behind.
func TestRevokeDuringInFlightObserveLeavesNoReadableTap(t *testing.T) {
	t.Run("per-session grant", func(t *testing.T) {
		assertInFlightObserveRevoked(t,
			appplugin.SessionSummary{ID: "s1", Kind: "ssh", Title: "one"})
	})
	t.Run("provider-created session", func(t *testing.T) {
		// A Session created by the plugin's own connection provider needs no
		// per-session scope; the insertion still revalidates its active grants.
		assertInFlightObserveRevoked(t, appplugin.SessionSummary{
			ID: "s1", Kind: "ssh", Title: "one", ProviderCreatedBy: "acme.multi",
		})
	})
}

func assertInFlightObserveRevoked(t *testing.T, summary appplugin.SessionSummary) {
	t.Helper()
	catalog := &blockingTerminalCatalog{
		MemoryTerminalCatalog: appplugin.NewMemoryTerminalCatalog(
			[]appplugin.TerminalInfo{{SessionID: "s1", Title: "one"}},
			map[string][][]byte{"s1": {[]byte("secret")}},
		),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	sessions := appplugin.NewMemorySessionCatalog(summary)
	fixture := newMultiGrantFixtureWith(t, func(deps *appplugin.ServiceDeps) {
		deps.Sessions = sessions
		deps.Terminal = catalog
	})
	grant := fixture.grant(domainplugin.PermissionTerminalObserve, sessionGrant("s1"))

	type outcome struct {
		handle appplugin.Handle
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		handle, err := fixture.session.TerminalObserve("s1")
		done <- outcome{handle: handle, err: err}
	}()
	select {
	case <-catalog.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the observe did not reach the host terminal port")
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), grant.StableID()); !ok {
		t.Fatal("the observation grant was not revoked")
	}
	close(catalog.release)

	var got outcome
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("TerminalObserve did not return after the host port")
	}
	if got.err == nil {
		t.Fatalf("observe succeeded after revocation with handle %#x", uint64(got.handle))
	}
	if code := serviceErrorCode(t, got.err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("revoked observe code = %q, want invalid", code)
	}
	var revoked *appplugin.CapabilityRevokedError
	if !errors.As(got.err, &revoked) {
		t.Fatalf("revoked observe error = %v, want CapabilityRevokedError", got.err)
	}
	if got.handle != 0 {
		t.Fatalf("revoked observe issued handle %#x", uint64(got.handle))
	}
	if count := catalog.ObservationCount(); count != 0 {
		t.Fatalf("live observations = %d, want the rejected tap closed", count)
	}
	if _, _, _, err := fixture.session.TerminalRead(context.Background(), got.handle, 1); err == nil {
		t.Fatal("the rejected observe left a readable tap")
	}
}

// TestRevokeDuringInFlightDialLeavesNoUsableConnection proves the network
// commit revalidates the grants captured at dial start inside the insertion
// critical section. Per-grant revocation does not bump the epoch, so the
// captured grant set is the only proof the connection may be issued.
func TestRevokeDuringInFlightDialLeavesNoUsableConnection(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
	socket := newTestSocket("secret")
	entered := make(chan struct{})
	release := make(chan struct{})
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		close(entered)
		<-release
		return socket, nil
	}
	grant := fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "db.internal", Ports: []int{5432},
		Protocol: domainplugin.NetworkProtocolTCP,
	})

	type outcome struct {
		result appplugin.NetworkDialResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
			Host: "db.internal", Port: 5432, Protocol: domainplugin.NetworkProtocolTCP,
		})
		done <- outcome{result: result, err: err}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the dial did not reach the host transport")
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), grant.StableID()); !ok {
		t.Fatal("the dial grant was not revoked")
	}
	close(release)

	var got outcome
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("NetworkDial did not return after the broker")
	}
	if got.err == nil {
		t.Fatalf("dial succeeded after revocation with handle %#x", uint64(got.result.Handle))
	}
	var typed *appplugin.ServiceError
	if !errors.As(got.err, &typed) || typed.Code != appplugin.ServiceCodeInvalid {
		t.Fatalf("revoked dial error = %v, want an invalid ServiceError", got.err)
	}
	var revoked *appplugin.CapabilityRevokedError
	if !errors.As(got.err, &revoked) {
		t.Fatalf("revoked dial error = %v, want CapabilityRevokedError", got.err)
	}
	if got.result.Handle != 0 {
		t.Fatalf("revoked dial issued handle %#x", uint64(got.result.Handle))
	}
	if closed, _, _, _ := socket.state(); !closed {
		t.Fatal("a revoked dial left the broker socket open")
	}
	if _, err := fixture.session.NetworkRead(context.Background(), got.result.Handle, 1); err == nil {
		t.Fatal("a revoked dial left a readable connection")
	}
	if _, err := fixture.session.NetworkWrite(context.Background(), got.result.Handle, []byte("x")); err == nil {
		t.Fatal("a revoked dial left a writable connection")
	}
}

// TestNetworkConnectionSurvivesUntilItsLastCoveringGrantIsRevoked proves the
// per-grant sweep is multi-grant aware: two grants that both cover the dialed
// endpoint keep the connection live until the last one is revoked.
func TestNetworkConnectionSurvivesUntilItsLastCoveringGrantIsRevoked(t *testing.T) {
	fixture := newMultiGrantFixture(t)
	fixture.network.Addresses["db.internal"] = []netip.Addr{netip.MustParseAddr("10.0.0.7")}
	fixture.network.DialFunc = func(appplugin.NetworkDialTarget) (appplugin.ExternalSocket, error) {
		return newTestSocket(""), nil
	}
	first := fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "db.internal", Ports: []int{5432},
		Protocol: domainplugin.NetworkProtocolTCP,
	})
	second := fixture.grant(domainplugin.PermissionNetworkDial, domainplugin.Scope{
		Kind: domainplugin.ScopeNetwork, Host: "db.internal", Ports: []int{5432, 5433},
		Protocol: domainplugin.NetworkProtocolTCP,
	})
	conn, err := fixture.session.NetworkDial(context.Background(), appplugin.NetworkDialSpec{
		Host: "db.internal", Port: 5432, Protocol: domainplugin.NetworkProtocolTCP,
	})
	if err != nil {
		t.Fatalf("NetworkDial: %v", err)
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), first.StableID()); !ok {
		t.Fatal("the first covering grant was not revoked")
	}
	if _, err := fixture.session.NetworkWrite(context.Background(),
		conn.Handle, []byte("still-live")); err != nil {
		t.Fatalf("the connection did not stay live under its remaining grant: %v", err)
	}
	if _, ok := fixture.authority.RevokeGrant(fixture.subject(), second.StableID()); !ok {
		t.Fatal("the second covering grant was not revoked")
	}
	if _, err := fixture.session.NetworkWrite(context.Background(),
		conn.Handle, []byte("revoked")); err == nil {
		t.Fatal("a write succeeded after the last covering grant was revoked")
	} else if code := serviceErrorCode(t, err); code != appplugin.ServiceCodeInvalid {
		t.Fatalf("revoked connection code = %q, want invalid", code)
	}
}

// TestRequestOptionalPreservesExistingPersistentGrants proves the first-use
// optional path adds its grant instead of replacing every grant for the
// permission.
func TestRequestOptionalPreservesExistingPersistentGrants(t *testing.T) {
	rootC := canonicalDir(t)
	manifest := managerManifest("acme.manager", []string{"commands"},
		[]string{"files.read"}, map[string]domainplugin.Scope{
			"files.read": {Kind: domainplugin.ScopeFiles, Path: rootC,
				Access: domainplugin.FileAccessRead},
		})
	manager, store, validator, _ := managerFixture(t, manifest, nil, nil, &recordingAudit{})
	record := installForManager(t, manager, validator)
	ctx := context.Background()
	if err := manager.Enable(ctx, record.ID, []domainplugin.PermissionDecision{
		{Permission: domainplugin.PermissionCommands, Allow: true},
	}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	subject := appplugin.SubjectForInstalled(domainplugin.SourceLocalFile, record.ID)
	rootA := canonicalDir(t)
	rootB := canonicalDir(t)
	for _, root := range []string{rootA, rootB} {
		grant := domainplugin.PermissionGrant{
			Permission: domainplugin.PermissionFilesRead,
			Scope: domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: root,
				Access: domainplugin.FileAccessRead},
			Persistence: domainplugin.GrantPersistencePersistent,
			Origin:      domainplugin.GrantOriginConsent,
			Instance:    string(subject),
			GrantedAt:   time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC),
		}
		if err := manager.SaveGrant(ctx, subject, grant); err != nil {
			t.Fatalf("SaveGrant %s: %v", root, err)
		}
		manager.Authority().AddGrant(subject, grant)
	}
	if err := manager.RequestOptional(ctx, record.ID, domainplugin.PermissionFilesRead,
		domainplugin.Scope{}, true, false); err != nil {
		t.Fatalf("RequestOptional: %v", err)
	}

	stored, ok, err := store.Record(ctx, record.ID)
	if err != nil || !ok {
		t.Fatalf("record after RequestOptional: ok %v, err %v", ok, err)
	}
	assertFileGrantRoots(t, subject, stored.Grants, rootA, rootB, rootC)
	assertFileGrantRoots(t, subject,
		manager.Authority().GrantsFor(subject, domainplugin.PermissionFilesRead),
		rootA, rootB, rootC)
}

// TestRollbackPreservesExistingPersistentGrants proves a rollback that
// re-adds a permission keeps the sibling grants retained by the previous
// version.
func TestRollbackPreservesExistingPersistentGrants(t *testing.T) {
	rootA := canonicalDir(t)
	rootB := canonicalDir(t)
	scopes := map[string]domainplugin.Scope{
		"files.read": {
			Kind: domainplugin.ScopeFiles, Path: rootA,
			Access: domainplugin.FileAccessRead,
		},
	}
	registry, validator := newFakeRegistry(t, "fixture-registry",
		registryPluginSpec{
			id: "acme.notes", name: "Acme Notes", description: "Notebook",
			versions: []registryVersionSpec{
				{version: "1.0.0", channel: domainplugin.ChannelStable,
					required: []string{"commands", "files.read"}, scopes: scopes},
				{version: "1.1.0", channel: domainplugin.ChannelStable,
					required: []string{"commands"}},
			},
		},
	)
	manager, store := registryManager(t, registry, validator,
		managerManifest("acme.notes", []string{"commands", "files.read"}, nil, scopes),
		&recordingAudit{})
	ctx := context.Background()
	if _, err := manager.InstallFromRegistry(ctx, "acme.notes", "1.0.0", nil); err != nil {
		t.Fatalf("install: %v", err)
	}
	enableAll(t, manager, "acme.notes")
	subject := appplugin.SubjectForInstalled(domainplugin.SourceRegistry, "acme.notes")
	extra := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesRead,
		Scope: domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: rootB,
			Access: domainplugin.FileAccessRead},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC),
	}
	if err := manager.SaveGrant(ctx, subject, extra); err != nil {
		t.Fatalf("SaveGrant extra root: %v", err)
	}

	plan, err := manager.PlanUpdate(ctx, "acme.notes")
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if _, err := manager.ApplyUpdate(ctx, plan, nil); err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	restored, err := manager.Rollback(ctx, "acme.notes",
		[]domainplugin.PermissionDecision{{
			Permission: domainplugin.PermissionFilesRead, Allow: true,
		}})
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if !restored.Enabled {
		t.Fatal("the rollback left the plugin inactive")
	}
	assertFileGrantRoots(t, subject, restored.Grants, rootA, rootB)
	if err := manager.Authority().Check(subject,
		domainplugin.PermissionFilesRead, extra.Scope); err != nil {
		t.Fatalf("the sibling grant was dropped by the rollback: %v", err)
	}
	stored, ok, err := store.Record(ctx, "acme.notes")
	if err != nil || !ok {
		t.Fatalf("record after rollback: ok %v, err %v", ok, err)
	}
	assertFileGrantRoots(t, subject, stored.Grants, rootA, rootB)
}

// TestAppDirectoryReapprovalPreservesPersistentGrants proves a reviewed
// re-enable merges its decision-derived grants into the stored persistent
// grants instead of rebuilding the list from the manifest rows alone.
func TestAppDirectoryReapprovalPreservesPersistentGrants(t *testing.T) {
	ctx := context.Background()
	rootA := canonicalDir(t)
	rootB := canonicalDir(t)
	rootWrite := canonicalDir(t)
	manifest := managerManifest("acme.manager", []string{"commands", "files.read"}, nil,
		map[string]domainplugin.Scope{
			"files.read": {Kind: domainplugin.ScopeFiles, Path: rootA,
				Access: domainplugin.FileAccessRead},
		})
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, state, nil, nil)
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("first approval: %v", err)
	}
	subject := appplugin.SubjectForInstalled(domainplugin.SourceAppDirectory, manifest.ID)
	sibling := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesRead,
		Scope: domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: rootB,
			Access: domainplugin.FileAccessRead},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC),
	}
	undeclared := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesWrite,
		Scope: domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: rootWrite,
			Access: domainplugin.FileAccessWrite},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   time.Date(2026, 11, 12, 8, 5, 0, 0, time.UTC),
	}
	for _, grant := range []domainplugin.PermissionGrant{sibling, undeclared} {
		if err := manager.SaveGrant(ctx, subject, grant); err != nil {
			t.Fatalf("SaveGrant %s: %v", grant.Permission, err)
		}
		manager.Authority().AddGrant(subject, grant)
	}
	if err := manager.Disable(ctx, key); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("re-approval: %v", err)
	}

	stored, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok {
		t.Fatalf("record after re-approval: ok %v, err %v", ok, err)
	}
	assertFileGrantRoots(t, subject, stored.Grants, rootA, rootB)
	assertGrantPresent(t, stored.Grants, undeclared)
	assertFileGrantRoots(t, subject,
		manager.Authority().GrantsFor(subject, domainplugin.PermissionFilesRead),
		rootA, rootB)
	assertGrantPresent(t,
		manager.Authority().GrantsFor(subject, domainplugin.PermissionFilesWrite),
		undeclared)
}

// TestRollbackPreservesUndeclaredPersistentGrants proves a rollback restores
// every persistent grant retained by the previous version, including a
// permission neither the retained nor the current manifest declares.
func TestRollbackPreservesUndeclaredPersistentGrants(t *testing.T) {
	rootWrite := canonicalDir(t)
	registry, validator := newFakeRegistry(t, "fixture-registry",
		registryPluginSpec{
			id: "acme.notes", name: "Acme Notes", description: "Notebook",
			versions: []registryVersionSpec{
				{version: "1.0.0", channel: domainplugin.ChannelStable,
					required: []string{"commands"}},
				{version: "1.1.0", channel: domainplugin.ChannelStable,
					required: []string{"commands"}},
			},
		},
	)
	manager, store := registryManager(t, registry, validator,
		managerManifest("acme.notes", []string{"commands"}, nil, nil),
		&recordingAudit{})
	ctx := context.Background()
	if _, err := manager.InstallFromRegistry(ctx, "acme.notes", "1.0.0", nil); err != nil {
		t.Fatalf("install: %v", err)
	}
	enableAll(t, manager, "acme.notes")
	subject := appplugin.SubjectForInstalled(domainplugin.SourceRegistry, "acme.notes")
	undeclared := domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionFilesWrite,
		Scope: domainplugin.Scope{Kind: domainplugin.ScopeFiles, Path: rootWrite,
			Access: domainplugin.FileAccessWrite},
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent,
		Instance:    string(subject),
		GrantedAt:   time.Date(2026, 11, 12, 8, 10, 0, 0, time.UTC),
	}
	if err := manager.SaveGrant(ctx, subject, undeclared); err != nil {
		t.Fatalf("SaveGrant files.write: %v", err)
	}
	plan, err := manager.PlanUpdate(ctx, "acme.notes")
	if err != nil {
		t.Fatalf("PlanUpdate: %v", err)
	}
	if _, err := manager.ApplyUpdate(ctx, plan, nil); err != nil {
		t.Fatalf("ApplyUpdate: %v", err)
	}
	restored, err := manager.Rollback(ctx, "acme.notes", nil)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if !restored.Enabled {
		t.Fatal("the rollback left the plugin inactive")
	}
	assertGrantPresent(t, restored.Grants, undeclared)
	if err := manager.Authority().Check(subject,
		domainplugin.PermissionFilesWrite, undeclared.Scope); err != nil {
		t.Fatalf("the undeclared grant was dropped by the rollback: %v", err)
	}
	stored, ok, err := store.Record(ctx, "acme.notes")
	if err != nil || !ok {
		t.Fatalf("record after rollback: ok %v, err %v", ok, err)
	}
	assertGrantPresent(t, stored.Grants, undeclared)
}

// assertGrantPresent checks that grants holds exactly one grant with want's
// stable id, permission, and scope.
func assertGrantPresent(t *testing.T,
	grants []domainplugin.PermissionGrant, want domainplugin.PermissionGrant) {
	t.Helper()
	id := want.StableID()
	count := 0
	for _, grant := range grants {
		if grant.StableID() != id {
			continue
		}
		count++
		if grant.Permission != want.Permission || !grant.Scope.Equal(want.Scope) {
			t.Fatalf("grant %s = %+v, want permission %s scope %+v",
				id, grant, want.Permission, want.Scope)
		}
	}
	if count != 1 {
		t.Fatalf("grant %s (%s %+v) appears %d times, want once: %+v",
			id, want.Permission, want.Scope, count, grants)
	}
}

// assertFileGrantRoots checks that grants holds exactly one files.read grant
// for each expected canonical root and nothing else.
func assertFileGrantRoots(t *testing.T, subject appplugin.AuthoritySubject,
	grants []domainplugin.PermissionGrant, roots ...string) {
	t.Helper()
	seen := make(map[string]bool, len(roots))
	ids := make(map[string]bool, len(roots))
	count := 0
	for _, grant := range grants {
		if grant.Permission != domainplugin.PermissionFilesRead {
			continue
		}
		if grant.Instance != "" && grant.Instance != string(subject) {
			t.Fatalf("files.read grant for another instance: %+v", grant)
		}
		count++
		id := grant.StableID()
		if ids[id] {
			t.Fatalf("duplicate files.read grant %s: %+v", id, grant)
		}
		ids[id] = true
		seen[grant.Scope.Path] = true
	}
	if count != len(roots) || len(seen) != len(roots) {
		t.Fatalf("files.read roots = %v (%d grants), want exactly %v", seen, count, roots)
	}
	for _, root := range roots {
		if !seen[root] {
			t.Fatalf("files.read roots = %v, want %s", seen, root)
		}
	}
}
