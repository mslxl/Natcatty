package plugin_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/application/plugin/fake"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// fakeAppDirectory is an in-memory AppDirectorySource. It never seeds user
// data: Scan returns exactly the entries the test provides.
type fakeAppDirectory struct {
	mu       sync.Mutex
	entries  []appplugin.AppDirectoryEntry
	writable bool
	removed  []string
	order    *[]string
	scanErr  error

	stageFn        func(source string) (appplugin.AppDirectoryStagedPackage, error)
	replaceFn      func(staged, target string) error
	discardErr     error
	reconcileErr   error
	staged         []string
	replaceCall    []string
	discarded      []string
	reconcileCalls [][]string
}

func (s *fakeAppDirectory) Scan(ctx context.Context) ([]appplugin.AppDirectoryEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scanErr != nil {
		return nil, s.scanErr
	}
	return append([]appplugin.AppDirectoryEntry(nil), s.entries...), nil
}

func (s *fakeAppDirectory) Writable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writable
}

// ReconcilePackages records the manager's recovery call, including the staged
// copies an open review still owns.
func (s *fakeAppDirectory) ReconcilePackages(ctx context.Context,
	keepStaged []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reconcileCalls = append(s.reconcileCalls,
		append([]string(nil), keepStaged...))
	return s.reconcileErr
}

func (s *fakeAppDirectory) reconciledKeepSets() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]string, 0, len(s.reconcileCalls))
	for _, keep := range s.reconcileCalls {
		out = append(out, append([]string(nil), keep...))
	}
	return out
}

func (s *fakeAppDirectory) RemovePackage(ctx context.Context,
	directory string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	writable := s.writable
	s.mu.Unlock()
	if !writable {
		return &appplugin.ReadOnlyAppDirectoryError{Path: directory}
	}
	s.mu.Lock()
	if s.order != nil {
		*s.order = append(*s.order, "package")
	}
	s.removed = append(s.removed, directory)
	out := s.entries[:0]
	for _, entry := range s.entries {
		if entry.Directory != directory {
			out = append(out, entry)
		}
	}
	s.entries = out
	s.mu.Unlock()
	_ = os.RemoveAll(directory)
	return nil
}

// StageUpdate runs the test's staging hook. A fake without a hook reports
// that it cannot stage, which is distinct from a malformed selected package.
func (s *fakeAppDirectory) StageUpdate(ctx context.Context,
	source string) (appplugin.AppDirectoryStagedPackage, error) {
	if err := ctx.Err(); err != nil {
		return appplugin.AppDirectoryStagedPackage{}, err
	}
	s.mu.Lock()
	stage := s.stageFn
	writable := s.writable
	s.mu.Unlock()
	if !writable {
		return appplugin.AppDirectoryStagedPackage{},
			&appplugin.ReadOnlyAppDirectoryError{Path: source}
	}
	if stage == nil {
		return appplugin.AppDirectoryStagedPackage{}, errors.New("no staged package")
	}
	staged, err := stage(source)
	if err != nil {
		return appplugin.AppDirectoryStagedPackage{}, err
	}
	s.mu.Lock()
	s.staged = append(s.staged, staged.Directory)
	s.mu.Unlock()
	return staged, nil
}

// ReplacePackage runs the test's publication hook, defaulting to a real
// rename so the staged directory behaves like one filesystem.
func (s *fakeAppDirectory) ReplacePackage(ctx context.Context, staged, target,
	expectDigest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	replace := s.replaceFn
	s.replaceCall = append(s.replaceCall, staged+"|"+target+"|"+expectDigest)
	s.mu.Unlock()
	if replace != nil {
		return replace(staged, target)
	}
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	return os.Rename(staged, target)
}

// DiscardStaged removes the staged directory and records the call.
func (s *fakeAppDirectory) DiscardStaged(ctx context.Context, staged string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.discarded = append(s.discarded, staged)
	err := s.discardErr
	s.mu.Unlock()
	_ = os.RemoveAll(staged)
	return err
}

func (s *fakeAppDirectory) stagedPackages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.staged...)
}

func (s *fakeAppDirectory) discardedPackages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.discarded...)
}

func (s *fakeAppDirectory) setEntries(entries ...appplugin.AppDirectoryEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append([]appplugin.AppDirectoryEntry(nil), entries...)
}

func (s *fakeAppDirectory) removedPackages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.removed...)
}

// trackingRuntime counts live instances so a test can prove disable and a
// changed digest unload the plugin rather than leaving it running.
type trackingRuntime struct {
	appplugin.Runtime
	mu     sync.Mutex
	active int
}

func newTrackingRuntime() *trackingRuntime {
	return &trackingRuntime{Runtime: fake.New()}
}

func (r *trackingRuntime) Instantiate(ctx context.Context, spec appplugin.ModuleSpec,
	sink appplugin.HostSink) (appplugin.Instance, error) {
	instance, err := r.Runtime.Instantiate(ctx, spec, sink)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.active++
	r.mu.Unlock()
	return &trackedInstance{Instance: instance, done: r.release}, nil
}

func (r *trackingRuntime) release() {
	r.mu.Lock()
	r.active--
	r.mu.Unlock()
}

func (r *trackingRuntime) activeInstances() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active
}

type trackedInstance struct {
	appplugin.Instance
	done func()
	once sync.Once
}

func (i *trackedInstance) Close(ctx context.Context) error {
	err := i.Instance.Close(ctx)
	i.once.Do(i.done)
	return err
}

// unavailableRuntime reports that this platform has no plugin engine.
type unavailableRuntime struct {
	appplugin.Runtime
}

func (unavailableRuntime) RuntimeStatus() appplugin.RuntimeStatus {
	return appplugin.RuntimeStatus{
		GOOS: "plan9", GOARCH: "mips", Engine: appplugin.EngineUnavailable,
		Reason: "no WebAssembly engine",
	}
}

// tolerantStore tolerates purging plugin data that was never installed, the
// way the on-disk store does for an app-directory package. It can also append
// to a shared ordering log so purge ordering is observable.
type tolerantStore struct {
	*memoryStore
	purged []string
	order  *[]string
}

func (s *tolerantStore) PurgeData(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.purged = append(s.purged, id)
	if s.order != nil {
		*s.order = append(*s.order, "private-storage")
	}
	return os.RemoveAll(s.DataDir(id))
}

type orderingPluginDataPurger struct{ order *[]string }

func (p orderingPluginDataPurger) PurgePluginData(context.Context, string) error {
	*p.order = append(*p.order, "plugin-data")
	return nil
}

type orderingProfilePurger struct{ order *[]string }

func (p orderingProfilePurger) PurgeProviderProfiles(context.Context, string) (int, error) {
	*p.order = append(*p.order, "profiles")
	return 0, nil
}

func appDirectoryManifest(id string) domainplugin.Manifest {
	manifest := managerManifest(id, []string{"commands", "views"}, nil, nil)
	manifest.Contributions.Views = []domainplugin.ViewContribution{{
		ID: "counter", Title: "Counter", Placements: domainplugin.Placements(),
	}}
	return manifest
}

func appDirectoryEntry(t *testing.T, manifest domainplugin.Manifest,
	digest, problem string) appplugin.AppDirectoryEntry {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "plugin.wasm"),
		fixtureModule, 0o644); err != nil {
		t.Fatal(err)
	}
	return appplugin.AppDirectoryEntry{
		Directory: directory, ID: manifest.ID, Manifest: manifest,
		Digest: digest, Problem: problem,
	}
}

func allowDecisions(manifest domainplugin.Manifest) []domainplugin.PermissionDecision {
	required, _, err := manifest.Permissions.Requests()
	if err != nil {
		panic(err)
	}
	out := make([]domainplugin.PermissionDecision, 0, len(required))
	for _, request := range required {
		out = append(out, domainplugin.PermissionDecision{
			Permission: request.Permission, Scope: request.Scope, Allow: true,
		})
	}
	return out
}

// reviewedEnable approves a package the way the Settings surface does: the
// review binds the digest, then the enable submits the reviewed decisions.
func reviewedEnable(t *testing.T, manager *appplugin.Manager, key string,
	manifest domainplugin.Manifest) error {
	t.Helper()
	if _, err := manager.Review(context.Background(), key); err != nil {
		return err
	}
	return manager.Enable(context.Background(), key, allowDecisions(manifest))
}

// newAppDirectoryManager wires the manager with a view registrar so a test can
// observe that disabling closes registered Views.
func newAppDirectoryManager(t *testing.T, manifest domainplugin.Manifest,
	source appplugin.AppDirectorySource, state appplugin.AppDirectoryStateStore,
	runtime appplugin.Runtime, store appplugin.PackageStore,
	extra ...appplugin.ManagerOption) (*appplugin.Manager, *viewRegistrar,
	*fixedValidator, *recordingAudit) {
	t.Helper()
	validator := &fixedValidator{pkg: appplugin.Package{
		Manifest: manifest,
		Files: map[string][]byte{
			"plugin.toml": []byte("manifest"),
			"plugin.wasm": fixtureModule,
		},
		SHA256: "package-hash",
	}}
	registrations := &viewRegistrar{registrar: &registrar{}}
	audit := &recordingAudit{}
	if runtime == nil {
		runtime = fake.New()
	}
	if state == nil {
		state = appplugin.NewMemoryAppDirectoryStateStore()
	}
	if store == nil {
		store = &tolerantStore{memoryStore: newMemoryStore(t)}
	}
	options := []appplugin.ManagerOption{
		appplugin.WithAudit(audit),
		appplugin.WithManagerClock(func() time.Time {
			return time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
		}),
		appplugin.WithAppDirectory(source, state),
	}
	options = append(options, extra...)
	manager := appplugin.NewManager(runtime, fixedManifests{manifest: manifest},
		registrations, validator, store, options...)
	t.Cleanup(func() { _ = manager.Close(context.Background()) })
	return manager, registrations, validator, audit
}

func findAppDirectoryPlugin(t *testing.T, manager *appplugin.Manager,
	id string) appplugin.InstalledPlugin {
	t.Helper()
	return findPlugin(t, manager, string(domainplugin.SourceAppDirectory)+"/"+id)
}

func TestAppDirectoryDiscoveryUsesTheReadModelWithoutSeeding(t *testing.T) {
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	store := &tolerantStore{memoryStore: newMemoryStore(t)}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, store)

	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Source != domainplugin.SourceAppDirectory || plugin.Enabled {
		t.Fatalf("plugin = %+v", plugin)
	}
	if plugin.Key != "app-directory/"+manifest.ID || plugin.Name != manifest.Name ||
		plugin.Version != manifest.Version {
		t.Fatalf("plugin identity = %+v", plugin)
	}
	if plugin.Status != appplugin.StatusDisabled ||
		plugin.PackageSHA256 != "digest-one" {
		t.Fatalf("plugin status = %+v", plugin)
	}
	status := plugin.AppDirectory
	if status == nil || status.Path != entry.Directory || status.Digest != "digest-one" {
		t.Fatalf("app-directory status = %+v", status)
	}
	if !status.NeedsApproval || status.DigestRecorded || status.DigestChanged ||
		status.Conflict || status.Malformed || status.Missing || status.Unavailable {
		t.Fatalf("a fresh package status = %+v", status)
	}
	if !status.Writable || len(status.Views) != 1 ||
		status.Views[0].ID != "counter" ||
		len(status.Views[0].Placements) != len(domainplugin.Placements()) {
		t.Fatalf("app-directory details = %+v", status)
	}
	// Discovery never writes the package into user data and never creates an
	// install record; the application state store is the only bookkeeping.
	if _, ok, err := store.Record(context.Background(), manifest.ID); err != nil || ok {
		t.Fatalf("discovery created an install record: %v, %v", ok, err)
	}
	if _, err := os.Stat(entry.Directory); err != nil {
		t.Fatalf("discovery moved the package: %v", err)
	}
}

func TestAppDirectoryActivationGuardLeavesPackageUnavailable(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.guarded")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	runtime := newTrackingRuntime()
	guardErr := errors.New("legacy Notes migration failed")
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, state, runtime, nil,
		appplugin.WithAppDirectoryActivationGuard(func(id string) error {
			if id == manifest.ID {
				return guardErr
			}
			return nil
		}))
	if err := reviewedEnable(t, manager, "app-directory/"+manifest.ID, manifest); !errors.Is(err, guardErr) {
		t.Fatalf("Enable with activation guard = %v", err)
	}
	if got := runtime.activeInstances(); got != 0 {
		t.Fatalf("guarded package instances = %d", got)
	}
	if err := manager.RestoreAppDirectory(ctx); err != nil {
		t.Fatalf("RestoreAppDirectory should keep startup usable: %v", err)
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok || !strings.Contains(record.Reason, guardErr.Error()) {
		t.Fatalf("guarded package record = %+v, %v, %v", record, ok, err)
	}
	if got := runtime.activeInstances(); got != 0 {
		t.Fatalf("Restore loaded guarded package instances = %d", got)
	}
}

func TestVaultSectionCatalogUsesApprovedDescriptorAndDerivedStatus(t *testing.T) {
	manifest := managerManifest("acme.sections", []string{"views"}, nil, nil)
	manifest.Contributions.Views = []domainplugin.ViewContribution{{
		ID: "workspace", Title: "Workspace",
		Placements: []domainplugin.Placement{domainplugin.PlacementPage},
		Instances:  domainplugin.InstanceSingleton,
	}}
	manifest.Contributions.VaultSections = []domainplugin.VaultSection{{
		ID: "workspace", View: "workspace", Title: "Workspace", Order: 650,
	}}
	entry := appDirectoryEntry(t, manifest, "approved-digest", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source,
		appplugin.NewMemoryAppDirectoryStateStore(), nil, nil)

	catalog := manager.VaultSections(context.Background())
	if len(catalog) != 1 || catalog[0].Status != domainplugin.VaultSectionDisabled ||
		catalog[0].Reason != "needs approval" {
		t.Fatalf("unapproved catalog = %+v", catalog)
	}
	key := string(domainplugin.SourceAppDirectory) + "/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("enable: %v", err)
	}
	catalog = manager.VaultSections(context.Background())
	if len(catalog) != 1 || catalog[0].Status != domainplugin.VaultSectionActive {
		t.Fatalf("active catalog = %+v", catalog)
	}
}

func TestAppDirectoryFirstEnableRequiresApprovalAndRecordsTheDigest(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	runtime := newTrackingRuntime()
	manager, _, _, audit := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	key := "app-directory/" + manifest.ID

	err := manager.Enable(ctx, key, nil)
	var approval *appplugin.AppDirectoryApprovalError
	if !errors.As(err, &approval) {
		t.Fatalf("Enable without approval = %v, want AppDirectoryApprovalError", err)
	}
	if approval.Path != entry.Directory || approval.CurrentDigest != "digest-one" ||
		approval.RecordedDigest != "" {
		t.Fatalf("approval error = %+v", approval)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("the unapproved package was activated")
	}
	if _, ok, err := state.AppDirectoryRecord(ctx, manifest.ID); err != nil || ok {
		t.Fatalf("an unapproved package has a state record: %v, %v", ok, err)
	}

	review, err := manager.Review(ctx, key)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if review.Source != domainplugin.SourceAppDirectory || review.Path != entry.Directory ||
		review.Digest != "digest-one" || review.Version != manifest.Version ||
		review.PreviousDigest != "" {
		t.Fatalf("review = %+v", review)
	}
	if len(review.Required) != 2 || len(review.Optional) != 0 {
		t.Fatalf("review permissions = %+v", review)
	}
	if len(review.Views) != 1 || review.Views[0].ID != "counter" ||
		len(review.Views[0].Placements) != len(domainplugin.Placements()) {
		t.Fatalf("review views = %+v", review.Views)
	}

	if err := manager.Enable(ctx, key, allowDecisions(manifest)); err != nil {
		t.Fatalf("Enable(approved): %v", err)
	}
	if runtime.activeInstances() != 1 {
		t.Fatalf("active instances = %d, want 1", runtime.activeInstances())
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok {
		t.Fatalf("state record = %v, %v", ok, err)
	}
	if !record.Enabled || record.PackageSHA256 != "digest-one" ||
		record.Source != domainplugin.SourceAppDirectory || len(record.Grants) != 2 {
		t.Fatalf("state record = %+v", record)
	}
	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Status != appplugin.StatusActive || !plugin.Enabled {
		t.Fatalf("plugin after approval = %+v", plugin)
	}
	if plugin.AppDirectory.NeedsApproval || !plugin.AppDirectory.DigestRecorded ||
		plugin.AppDirectory.RecordedDigest != "digest-one" {
		t.Fatalf("approved status = %+v", plugin.AppDirectory)
	}
	if !audit.has(domainplugin.AuditEnable) {
		t.Fatal("approval was not audited")
	}
}

func TestAppDirectoryDeniedApprovalStaysDisabledWithoutADigest(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	runtime := newTrackingRuntime()
	manager, _, _, audit := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	key := "app-directory/" + manifest.ID

	if _, err := manager.Review(ctx, key); err != nil {
		t.Fatalf("Review: %v", err)
	}
	err := manager.Enable(ctx, key, []domainplugin.PermissionDecision{})
	var denied *appplugin.PermissionDeniedError
	if !errors.As(err, &denied) || denied.Permission != domainplugin.PermissionCommands {
		t.Fatalf("Enable(denied) = %v, want a commands denial", err)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("a denied package was activated")
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok {
		t.Fatalf("state record = %v, %v", ok, err)
	}
	if record.Enabled || record.PackageSHA256 != "" || record.Reason == "" {
		t.Fatalf("denied record = %+v", record)
	}
	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Status != appplugin.StatusPending || plugin.Reason != record.Reason {
		t.Fatalf("denied plugin = %+v", plugin)
	}
	if !plugin.AppDirectory.NeedsApproval || plugin.AppDirectory.DigestRecorded {
		t.Fatalf("denied status = %+v", plugin.AppDirectory)
	}
	if !audit.has(domainplugin.AuditDeny) {
		t.Fatal("denial was not audited")
	}
}

func TestAppDirectoryDisableUnloadsClosesViewsAndReenableDoesNotReprompt(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	runtime := newTrackingRuntime()
	manager, registrar, _, audit := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	key := "app-directory/" + manifest.ID

	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if len(registrar.registered()) != 1 {
		t.Fatalf("registered views = %+v", registrar.registered())
	}
	if err := manager.Disable(ctx, key); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("disable left the plugin running")
	}
	if len(registrar.registered()) != 0 {
		t.Fatalf("disable left views registered: %+v", registrar.registered())
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok {
		t.Fatalf("state record = %v, %v", ok, err)
	}
	if record.Enabled || record.PackageSHA256 != "digest-one" || len(record.Grants) != 2 {
		t.Fatalf("disabled record = %+v", record)
	}
	if !audit.has(domainplugin.AuditDisable) {
		t.Fatal("disable was not audited")
	}

	if err := manager.Enable(ctx, key, nil); err != nil {
		t.Fatalf("re-enable without a prompt: %v", err)
	}
	if runtime.activeInstances() != 1 || len(registrar.registered()) != 1 {
		t.Fatalf("re-enable active=%d views=%d", runtime.activeInstances(),
			len(registrar.registered()))
	}
}

func TestAppDirectoryDigestChangeStaysUnloadedUntilReapproved(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	runtime := newTrackingRuntime()
	manager, _, _, audit := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}

	changed := entry
	changed.Digest = "digest-two"
	source.setEntries(changed)
	if err := manager.RefreshAppDirectory(ctx); err != nil {
		t.Fatalf("RefreshAppDirectory: %v", err)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("a changed digest left the old package running")
	}
	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Status != appplugin.StatusPending ||
		plugin.Reason != domainplugin.ReasonPackageChanged {
		t.Fatalf("changed plugin = %+v", plugin)
	}
	status := plugin.AppDirectory
	if !status.DigestChanged || !status.NeedsApproval || !status.DigestRecorded ||
		status.RecordedDigest != "digest-one" || status.Digest != "digest-two" {
		t.Fatalf("changed status = %+v", status)
	}
	record, _, _ := state.AppDirectoryRecord(ctx, manifest.ID)
	if !record.Enabled || record.PackageSHA256 != "digest-one" {
		t.Fatalf("refresh changed the approved record: %+v", record)
	}

	err := manager.Enable(ctx, key, nil)
	var approval *appplugin.AppDirectoryApprovalError
	if !errors.As(err, &approval) || approval.RecordedDigest != "digest-one" ||
		approval.CurrentDigest != "digest-two" {
		t.Fatalf("Enable after change = %v, want the old and new digests", err)
	}
	review, err := manager.Review(ctx, key)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if review.PreviousDigest != "digest-one" || review.Digest != "digest-two" {
		t.Fatalf("reapproval review = %+v", review)
	}

	if err := manager.Enable(ctx, key, allowDecisions(manifest)); err != nil {
		t.Fatalf("Enable(reapproved): %v", err)
	}
	if runtime.activeInstances() != 1 {
		t.Fatal("reapproval did not activate the new digest")
	}
	record, _, _ = state.AppDirectoryRecord(ctx, manifest.ID)
	if record.PackageSHA256 != "digest-two" || !record.Enabled {
		t.Fatalf("approved record = %+v", record)
	}
	plugin = findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Status != appplugin.StatusActive || plugin.AppDirectory.DigestChanged {
		t.Fatalf("reapproved plugin = %+v", plugin)
	}
	if !audit.has(domainplugin.AuditTrust) {
		t.Fatal("the digest change was not audited")
	}
}

// A package replaced on disk after the last scan must not be loadable under
// the digest the user already approved. The approval path re-reads the tree so
// the old digest cannot authorize new bytes.
func TestAppDirectoryReplacedPackageCannotLoadUnderTheOldApproval(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := manager.Disable(ctx, key); err != nil {
		t.Fatalf("Disable: %v", err)
	}

	replaced := entry
	replaced.Digest = "digest-two"
	source.setEntries(replaced)

	err := manager.Enable(ctx, key, nil)
	var approval *appplugin.AppDirectoryApprovalError
	if !errors.As(err, &approval) || approval.RecordedDigest != "digest-one" ||
		approval.CurrentDigest != "digest-two" {
		t.Fatalf("Enable after an unreported replacement = %v, want approval required", err)
	}
	record, _, _ := state.AppDirectoryRecord(ctx, manifest.ID)
	if record.PackageSHA256 != "digest-one" {
		t.Fatalf("the old approval was overwritten without review: %+v", record)
	}

	review, err := manager.Review(ctx, key)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if review.PreviousDigest != "digest-one" || review.Digest != "digest-two" {
		t.Fatalf("reapproval review = %+v", review)
	}
	if err := manager.Enable(ctx, key, allowDecisions(manifest)); err != nil {
		t.Fatalf("Enable(reapproved): %v", err)
	}
	record, _, _ = state.AppDirectoryRecord(ctx, manifest.ID)
	if record.PackageSHA256 != "digest-two" || !record.Enabled {
		t.Fatalf("approved record = %+v", record)
	}
}

func TestAppDirectoryDuplicateIDsConflict(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	first := appDirectoryEntry(t, manifest, "digest-one", "")
	second := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{first, second}}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	all, err := manager.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	count := 0
	for _, plugin := range all {
		if plugin.Source != domainplugin.SourceAppDirectory {
			continue
		}
		count++
		if !plugin.AppDirectory.Conflict ||
			plugin.AppDirectory.ConflictWith != string(domainplugin.SourceAppDirectory) {
			t.Fatalf("duplicate status = %+v", plugin.AppDirectory)
		}
		if plugin.Reason != domainplugin.ReasonPackageConflict {
			t.Fatalf("duplicate reason = %q", plugin.Reason)
		}
	}
	if count != 2 {
		t.Fatalf("duplicate summaries = %d, want 2", count)
	}
	err = manager.Enable(ctx, "app-directory/"+manifest.ID, allowDecisions(manifest))
	var conflict *appplugin.AppDirectoryConflictError
	if !errors.As(err, &conflict) || conflict.With != string(domainplugin.SourceAppDirectory) {
		t.Fatalf("Enable duplicate = %v, want an app-directory conflict", err)
	}
}

func TestAppDirectoryConflictsPreferDevelopmentAndBuiltIn(t *testing.T) {
	ctx := context.Background()

	t.Run("development", func(t *testing.T) {
		manifest := appDirectoryManifest("acme.manager")
		entry := appDirectoryEntry(t, manifest, "digest-one", "")
		source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
		manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)
		devDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(devDir, "plugin.wasm"), fixtureModule, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.LoadDevelopment(ctx, devDir); err != nil {
			t.Fatalf("LoadDevelopment: %v", err)
		}
		plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
		if !plugin.AppDirectory.Conflict ||
			plugin.AppDirectory.ConflictWith != string(domainplugin.SourceDevelopment) {
			t.Fatalf("development conflict = %+v", plugin.AppDirectory)
		}
		err := manager.Enable(ctx, "app-directory/"+manifest.ID, allowDecisions(manifest))
		var conflict *appplugin.AppDirectoryConflictError
		if !errors.As(err, &conflict) ||
			conflict.With != string(domainplugin.SourceDevelopment) {
			t.Fatalf("Enable = %v, want a development conflict", err)
		}
	})

	t.Run("built-in", func(t *testing.T) {
		manifest := appDirectoryManifest("acme.manager")
		entry := appDirectoryEntry(t, manifest, "digest-one", "")
		source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
		manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)
		err := manager.RegisterBuiltin(ctx, appplugin.Builtin{
			Manifest: manifest,
			Setup: func(context.Context, *appplugin.BuiltinHost) (appplugin.BuiltinInstance, error) {
				return appplugin.BuiltinFuncs{}, nil
			},
		})
		if err != nil {
			t.Fatalf("RegisterBuiltin: %v", err)
		}
		plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
		if !plugin.AppDirectory.Conflict ||
			plugin.AppDirectory.ConflictWith != string(domainplugin.SourceBuiltIn) {
			t.Fatalf("built-in conflict = %+v", plugin.AppDirectory)
		}
		err = manager.Enable(ctx, "app-directory/"+manifest.ID, allowDecisions(manifest))
		var conflict *appplugin.AppDirectoryConflictError
		if !errors.As(err, &conflict) || conflict.With != string(domainplugin.SourceBuiltIn) {
			t.Fatalf("Enable = %v, want a built-in conflict", err)
		}
	})
}

func TestAppDirectoryConflictsWithAnInstalledCopy(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	manager, _, validator, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)
	if _, err := manager.InstallFile(ctx, "plugin.natplug"); err != nil {
		t.Fatalf("InstallFile: %v", err)
	}
	_ = validator

	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if !plugin.AppDirectory.Conflict || plugin.AppDirectory.ConflictWith != "installed" {
		t.Fatalf("installed conflict = %+v", plugin.AppDirectory)
	}
	err := manager.Enable(ctx, "app-directory/"+manifest.ID, allowDecisions(manifest))
	var conflict *appplugin.AppDirectoryConflictError
	if !errors.As(err, &conflict) || conflict.With != "installed" {
		t.Fatalf("Enable = %v, want an installed conflict", err)
	}
}

func TestAppDirectoryMalformedPackageCannotBeEnabled(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "module sha256 is wrong")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Status != appplugin.StatusFailed ||
		plugin.Reason != domainplugin.ReasonPackageMalformed {
		t.Fatalf("malformed plugin = %+v", plugin)
	}
	status := plugin.AppDirectory
	if !status.Malformed || status.Problem != "module sha256 is wrong" ||
		status.NeedsApproval {
		t.Fatalf("malformed status = %+v", status)
	}
	for _, review := range []bool{false, true} {
		var err error
		if review {
			_, err = manager.Review(ctx, "app-directory/"+manifest.ID)
		} else {
			err = manager.Enable(ctx, "app-directory/"+manifest.ID, allowDecisions(manifest))
		}
		var invalid *appplugin.AppDirectoryInvalidError
		if !errors.As(err, &invalid) ||
			invalid.Code() != domainplugin.ReasonPackageMalformed {
			t.Fatalf("review=%v error = %v, want a malformed-package error", review, err)
		}
	}
}

func TestAppDirectoryUnavailablePlatformIsReportedAndNotEnabled(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	runtime := unavailableRuntime{Runtime: fake.New()}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, runtime, nil)

	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	status := plugin.AppDirectory
	if !status.Unavailable || status.UnavailableReason == "" ||
		plugin.Reason != domainplugin.ReasonPlatformUnavailable {
		t.Fatalf("unavailable plugin = %+v status = %+v", plugin, status)
	}
	if _, err := manager.Review(ctx, "app-directory/"+manifest.ID); err != nil {
		t.Fatalf("Review: %v", err)
	}
	err := manager.Enable(ctx, "app-directory/"+manifest.ID, allowDecisions(manifest))
	var unavailable *appplugin.UnavailableError
	if !errors.As(err, &unavailable) ||
		!errors.Is(err, appplugin.ErrPluginsUnavailable) {
		t.Fatalf("Enable on an unavailable platform = %v", err)
	}
}

func TestAppDirectoryReadOnlyRootRefusesUninstall(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, state, newTrackingRuntime(), nil)
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	source.mu.Lock()
	source.writable = false
	source.mu.Unlock()

	err := manager.Uninstall(ctx, key, true)
	var readOnly *appplugin.ReadOnlyAppDirectoryError
	if !errors.As(err, &readOnly) || !errors.Is(err, appplugin.ErrReadOnlyAppDirectory) {
		t.Fatalf("Uninstall on a read-only root = %v", err)
	}
	if len(source.removedPackages()) != 0 {
		t.Fatalf("a read-only package was removed: %v", source.removedPackages())
	}
	if _, err := os.Stat(entry.Directory); err != nil {
		t.Fatalf("the package directory was removed: %v", err)
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok || !record.Enabled {
		t.Fatalf("a refused uninstall changed the record: %+v, %v, %v", record, ok, err)
	}
	// Disable is always available, even when the install root permits no
	// update or uninstall.
	if err := manager.Disable(ctx, key); err != nil {
		t.Fatalf("Disable on a read-only root: %v", err)
	}
	record, ok, err = state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok || record.Enabled {
		t.Fatalf("disable on a read-only root = %+v, %v, %v", record, ok, err)
	}
	if _, err := os.Stat(entry.Directory); err != nil {
		t.Fatalf("disable removed the read-only package: %v", err)
	}
}

func TestAppDirectoryUninstallWithoutPurgeKeepsProviderData(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	order := []string{}
	source := &fakeAppDirectory{writable: true, order: &order,
		entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	store := &tolerantStore{memoryStore: newMemoryStore(t), order: &order}
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, state, runtime, store,
		appplugin.WithPluginDataPurger(orderingPluginDataPurger{order: &order}),
		appplugin.WithDataProfilePurger(orderingProfilePurger{order: &order}))
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := manager.Disable(ctx, key); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if len(order) != 0 {
		t.Fatalf("disable purged data: %v", order)
	}
	if err := manager.Enable(ctx, key, nil); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if err := manager.Uninstall(ctx, key, false); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(order) != 1 || order[0] != "package" {
		t.Fatalf("uninstall without purge order = %v", order)
	}
	if len(store.purged) != 0 {
		t.Fatalf("uninstall without purge removed private storage: %v", store.purged)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("uninstall left the plugin running")
	}
	if _, ok, err := state.AppDirectoryRecord(ctx, manifest.ID); err != nil || ok {
		t.Fatalf("uninstall kept the state record: %v, %v", ok, err)
	}
	if all, err := manager.List(ctx); err != nil {
		t.Fatalf("List: %v", err)
	} else {
		for _, plugin := range all {
			if plugin.Source == domainplugin.SourceAppDirectory {
				t.Fatalf("uninstalled package is still listed: %+v", plugin)
			}
		}
	}
}

func TestAppDirectoryUninstallWithPurgeOrdersProviderProfilePurgeFirst(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	order := []string{}
	source := &fakeAppDirectory{writable: true, order: &order,
		entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	store := &tolerantStore{memoryStore: newMemoryStore(t), order: &order}
	manager, _, _, audit := newAppDirectoryManager(t, manifest, source, state,
		newTrackingRuntime(), store,
		appplugin.WithPluginDataPurger(orderingPluginDataPurger{order: &order}),
		appplugin.WithDataProfilePurger(orderingProfilePurger{order: &order}))
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := manager.Uninstall(ctx, key, true); err != nil {
		t.Fatalf("Uninstall(purge): %v", err)
	}
	want := []string{"plugin-data", "profiles", "package", "private-storage"}
	if len(order) != len(want) {
		t.Fatalf("purge order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("purge order = %v, want %v", order, want)
		}
	}
	if len(store.purged) != 1 || store.purged[0] != manifest.ID {
		t.Fatalf("purged storage = %v", store.purged)
	}
	if !audit.has(domainplugin.AuditUninstall) || !audit.has(domainplugin.AuditPurge) {
		t.Fatal("uninstall and purge were not audited")
	}
}

func TestAppDirectoryRestoreReconcilesDigestChangesAndMissingPackages(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()

	runtime := newTrackingRuntime()
	first, _, _, _ := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	if err := reviewedEnable(t, first, "app-directory/"+manifest.ID, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if runtime.activeInstances() != 1 {
		t.Fatal("the approved package did not activate")
	}
	if err := first.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// An app upgrade that ships the same package restores it without a prompt.
	restoredRuntime := newTrackingRuntime()
	restored, _, _, _ := newAppDirectoryManager(t, manifest, source, state,
		restoredRuntime, nil)
	if err := restored.RestoreAppDirectory(ctx); err != nil {
		t.Fatalf("RestoreAppDirectory(same digest): %v", err)
	}
	if restoredRuntime.activeInstances() != 1 {
		t.Fatal("the approved digest was not restored")
	}
	plugin := findAppDirectoryPlugin(t, restored, manifest.ID)
	if plugin.Status != appplugin.StatusActive || plugin.AppDirectory.NeedsApproval {
		t.Fatalf("restored plugin = %+v", plugin)
	}

	// An upgrade that ships a different package keeps the approval intent but
	// activates nothing until the new digest is approved.
	changed := entry
	changed.Digest = "digest-two"
	source.setEntries(changed)
	changedRuntime := newTrackingRuntime()
	afterUpgrade, _, _, audit := newAppDirectoryManager(t, manifest, source, state,
		changedRuntime, nil)
	if err := afterUpgrade.RestoreAppDirectory(ctx); err != nil {
		t.Fatalf("RestoreAppDirectory(changed digest): %v", err)
	}
	if changedRuntime.activeInstances() != 0 {
		t.Fatal("a changed digest was activated without approval")
	}
	plugin = findAppDirectoryPlugin(t, afterUpgrade, manifest.ID)
	if plugin.Status != appplugin.StatusPending ||
		plugin.Reason != domainplugin.ReasonPackageChanged ||
		!plugin.AppDirectory.DigestChanged || !plugin.AppDirectory.NeedsApproval {
		t.Fatalf("changed plugin = %+v status = %+v", plugin, plugin.AppDirectory)
	}
	if !audit.has(domainplugin.AuditActivation) {
		t.Fatal("the pending activation was not audited")
	}

	// A package removed by the upgrade is still visible, missing, and unloaded.
	source.setEntries()
	missingRuntime := newTrackingRuntime()
	missing, _, _, _ := newAppDirectoryManager(t, manifest, source, state,
		missingRuntime, nil)
	if err := missing.RestoreAppDirectory(ctx); err != nil {
		t.Fatalf("RestoreAppDirectory(missing): %v", err)
	}
	if missingRuntime.activeInstances() != 0 {
		t.Fatal("a missing package was activated")
	}
	plugin = findAppDirectoryPlugin(t, missing, manifest.ID)
	if plugin.Status != appplugin.StatusPending ||
		plugin.Reason != domainplugin.ReasonPackageMissing ||
		!plugin.AppDirectory.Missing {
		t.Fatalf("missing plugin = %+v status = %+v", plugin, plugin.AppDirectory)
	}
	if plugin.AppDirectory.RecordedDigest != "digest-one" {
		t.Fatalf("missing record lost its approved digest: %+v", plugin.AppDirectory)
	}
}

func TestAppDirectoryRestoreSkipsDisabledRecords(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true, entries: []appplugin.AppDirectoryEntry{entry}}
	state := appplugin.NewMemoryAppDirectoryStateStore()
	first, _, _, _ := newAppDirectoryManager(t, manifest, source, state, newTrackingRuntime(), nil)
	key := "app-directory/" + manifest.ID
	if err := reviewedEnable(t, first, key, manifest); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if err := first.Disable(ctx, key); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if err := first.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	runtime := newTrackingRuntime()
	restored, _, _, _ := newAppDirectoryManager(t, manifest, source, state, runtime, nil)
	if err := restored.RestoreAppDirectory(ctx); err != nil {
		t.Fatalf("RestoreAppDirectory: %v", err)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("a disabled record was activated")
	}
	plugin := findAppDirectoryPlugin(t, restored, manifest.ID)
	if plugin.Enabled || plugin.Status != appplugin.StatusDisabled {
		t.Fatalf("disabled plugin = %+v", plugin)
	}
}

func TestReservedNamespaceIsRejectedForRegistryAndLocalFileInstalls(t *testing.T) {
	ctx := context.Background()
	manifest := managerManifest("natcatty.acme", []string{"commands"}, nil, nil)
	source := &fakeAppDirectory{}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	_, err := manager.InstallFile(ctx, "plugin.natplug")
	var reserved *appplugin.ReservedNamespaceError
	if !errors.As(err, &reserved) ||
		reserved.Code() != domainplugin.ReasonReservedNamespace ||
		!errors.Is(err, appplugin.ErrReservedNamespace) {
		t.Fatalf("InstallFile reserved namespace = %v", err)
	}

	_, err = manager.InstallFromRegistry(ctx, "natcatty.acme", "1.0.0", nil)
	if !errors.As(err, &reserved) ||
		reserved.Code() != domainplugin.ReasonReservedNamespace {
		t.Fatalf("InstallFromRegistry reserved namespace = %v", err)
	}
}
