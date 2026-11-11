package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

const (
	profileServiceOwner = "acme.data"
	profileServiceFiber = domainplugin.FiberID("fiber-profile-owner")
)

// profileServiceInvoker satisfies registration without exercising provider
// methods; these tests cover the profile service boundary only.
type profileServiceInvoker struct{}

func (profileServiceInvoker) SupportsDataProvider() bool { return true }

func (profileServiceInvoker) InvokeDataProvider(context.Context,
	DataProviderRequest) ([]byte, error) {
	return nil, errors.New("data provider calls are not used in profile service tests")
}

type profileServiceAudit struct {
	mu     sync.Mutex
	events []domainplugin.AuditEvent
}

func (a *profileServiceAudit) Record(event domainplugin.AuditEvent) {
	a.mu.Lock()
	a.events = append(a.events, event)
	a.mu.Unlock()
}

func (a *profileServiceAudit) Close() error { return nil }

func (a *profileServiceAudit) snapshot() []domainplugin.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]domainplugin.AuditEvent(nil), a.events...)
}

func (a *profileServiceAudit) hasReason(reason string) bool {
	for _, event := range a.snapshot() {
		if event.Reason == reason {
			return true
		}
	}
	return false
}

func (a *profileServiceAudit) encoded() string {
	encoded, _ := json.Marshal(a.snapshot())
	return string(encoded)
}

type profileServiceClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *profileServiceClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *profileServiceClock) Advance(delta time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(delta)
	c.mu.Unlock()
}

type profileServiceFixture struct {
	host      *HostServices
	session   *ServiceSession
	authority *Authority
	subject   AuthoritySubject
	dataHost  *DataProviderHost
	profiles  *MemoryDataProfileStore
	secrets   *MemoryDataProfileSecrets
	audit     *profileServiceAudit
	clock     *profileServiceClock
}

func profileServiceContribution() domainplugin.DataProvider {
	return domainplugin.DataProvider{
		ID:   "warehouse",
		Name: "Warehouse",
		Capabilities: domainplugin.DataCapabilities{
			Family: domainplugin.DataFamilyTabular,
		},
		ProfileFields: []domainplugin.DataProfileField{
			{Key: "endpoint", Label: "Endpoint", Kind: domainplugin.DataProfileFieldText, Required: true},
			{Key: "password", Label: "Password", Kind: domainplugin.DataProfileFieldText, Required: true, Secret: true},
			{Key: "token", Label: "Token", Kind: domainplugin.DataProfileFieldText, Secret: true},
			{Key: "tls", Label: "TLS", Kind: domainplugin.DataProfileFieldBoolean},
		},
	}
}

func profileServiceDraft() domainplugin.DataProfileDraft {
	return domainplugin.DataProfileDraft{
		Label:    "Reporting",
		Provider: domainplugin.QualifiedDataProviderID(profileServiceOwner, "warehouse"),
		Mode:     domainplugin.DataModeReadWrite,
		Fields: map[string]string{
			"endpoint": "warehouse.example.test:443",
			"tls":      "true",
		},
		Secrets: map[string]string{"password": "hunter2", "token": "tok-1"},
	}
}

func newProfileServiceFixture(t *testing.T, limits ServiceLimits) *profileServiceFixture {
	t.Helper()
	clock := &profileServiceClock{
		now: time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC),
	}
	audit := &profileServiceAudit{}
	profiles := NewMemoryDataProfileStore()
	secrets := NewMemoryDataProfileSecrets()
	next := 0
	dataHost := NewDataProviderHost(DataHostOptions{
		Audit:    audit,
		Now:      clock.Now,
		Profiles: profiles,
		Secrets:  secrets,
		NewProfileID: func() string {
			next++
			return "profile-" + strconv.Itoa(next)
		},
	})
	owner := PluginRef{ID: profileServiceOwner, Version: "1.0.0", Source: domainplugin.SourceLocalFile}
	if _, err := dataHost.Register(profileServiceFiber, owner,
		profileServiceContribution(), domainplugin.DataModeFull, profileServiceInvoker{}); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	authority := NewAuthority()
	host := NewHostServices(ServiceDeps{
		Authority: authority, Audit: audit, Now: clock.Now,
		DataProfiles: dataHost, Limits: limits,
	})
	session := host.Open(owner, profileServiceFiber, nil)
	session.BindHandles(NewHandleTable(MaxHandles))
	subject := SubjectForRef(owner)
	authority.Grant(subject, domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionDataProfilesOwn,
		Scope:      domainplugin.Scope{},
	})
	t.Cleanup(func() {
		host.CloseAll()
		dataHost.Close()
	})
	return &profileServiceFixture{
		host: host, session: session, authority: authority, subject: subject,
		dataHost: dataHost, profiles: profiles, secrets: secrets,
		audit: audit, clock: clock,
	}
}

// openSession opens a second plugin session on the same host and grants it the
// same unscoped profile permission.
func (f *profileServiceFixture) openSession(t *testing.T, pluginID string) *ServiceSession {
	t.Helper()
	ref := PluginRef{ID: pluginID, Version: "1.0.0", Source: domainplugin.SourceLocalFile}
	session := f.host.Open(ref, domainplugin.FiberID("fiber-"+pluginID), nil)
	session.BindHandles(NewHandleTable(MaxHandles))
	f.authority.Grant(SubjectForRef(ref), domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionDataProfilesOwn,
		Scope:      domainplugin.Scope{},
	})
	return session
}

// openOwnFiber opens another fiber for the fixture's own plugin. The fiber
// shares the plugin subject and its grants but owns a separate lease map.
func (f *profileServiceFixture) openOwnFiber(t *testing.T, fiber domainplugin.FiberID) *ServiceSession {
	t.Helper()
	ref := PluginRef{ID: profileServiceOwner, Version: "1.0.0", Source: domainplugin.SourceLocalFile}
	session := f.host.Open(ref, fiber, nil)
	session.BindHandles(NewHandleTable(MaxHandles))
	return session
}

func profileServiceCode(t *testing.T, err error) string {
	t.Helper()
	var service *ServiceError
	if !errors.As(err, &service) {
		t.Fatalf("error = %v, want a service error", err)
	}
	return service.Code
}

func TestDataProfilesServiceOwnerScopedLifecycle(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})
	ctx := context.Background()

	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID == "" || created.Provider !=
		domainplugin.QualifiedDataProviderID(profileServiceOwner, "warehouse") {
		t.Fatalf("created = %+v", created)
	}
	if created.SecretRefs["password"] == "" || created.SecretRefs["token"] == "" {
		t.Fatalf("secret refs = %+v", created.SecretRefs)
	}
	if _, ok := created.Fields["password"]; ok {
		t.Fatalf("a secret field leaked into fields: %+v", created.Fields)
	}
	encoded, _ := json.Marshal(created)
	for _, secret := range []string{"hunter2", "tok-1"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("create view leaked plaintext %q: %s", secret, encoded)
		}
	}

	list, err := fixture.session.DataProfilesList(ctx)
	if err != nil || len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	got, err := fixture.session.DataProfilesGet(ctx, created.ID)
	if err != nil || got.Label != "Reporting" || got.Fields["endpoint"] == "" {
		t.Fatalf("get = %+v, %v", got, err)
	}

	resolution, err := fixture.session.DataProfilesResolve(ctx, created.ID)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolution.Profile.SecretRefs != nil {
		t.Fatalf("resolution carried secret references: %+v", resolution.Profile.SecretRefs)
	}
	if len(resolution.Leases) != 2 {
		t.Fatalf("leases = %+v, want one per secret", resolution.Leases)
	}
	if resolution.Leases["password"].ExpiresAt.Sub(fixture.clock.Now()) > 60*time.Second {
		t.Fatalf("lease expiry = %v, want at most 60s", resolution.Leases["password"].ExpiresAt)
	}
	encoded, _ = json.Marshal(resolution)
	for _, secret := range []string{"hunter2", "tok-1", "memory:"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("resolution leaked %q: %s", secret, encoded)
		}
	}
	value, err := fixture.session.VaultLeaseRead(ctx, resolution.Leases["password"].Handle)
	if err != nil || string(value.Value) != "hunter2" {
		t.Fatalf("lease read = %q, %v", value.Value, err)
	}

	updated, err := fixture.session.DataProfilesUpdate(ctx, created.ID,
		domainplugin.DataProfileDraft{
			Label: "Reporting v2",
			Fields: map[string]string{
				"endpoint": "warehouse.example.test:8443",
				"tls":      "false",
			},
			Secrets:      map[string]string{"password": "hunter3"},
			ClearSecrets: []string{"token"},
		})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Label != "Reporting v2" || updated.SecretRefs["token"] != "" {
		t.Fatalf("updated = %+v", updated)
	}
	if _, err := fixture.secrets.Get(ctx, created.SecretRefs["token"]); !errors.Is(err, ErrDataSecretNotFound) {
		t.Fatalf("cleared token ref = %v, want not found", err)
	}
	if value, err := fixture.secrets.Get(ctx, updated.SecretRefs["password"]); err != nil || value != "hunter3" {
		t.Fatalf("rewritten password = %q, %v", value, err)
	}

	if err := fixture.session.DataProfilesDelete(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := fixture.profiles.Get(ctx, created.ID); !errors.Is(err, ErrDataProfileNotFound) {
		t.Fatalf("profile after delete = %v, want not found", err)
	}
	for _, ref := range updated.SecretRefs {
		if _, err := fixture.secrets.Get(ctx, ref); !errors.Is(err, ErrDataSecretNotFound) {
			t.Fatalf("secret ref %q after delete = %v, want not found", ref, err)
		}
	}
	if _, err := fixture.session.VaultLeaseRead(ctx, resolution.Leases["password"].Handle); err == nil {
		t.Fatal("delete left a readable profile lease")
	}

	for _, reason := range []string{
		"data_profiles.create:ok", "data_profiles.list:ok", "data_profiles.get:ok",
		"data_profiles.resolve:ok", "data_profiles.update:ok", "data_profiles.delete:ok",
		"vault.lease_issue:ok", "vault.lease_read:ok",
		"data.profile.create:ok", "data.secret:ok", "data.profile.delete:ok",
	} {
		if !fixture.audit.hasReason(reason) {
			t.Errorf("missing audit reason %q", reason)
		}
	}
	audit := fixture.audit.encoded()
	for _, secret := range []string{"hunter2", "hunter3", "tok-1"} {
		if strings.Contains(audit, secret) {
			t.Fatalf("audit leaked plaintext %q: %s", secret, audit)
		}
	}
}

func TestDataProfilesServiceIsolatesPlugins(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})
	ctx := context.Background()
	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	resolution, err := fixture.session.DataProfilesResolve(ctx, created.ID)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	other := fixture.openSession(t, "other.plugin")

	if _, err := other.DataProfilesGet(ctx, created.ID); profileServiceCode(t, err) != ServiceCodeNotFound {
		t.Fatalf("foreign get code = %q, err = %v", profileServiceCode(t, err), err)
	}
	if _, err := other.DataProfilesResolve(ctx, created.ID); profileServiceCode(t, err) != ServiceCodeNotFound {
		t.Fatalf("foreign resolve err = %v", err)
	}
	if _, err := other.DataProfilesUpdate(ctx, created.ID,
		domainplugin.DataProfileDraft{Label: "Hijacked"}); profileServiceCode(t, err) != ServiceCodeNotFound {
		t.Fatalf("foreign update err = %v", err)
	}
	if err := other.DataProfilesDelete(ctx, created.ID); profileServiceCode(t, err) != ServiceCodeNotFound {
		t.Fatalf("foreign delete err = %v", err)
	}
	if list, err := other.DataProfilesList(ctx); err != nil || len(list) != 0 {
		t.Fatalf("foreign list = %+v, %v", list, err)
	}
	if _, err := other.DataProfilesCreate(ctx, profileServiceDraft()); profileServiceCode(t, err) != ServiceCodeDenied {
		t.Fatalf("foreign create err = %v", err)
	}
	if _, err := other.VaultLeaseRead(ctx, resolution.Leases["password"].Handle); profileServiceCode(t, err) != ServiceCodeInvalid {
		t.Fatalf("foreign lease read err = %v", err)
	}
	if _, err := fixture.session.DataProfilesGet(ctx, created.ID); err != nil {
		t.Fatalf("owner lost access after foreign attempts: %v", err)
	}
}

func TestDataProfilesResolveLeaseTTLAndRevocation(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})
	ctx := context.Background()
	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	resolution, err := fixture.session.DataProfilesResolve(ctx, created.ID)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	handle := resolution.Leases["token"].Handle

	fixture.clock.Advance(59 * time.Second)
	if _, err := fixture.session.VaultLeaseRead(ctx, handle); err != nil {
		t.Fatalf("lease read before expiry: %v", err)
	}
	fixture.clock.Advance(2 * time.Second)
	if _, err := fixture.session.VaultLeaseRead(ctx, handle); profileServiceCode(t, err) != ServiceCodeInvalid {
		t.Fatalf("expired lease read err = %v", err)
	}

	resolution, err = fixture.session.DataProfilesResolve(ctx, created.ID)
	if err != nil {
		t.Fatalf("second resolve: %v", err)
	}
	handle = resolution.Leases["password"].Handle
	fixture.authority.Revoke(fixture.subject, domainplugin.PermissionDataProfilesOwn)
	// Revocation destroys every stateful handle before any later read, so the
	// lease is invalid rather than merely denied.
	if _, err := fixture.session.VaultLeaseRead(ctx, handle); profileServiceCode(t, err) != ServiceCodeInvalid {
		t.Fatalf("revoked lease read err = %v", err)
	}

	fixture.authority.Grant(fixture.subject, domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionDataProfilesOwn,
		Scope:      domainplugin.Scope{},
	})
	resolution, err = fixture.session.DataProfilesResolve(ctx, created.ID)
	if err != nil {
		t.Fatalf("third resolve: %v", err)
	}
	fixture.session.revokeHandles()
	if _, err := fixture.session.VaultLeaseRead(ctx, resolution.Leases["password"].Handle); profileServiceCode(t, err) != ServiceCodeInvalid {
		t.Fatalf("unloaded lease read err = %v", err)
	}
}

func TestDataProfilesResolveLeaseQuotaIsAtomic(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{SecretLeases: 1})
	ctx := context.Background()
	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := fixture.session.DataProfilesResolve(ctx, created.ID); profileServiceCode(t, err) != ServiceCodeLimit {
		t.Fatalf("over-quota resolve err = %v", err)
	}
	if len(fixture.session.leases) != 0 || fixture.session.pendingLeases != 0 {
		t.Fatalf("failed resolve leaked leases=%d pending=%d",
			len(fixture.session.leases), fixture.session.pendingLeases)
	}
	if fixture.audit.hasReason("vault.lease_issue:ok") {
		t.Fatal("a failed whole-set resolve issued a lease")
	}

	// One secret fits the quota, proving the failed reservation released every
	// slot it took.
	draft := profileServiceDraft()
	draft.Secrets = map[string]string{"password": "hunter2"}
	single, err := fixture.session.DataProfilesCreate(ctx, draft)
	if err != nil {
		t.Fatalf("create single-secret profile: %v", err)
	}
	resolution, err := fixture.session.DataProfilesResolve(ctx, single.ID)
	if err != nil || len(resolution.Leases) != 1 {
		t.Fatalf("single-secret resolve = %+v, %v", resolution.Leases, err)
	}
}

func TestDataProfilesDeleteEventTargetsOwner(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})
	ctx := context.Background()
	eventScope := domainplugin.Scope{
		Kind: domainplugin.ScopeEvents, Event: string(domainplugin.EventDataProfileDeleted),
	}
	fixture.authority.Grant(fixture.subject, domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionEventsSubscribe, Scope: eventScope,
	})
	ownerSubscription, err := fixture.session.EventsSubscribe(string(domainplugin.EventDataProfileDeleted))
	if err != nil {
		t.Fatalf("owner subscribe: %v", err)
	}
	other := fixture.openSession(t, "other.plugin")
	fixture.authority.Grant(other.subject, domainplugin.PermissionGrant{
		Permission: domainplugin.PermissionEventsSubscribe, Scope: eventScope,
	})
	otherSubscription, err := other.EventsSubscribe(string(domainplugin.EventDataProfileDeleted))
	if err != nil {
		t.Fatalf("other subscribe: %v", err)
	}

	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := fixture.session.DataProfilesDelete(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	events, err := fixture.session.EventsPoll(ownerSubscription, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("owner events = %+v, %v", events, err)
	}
	if events[0].Type != domainplugin.EventDataProfileDeleted {
		t.Fatalf("event type = %q", events[0].Type)
	}
	var payload domainplugin.DataProfileDeletedEvent
	if err := json.Unmarshal(events[0].Data, &payload); err != nil || payload.ProfileID != created.ID {
		t.Fatalf("event payload = %s, %v", events[0].Data, err)
	}
	if events, err := other.EventsPoll(otherSubscription, 0); err != nil || len(events) != 0 {
		t.Fatalf("foreign subscriber events = %+v, %v", events, err)
	}
}

func TestDispatcherDataProfilesWireContract(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})

	envelope := callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodCreate,
		`{"label":"Reporting","provider":"plugin.acme.data.warehouse",`+
			`"mode":"read-write","via_host":"","fields":{"endpoint":"warehouse.example.test:443"},`+
			`"secrets":{"password":"hunter2"}}`)
	data := dispatchData(t, envelope)
	profile, _ := data["profile"].(map[string]any)
	id, _ := profile["id"].(string)
	if id == "" {
		t.Fatalf("create data = %+v", data)
	}
	refs, _ := profile["secret_refs"].(map[string]any)
	if refs["password"] == nil {
		t.Fatalf("create secret_refs = %+v", profile)
	}
	if strings.Contains(string(envelope.Data), "hunter2") {
		t.Fatalf("create envelope leaked plaintext: %s", envelope.Data)
	}

	list := dispatchData(t, callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodList, `{}`))
	if profiles, _ := list["profiles"].([]any); len(profiles) != 1 {
		t.Fatalf("list data = %+v", list)
	}
	got := dispatchData(t, callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodGet, `{"id":"`+id+`"}`))
	if gotProfile, _ := got["profile"].(map[string]any); gotProfile["id"] != id {
		t.Fatalf("get data = %+v", got)
	}

	resolveEnvelope := callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodResolve, `{"id":"`+id+`"}`)
	resolved := dispatchData(t, resolveEnvelope)
	leases, _ := resolved["leases"].(map[string]any)
	password, _ := leases["password"].(map[string]any)
	handle, _ := password["handle"].(string)
	if handle == "" || password["expires_at"] == "" {
		t.Fatalf("resolve data = %+v", resolved)
	}
	profileMap, _ := resolved["profile"].(map[string]any)
	if _, present := profileMap["secret_refs"]; present {
		t.Fatalf("resolve profile carried secret refs: %+v", profileMap)
	}
	if strings.Contains(string(resolveEnvelope.Data), "hunter2") ||
		strings.Contains(string(resolveEnvelope.Data), "memory:") {
		t.Fatalf("resolve leaked secret material: %s", resolveEnvelope.Data)
	}
	read := dispatchData(t, callDispatch(t, fixture.session, ServiceVault,
		domainpluginabi.VaultMethodLeaseRead, `{"handle":"`+handle+`"}`))
	if read["value"] == nil {
		t.Fatalf("lease read data = %+v", read)
	}

	updated := dispatchData(t, callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodUpdate,
		`{"id":"`+id+`","label":"Renamed","fields":{"endpoint":"warehouse.example.test:443"}}`))
	if updatedProfile, _ := updated["profile"].(map[string]any); updatedProfile["label"] != "Renamed" {
		t.Fatalf("update data = %+v", updated)
	}
	callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodDelete, `{"id":"`+id+`"}`)

	missing := callDispatch(t, fixture.session, ServiceDataProfiles,
		domainpluginabi.DataProfilesMethodGet, `{"id":"`+id+`"}`)
	if missing.Code != ServiceCodeNotFound {
		t.Fatalf("get after delete code = %q", missing.Code)
	}
}

func TestDataProfilesDeleteRevokesLeasesAcrossPluginFibers(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})
	ctx := context.Background()
	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	other := fixture.openOwnFiber(t, domainplugin.FiberID("fiber-profile-owner-2"))
	resolution, err := other.DataProfilesResolve(ctx, created.ID)
	if err != nil {
		t.Fatalf("resolve on the second fiber: %v", err)
	}
	handle := resolution.Leases["password"].Handle
	if _, err := other.VaultLeaseRead(ctx, handle); err != nil {
		t.Fatalf("second-fiber lease before delete: %v", err)
	}
	if err := fixture.session.DataProfilesDelete(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// Delete runs on the first fiber; the second fiber's lease must die too.
	if _, err := other.VaultLeaseRead(ctx, handle); profileServiceCode(t, err) != ServiceCodeInvalid {
		t.Fatalf("second-fiber lease after delete err = %v, want invalid", err)
	}
}

func TestDataProfilesSecretReadFailsClosedWithoutLiveProvider(t *testing.T) {
	fixture := newProfileServiceFixture(t, ServiceLimits{})
	ctx := context.Background()
	created, err := fixture.session.DataProfilesCreate(ctx, profileServiceDraft())
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	provider, ok := fixture.dataHost.Lookup(created.Provider)
	if !ok {
		t.Fatalf("provider %q is not registered", created.Provider)
	}
	if err := fixture.dataHost.Unregister(provider); err != nil {
		t.Fatalf("unregister provider: %v", err)
	}
	_, err = fixture.dataHost.ProfileSecretValue(ctx, profileServiceOwner, created.ID, "password")
	var dataErr *DataError
	if !errors.As(err, &dataErr) || dataErr.Kind != DataErrorUnavailable {
		t.Fatalf("secret read without a live provider = %v, want unavailable", err)
	}
}
