package plugin_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	"github.com/mslxl/natcatty/application/plugin/fake"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// stagedReplacement writes the bytes a fake source would have staged and
// returns the staged package description.
func stagedReplacement(t *testing.T, manifest domainplugin.Manifest,
	digest string) appplugin.AppDirectoryStagedPackage {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "plugin.wasm"),
		fixtureModule, 0o644); err != nil {
		t.Fatal(err)
	}
	return appplugin.AppDirectoryStagedPackage{
		Directory: directory, Manifest: manifest, Digest: digest,
	}
}

// nextVersion returns a copy of manifest with a different version and, when
// required is non-nil, a replacement required-permission list.
func nextVersion(manifest domainplugin.Manifest, version string,
	required []string) domainplugin.Manifest {
	manifest.Version = version
	if required != nil {
		manifest.Permissions.Required = required
	}
	return manifest
}

// replacementSource wires a fake source whose staging result and publication
// the test controls. publication switches discovery to next after a successful
// swap, the way a real filesystem would.
func replacementSource(t *testing.T, entry appplugin.AppDirectoryEntry,
	staged appplugin.AppDirectoryStagedPackage,
	next appplugin.AppDirectoryEntry) (*fakeAppDirectory, *bool) {
	t.Helper()
	source := &fakeAppDirectory{
		writable: true,
		entries:  []appplugin.AppDirectoryEntry{entry},
	}
	source.stageFn = func(string) (appplugin.AppDirectoryStagedPackage, error) {
		return staged, nil
	}
	replaced := false
	source.replaceFn = func(from, target string) error {
		if err := os.RemoveAll(target); err != nil {
			return err
		}
		if err := os.Rename(from, target); err != nil {
			return err
		}
		source.setEntries(next)
		replaced = true
		return nil
	}
	return source, &replaced
}

// TestAppDirectoryActionsTolerateANilPackageStore covers a host that lists
// app-directory packages without an install root: List is permitted in that
// configuration, so every action for an unknown id must fail typed rather than
// dereference the absent store.
func TestAppDirectoryActionsTolerateANilPackageStore(t *testing.T) {
	ctx := context.Background()
	source := &fakeAppDirectory{writable: false}
	audit := &recordingAudit{}
	manager := appplugin.NewManager(fake.New(), fixedManifests{},
		&registrar{}, &fixedValidator{}, nil,
		appplugin.WithAudit(audit),
		appplugin.WithAppDirectory(source, nil))
	plugins, err := manager.List(ctx)
	if err != nil || len(plugins) != 0 {
		t.Fatalf("List = %+v, %v", plugins, err)
	}
	actions := map[string]func() error{
		"Review": func() error {
			_, err := manager.Review(ctx, "acme.missing")
			return err
		},
		"Enable": func() error {
			return manager.Enable(ctx, "acme.missing", nil)
		},
		"Disable": func() error {
			return manager.Disable(ctx, "acme.missing")
		},
		"Revoke": func() error {
			return manager.Revoke(ctx, "acme.missing", domainplugin.PermissionCommands)
		},
		"RequestOptional": func() error {
			return manager.RequestOptional(ctx, "acme.missing",
				domainplugin.PermissionUINative, domainplugin.Scope{}, true, false)
		},
		"PurgeData": func() error {
			return manager.PurgeData(ctx, "acme.missing")
		},
		"Uninstall": func() error {
			return manager.Uninstall(ctx, "acme.missing", false)
		},
		"Settings": func() error {
			_, err := manager.Settings(ctx, "acme.missing")
			return err
		},
		"SaveSettings": func() error {
			return manager.SaveSettings(ctx, "acme.missing", nil)
		},
		"ResetSettings": func() error {
			return manager.ResetSettings(ctx, "acme.missing")
		},
	}
	for name, action := range actions {
		if err := action(); !errors.Is(err, appplugin.ErrNotInstalled) {
			t.Fatalf("%s with a nil store = %v, want ErrNotInstalled", name, err)
		}
	}
}

// TestAppDirectoryReviewListsContributedCommands proves the first-enable
// consent shows the statically declared commands as well as the Views.
func TestAppDirectoryReviewListsContributedCommands(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entry}}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	review, err := manager.Review(ctx, "app-directory/"+manifest.ID)
	if err != nil {
		t.Fatalf("Review = %v", err)
	}
	if len(review.Commands) != 1 || review.Commands[0].ID != "run" ||
		review.Commands[0].Title != "Run" {
		t.Fatalf("review Commands = %+v", review.Commands)
	}
	if len(review.Views) != 1 || review.Views[0].ID != "counter" {
		t.Fatalf("review Views = %+v", review.Views)
	}
	if review.Path != entry.Directory || review.Digest != "digest-one" ||
		review.Version != manifest.Version {
		t.Fatalf("review identity = %+v", review)
	}
}

func TestAppDirectoryUpdateStagesForReviewThenPublishesApprovedReplacement(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	next := appplugin.AppDirectoryEntry{
		Directory: entry.Directory, ID: manifest.ID, Manifest: v2,
		Digest: "digest-two",
	}
	staged := stagedReplacement(t, v2, "digest-two")
	source, replaced := replacementSource(t, entry, staged, next)
	runtime := newTrackingRuntime()
	state := appplugin.NewMemoryAppDirectoryStateStore()
	manager, _, _, audit := newAppDirectoryManager(t, manifest, source, state,
		runtime, nil)
	key := "app-directory/" + manifest.ID

	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable = %v", err)
	}
	if got := runtime.activeInstances(); got != 1 {
		t.Fatalf("active instances after enable = %d, want 1", got)
	}

	plan, err := manager.PlanAppDirectoryUpdate(ctx, key, "/selected/package")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	if plan.ID != manifest.ID || plan.From != "1.0.0" || plan.To != "1.1.0" ||
		plan.PackageSHA256 != "digest-two" {
		t.Fatalf("plan = %+v", plan)
	}
	update := plan.AppDirectory
	if update == nil {
		t.Fatal("plan.AppDirectory is nil")
	}
	if update.FromVersion != "1.0.0" || update.ToVersion != "1.1.0" ||
		update.FromDigest != "digest-one" || update.ToDigest != "digest-two" ||
		update.Staged.Directory != staged.Directory {
		t.Fatalf("app-directory update = %+v", update)
	}
	if len(update.Views) != 1 || update.Views[0].ID != "counter" {
		t.Fatalf("update Views = %+v", update.Views)
	}
	if len(update.Commands) != 1 || update.Commands[0].ID != "run" ||
		update.Commands[0].Title != "Run" {
		t.Fatalf("update Commands = %+v", update.Commands)
	}
	// The version only bumps, so no permission decision is needed.
	if len(plan.RequiresConsent) != 0 {
		t.Fatalf("RequiresConsent = %+v, want none", plan.RequiresConsent)
	}

	pending := findAppDirectoryPlugin(t, manager, manifest.ID)
	if pending.AppDirectory == nil || pending.AppDirectory.Update == nil {
		t.Fatalf("pending status = %+v", pending.AppDirectory)
	}
	if got := pending.AppDirectory.Update; got.Stage != "staged" ||
		got.FromVersion != "1.0.0" || got.ToVersion != "1.1.0" ||
		got.FromDigest != "digest-one" || got.ToDigest != "digest-two" {
		t.Fatalf("pending update status = %+v", got)
	}
	// The staged copy is not discovered while the review is open.
	if len(source.stagedPackages()) != 1 {
		t.Fatalf("staged copies = %v", source.stagedPackages())
	}
	if runtime.activeInstances() != 1 {
		t.Fatalf("staging disturbed the running plugin")
	}

	if err := manager.ApplyAppDirectoryUpdate(ctx, plan, nil); err != nil {
		t.Fatalf("ApplyAppDirectoryUpdate = %v", err)
	}
	if !*replaced {
		t.Fatal("the staged package was never published")
	}
	if got := runtime.activeInstances(); got != 1 {
		t.Fatalf("active instances after update = %d, want 1", got)
	}
	updated := findAppDirectoryPlugin(t, manager, manifest.ID)
	if !updated.Enabled || updated.Version != "1.1.0" ||
		updated.PackageSHA256 != "digest-two" {
		t.Fatalf("updated plugin = %+v", updated)
	}
	if updated.AppDirectory == nil || updated.AppDirectory.Update != nil {
		t.Fatalf("update progress was not cleared: %+v", updated.AppDirectory)
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok {
		t.Fatalf("app-directory record = %+v, %v, %v", record, ok, err)
	}
	if record.Version != "1.1.0" || record.PackageSHA256 != "digest-two" ||
		!record.Enabled {
		t.Fatalf("record = %+v", record)
	}
	if !audit.has(domainplugin.AuditUpdate) || !audit.has(domainplugin.AuditTrust) {
		t.Fatalf("audit missing update/trust: %+v", audit.events)
	}
	if event, ok := audit.last(domainplugin.AuditUpdate); !ok ||
		event.Version != "1.1.0" {
		t.Fatalf("last update audit = %+v", event)
	}
}

func TestAppDirectoryUpdateDenialDiscardsStagingAndKeepsTheOldPackage(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0",
		[]string{"commands", "views", "storage"})
	next := appplugin.AppDirectoryEntry{
		Directory: entry.Directory, ID: manifest.ID, Manifest: v2,
		Digest: "digest-two",
	}
	staged := stagedReplacement(t, v2, "digest-two")
	source, replaced := replacementSource(t, entry, staged, next)
	runtime := newTrackingRuntime()
	state := appplugin.NewMemoryAppDirectoryStateStore()
	manager, _, _, audit := newAppDirectoryManager(t, manifest, source, state,
		runtime, nil)
	key := "app-directory/" + manifest.ID

	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable = %v", err)
	}
	plan, err := manager.PlanAppDirectoryUpdate(ctx, key, "/selected/package")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	if len(plan.RequiresConsent) != 1 ||
		plan.RequiresConsent[0].Permission != domainplugin.PermissionStorage {
		t.Fatalf("RequiresConsent = %+v", plan.RequiresConsent)
	}

	err = manager.ApplyAppDirectoryUpdate(ctx, plan,
		[]domainplugin.PermissionDecision{{
			Permission: domainplugin.PermissionStorage, Allow: false,
		}})
	var denied *appplugin.PermissionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("ApplyAppDirectoryUpdate = %v, want PermissionDeniedError", err)
	}
	if *replaced {
		t.Fatal("a denied update replaced the package")
	}
	if got := source.discardedPackages(); len(got) != 1 ||
		got[0] != staged.Directory {
		t.Fatalf("discarded = %v", got)
	}
	if _, err := os.Stat(staged.Directory); !os.IsNotExist(err) {
		t.Fatalf("staged package still exists: %v", err)
	}
	if got := runtime.activeInstances(); got != 1 {
		t.Fatalf("active instances after denial = %d, want 1", got)
	}
	unchanged := findAppDirectoryPlugin(t, manager, manifest.ID)
	if !unchanged.Enabled || unchanged.Version != "1.0.0" ||
		unchanged.PackageSHA256 != "digest-one" {
		t.Fatalf("plugin after denial = %+v", unchanged)
	}
	if unchanged.AppDirectory == nil || unchanged.AppDirectory.Update != nil {
		t.Fatalf("denied update left progress: %+v", unchanged.AppDirectory)
	}
	record, ok, err := state.AppDirectoryRecord(ctx, manifest.ID)
	if err != nil || !ok || record.Version != "1.0.0" ||
		record.PackageSHA256 != "digest-one" || !record.Enabled {
		t.Fatalf("record after denial = %+v, %v, %v", record, ok, err)
	}
	if !audit.has(domainplugin.AuditDeny) {
		t.Fatalf("denial was not audited: %+v", audit.events)
	}
}

func TestAppDirectoryUpdateRequiresAWritableInstallRoot(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	staged := stagedReplacement(t, v2, "digest-two")
	source, _ := replacementSource(t, entry, staged, entry)
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	source.mu.Lock()
	source.writable = false
	source.mu.Unlock()
	_, err := manager.PlanAppDirectoryUpdate(ctx, "app-directory/"+manifest.ID,
		"/selected/package")
	if !errors.Is(err, appplugin.ErrReadOnlyAppDirectory) {
		t.Fatalf("PlanAppDirectoryUpdate on read-only root = %v", err)
	}
	if len(source.stagedPackages()) != 0 {
		t.Fatalf("read-only root staged a package: %v", source.stagedPackages())
	}
}

func TestAppDirectoryUpdateRefusesAStagedPackageWithAnotherID(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	other := appDirectoryManifest("acme.other")
	staged := stagedReplacement(t, other, "digest-two")
	source, replaced := replacementSource(t, entry, staged, entry)
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	_, err := manager.PlanAppDirectoryUpdate(ctx, "app-directory/"+manifest.ID,
		"/selected/package")
	var version *appplugin.VersionError
	if !errors.As(err, &version) {
		t.Fatalf("PlanAppDirectoryUpdate with mismatched id = %v", err)
	}
	if len(source.discardedPackages()) != 1 {
		t.Fatalf("mismatched package was not discarded")
	}
	if *replaced {
		t.Fatal("mismatched package replaced the installed package")
	}
	unchanged := findAppDirectoryPlugin(t, manager, manifest.ID)
	if unchanged.PackageSHA256 != "digest-one" || unchanged.Enabled {
		t.Fatalf("plugin after mismatched id = %+v", unchanged)
	}
}

func TestAppDirectoryUpdatePropagatesAnInvalidSelectedPackage(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entry}}
	invalid := errors.New("manifest invalid: version is missing")
	source.stageFn = func(string) (appplugin.AppDirectoryStagedPackage, error) {
		return appplugin.AppDirectoryStagedPackage{}, invalid
	}
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	_, err := manager.PlanAppDirectoryUpdate(ctx, "app-directory/"+manifest.ID,
		"/selected/package")
	if !errors.Is(err, invalid) {
		t.Fatalf("PlanAppDirectoryUpdate with invalid package = %v", err)
	}
	unchanged := findAppDirectoryPlugin(t, manager, manifest.ID)
	if unchanged.PackageSHA256 != "digest-one" {
		t.Fatalf("invalid package changed status: %+v", unchanged)
	}
	if unchanged.AppDirectory == nil || unchanged.AppDirectory.Update != nil {
		t.Fatalf("invalid package left progress: %+v", unchanged.AppDirectory)
	}
}

func TestAppDirectoryUpdateRefusesToPublishAfterTheRootBecomesReadOnly(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	staged := stagedReplacement(t, v2, "digest-two")
	source, replaced := replacementSource(t, entry, staged, entry)
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, runtime, nil)

	plan, err := manager.PlanAppDirectoryUpdate(ctx, manifest.ID, "/selected/package")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	source.mu.Lock()
	source.writable = false
	source.mu.Unlock()
	err = manager.ApplyAppDirectoryUpdate(ctx, plan, nil)
	if !errors.Is(err, appplugin.ErrReadOnlyAppDirectory) {
		t.Fatalf("ApplyAppDirectoryUpdate on read-only root = %v", err)
	}
	if *replaced {
		t.Fatal("read-only root published the replacement")
	}
	if len(source.discardedPackages()) != 1 {
		t.Fatalf("read-only refusal did not discard staging")
	}
}

// TestAppDirectoryEnableRefusesBytesChangedAfterReview binds the approval to
// the digest the review displayed: a replacement between review and click is
// a stale review, not a silent approval of the new bytes.
func TestAppDirectoryEnableRefusesBytesChangedAfterReview(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entry}}
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, runtime, nil)
	key := "app-directory/" + manifest.ID

	review, err := manager.Review(ctx, key)
	if err != nil {
		t.Fatalf("Review = %v", err)
	}
	if review.Digest != "digest-one" {
		t.Fatalf("review digest = %q", review.Digest)
	}
	changed := appDirectoryEntry(t, manifest, "digest-two", "")
	source.setEntries(changed)

	err = manager.Enable(ctx, key, allowDecisions(manifest))
	var stale *appplugin.AppDirectoryStaleReviewError
	if !errors.As(err, &stale) ||
		!errors.Is(err, appplugin.ErrAppDirectoryStaleReview) {
		t.Fatalf("Enable after replacement = %v, want a stale review error", err)
	}
	if stale.ReviewedDigest != "digest-one" ||
		stale.CurrentDigest != "digest-two" ||
		stale.Code() != domainplugin.ReasonPackageChanged {
		t.Fatalf("stale review = %+v", stale)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("a stale review loaded the changed package")
	}
	plugin := findAppDirectoryPlugin(t, manager, manifest.ID)
	if plugin.Enabled {
		t.Fatalf("a stale review enabled the plugin: %+v", plugin)
	}
	// Retrying the same submission without a fresh review must stay refused.
	if err := manager.Enable(ctx, key, allowDecisions(manifest)); !errors.As(err, &stale) {
		t.Fatalf("retrying a stale review = %v", err)
	}
	// A fresh review binds the new digest and enables normally.
	if _, err := manager.Review(ctx, key); err != nil {
		t.Fatalf("fresh Review = %v", err)
	}
	if err := manager.Enable(ctx, key, allowDecisions(manifest)); err != nil {
		t.Fatalf("Enable after fresh review = %v", err)
	}
	if runtime.activeInstances() != 1 {
		t.Fatalf("active instances after fresh review = %d, want 1",
			runtime.activeInstances())
	}
}

// TestAppDirectoryFailedRereviewKeepsTheLastBinding proves a rescan failure
// does not erase the digest the last successful review showed. Bytes that
// changed after that review still refuse the stale decisions.
func TestAppDirectoryFailedRereviewKeepsTheLastBinding(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entry}}
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, runtime, nil)
	key := "app-directory/" + manifest.ID

	if _, err := manager.Review(ctx, key); err != nil {
		t.Fatalf("Review = %v", err)
	}
	scanErr := errors.New("scan failed")
	source.mu.Lock()
	source.scanErr = scanErr
	source.mu.Unlock()
	if _, err := manager.Review(ctx, key); !errors.Is(err, scanErr) {
		t.Fatalf("failed re-review = %v", err)
	}
	changed := appDirectoryEntry(t, manifest, "digest-two", "")
	source.mu.Lock()
	source.scanErr = nil
	source.entries = []appplugin.AppDirectoryEntry{changed}
	source.mu.Unlock()

	err := manager.Enable(ctx, key, allowDecisions(manifest))
	var stale *appplugin.AppDirectoryStaleReviewError
	if !errors.As(err, &stale) || stale.ReviewedDigest != "digest-one" ||
		stale.CurrentDigest != "digest-two" {
		t.Fatalf("Enable after failed re-review = %v, want the kept binding", err)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("failed re-review enabled changed bytes")
	}
}

// TestAppDirectoryEnableWithDecisionsRequiresAReview proves a decision set is
// never approvable on its own: without a successful review there is no digest
// the submitted rows can be bound to.
func TestAppDirectoryEnableWithDecisionsRequiresAReview(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entry}}
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, runtime, nil)
	key := "app-directory/" + manifest.ID

	err := manager.Enable(ctx, key, allowDecisions(manifest))
	var stale *appplugin.AppDirectoryStaleReviewError
	if !errors.As(err, &stale) || stale.ReviewedDigest != "" ||
		stale.CurrentDigest != "digest-one" {
		t.Fatalf("Enable without a review = %v, want a stale review error", err)
	}
	if runtime.activeInstances() != 0 {
		t.Fatal("a decision set without a review enabled the package")
	}
	if _, err := manager.Review(ctx, key); err != nil {
		t.Fatalf("Review = %v", err)
	}
	if err := manager.Enable(ctx, key, allowDecisions(manifest)); err != nil {
		t.Fatalf("Enable after review = %v", err)
	}
}

// TestAppDirectoryTwoOpenReviewsKeepEachOthersStagedTrees plans replacements
// for two plugins, checks global reconciliation keeps both review trees, and
// proves applying one still publishes the other.
func TestAppDirectoryTwoOpenReviewsKeepEachOthersStagedTrees(t *testing.T) {
	ctx := context.Background()
	manifestA := appDirectoryManifest("acme.alpha")
	manifestB := appDirectoryManifest("acme.beta")
	entryA := appDirectoryEntry(t, manifestA, "alpha-one", "")
	entryB := appDirectoryEntry(t, manifestB, "beta-one", "")
	stagedA := stagedReplacement(t, nextVersion(manifestA, "1.1.0", nil), "alpha-two")
	stagedB := stagedReplacement(t, nextVersion(manifestB, "1.1.0", nil), "beta-two")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entryA, entryB}}
	source.stageFn = func(selected string) (appplugin.AppDirectoryStagedPackage, error) {
		if selected == "/selected/alpha" {
			return stagedA, nil
		}
		return stagedB, nil
	}
	manager, _, _, _ := newAppDirectoryManager(t, manifestA, source, nil, nil, nil)

	planA, err := manager.PlanAppDirectoryUpdate(ctx, manifestA.ID, "/selected/alpha")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate alpha = %v", err)
	}
	planB, err := manager.PlanAppDirectoryUpdate(ctx, manifestB.ID, "/selected/beta")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate beta = %v", err)
	}
	if _, err := manager.List(ctx); err != nil {
		t.Fatalf("List = %v", err)
	}
	calls := source.reconciledKeepSets()
	last := calls[len(calls)-1]
	kept := make(map[string]bool, len(last))
	for _, directory := range last {
		kept[directory] = true
	}
	if len(last) != 2 || !kept[stagedA.Directory] || !kept[stagedB.Directory] {
		t.Fatalf("reconciliation keep set = %v, want both open reviews", last)
	}

	if err := manager.ApplyAppDirectoryUpdate(ctx, planA,
		allowDecisions(manifestA)); err != nil {
		t.Fatalf("ApplyAppDirectoryUpdate alpha = %v", err)
	}
	if _, err := os.Stat(stagedB.Directory); err != nil {
		t.Fatalf("applying alpha deleted beta's staged tree: %v", err)
	}
	if err := manager.ApplyAppDirectoryUpdate(ctx, planB,
		allowDecisions(manifestB)); err != nil {
		t.Fatalf("ApplyAppDirectoryUpdate beta after alpha = %v", err)
	}
	if _, err := os.Stat(stagedB.Directory); !os.IsNotExist(err) {
		t.Fatalf("beta's staged tree survived its publication: %v", err)
	}
}

// TestAppDirectoryPublishFailureReloadsTheEnabledPackage proves a failed
// replacement does not leave an enabled plugin unloaded after its files were
// briefly released for the swap.
func TestAppDirectoryPublishFailureReloadsTheEnabledPackage(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	staged := stagedReplacement(t, v2, "digest-two")
	source := &fakeAppDirectory{writable: true,
		entries: []appplugin.AppDirectoryEntry{entry}}
	source.stageFn = func(string) (appplugin.AppDirectoryStagedPackage, error) {
		return staged, nil
	}
	publishErr := errors.New("disk full")
	source.replaceFn = func(string, string) error { return publishErr }
	runtime := newTrackingRuntime()
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, runtime, nil)
	key := "app-directory/" + manifest.ID

	if err := reviewedEnable(t, manager, key, manifest); err != nil {
		t.Fatalf("Enable = %v", err)
	}
	plan, err := manager.PlanAppDirectoryUpdate(ctx, key, "/selected/package")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	if err := manager.ApplyAppDirectoryUpdate(ctx, plan, nil); !errors.Is(err, publishErr) {
		t.Fatalf("ApplyAppDirectoryUpdate = %v", err)
	}
	if got := runtime.activeInstances(); got != 1 {
		t.Fatalf("active instances after failed publish = %d, want the old package",
			got)
	}
	unchanged := findAppDirectoryPlugin(t, manager, manifest.ID)
	if !unchanged.Enabled || unchanged.Version != "1.0.0" ||
		unchanged.PackageSHA256 != "digest-one" {
		t.Fatalf("plugin after failed publish = %+v", unchanged)
	}
	if unchanged.AppDirectory == nil || unchanged.AppDirectory.Update != nil {
		t.Fatalf("failed publish left progress: %+v", unchanged.AppDirectory)
	}
	if got := source.discardedPackages(); len(got) != 1 {
		t.Fatalf("staged copies discarded = %v", got)
	}
}

// TestAppDirectoryListReconcilesAndKeepsAnOpenReview checks the recovery
// points: listing runs reconciliation, while a pending review's staged copy is
// preserved so the review stays publishable.
func TestAppDirectoryListReconcilesAndKeepsAnOpenReview(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	staged := stagedReplacement(t, v2, "digest-two")
	source, _ := replacementSource(t, entry, staged, entry)
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	if _, err := manager.List(ctx); err != nil {
		t.Fatalf("List = %v", err)
	}
	if calls := source.reconciledKeepSets(); len(calls) != 1 || len(calls[0]) != 0 {
		t.Fatalf("initial reconciliation calls = %v", calls)
	}
	if _, err := manager.PlanAppDirectoryUpdate(ctx,
		"app-directory/"+manifest.ID, "/selected/package"); err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	if _, err := manager.List(ctx); err != nil {
		t.Fatalf("List during review = %v", err)
	}
	calls := source.reconciledKeepSets()
	last := calls[len(calls)-1]
	if len(last) != 1 || last[0] != staged.Directory {
		t.Fatalf("reconciliation did not keep the staged review: %v", calls)
	}
}

func TestAppDirectoryUpdateDiscardClosesTheReviewWithoutTouchingThePackage(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	staged := stagedReplacement(t, v2, "digest-two")
	source, replaced := replacementSource(t, entry, staged, entry)
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	plan, err := manager.PlanAppDirectoryUpdate(ctx, manifest.ID, "/selected/package")
	if err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	if err := manager.DiscardAppDirectoryUpdate(ctx, plan); err != nil {
		t.Fatalf("DiscardAppDirectoryUpdate = %v", err)
	}
	if len(source.discardedPackages()) != 1 {
		t.Fatalf("staged package was not discarded")
	}
	if *replaced {
		t.Fatal("discarding published the replacement")
	}
	unchanged := findAppDirectoryPlugin(t, manager, manifest.ID)
	if unchanged.AppDirectory == nil || unchanged.AppDirectory.Update != nil {
		t.Fatalf("discard left progress: %+v", unchanged.AppDirectory)
	}
	if _, err := os.Stat(staged.Directory); !os.IsNotExist(err) {
		t.Fatalf("staged package still exists: %v", err)
	}
	// A discarded plan must not lock the id against a fresh plan.
	if _, err := manager.PlanAppDirectoryUpdate(ctx, manifest.ID,
		"/selected/package"); err != nil {
		t.Fatalf("PlanAppDirectoryUpdate after discard = %v", err)
	}
}

// TestAppDirectoryUninstallReleasesAnOpenUpdatePlan proves removing the
// package discards its staged replacement and progress, so reinstalling the
// same id can plan again without a restart.
func TestAppDirectoryUninstallReleasesAnOpenUpdatePlan(t *testing.T) {
	ctx := context.Background()
	manifest := appDirectoryManifest("acme.manager")
	entry := appDirectoryEntry(t, manifest, "digest-one", "")
	v2 := nextVersion(manifest, "1.1.0", nil)
	staged := stagedReplacement(t, v2, "digest-two")
	source, _ := replacementSource(t, entry, staged, entry)
	manager, _, _, _ := newAppDirectoryManager(t, manifest, source, nil, nil, nil)

	if _, err := manager.PlanAppDirectoryUpdate(ctx, manifest.ID,
		"/selected/package"); err != nil {
		t.Fatalf("PlanAppDirectoryUpdate = %v", err)
	}
	if err := manager.Uninstall(ctx, manifest.ID, false); err != nil {
		t.Fatalf("Uninstall = %v", err)
	}
	if _, err := os.Stat(staged.Directory); !os.IsNotExist(err) {
		t.Fatalf("uninstall left the staged package: %v", err)
	}
	// The package comes back (for example a user copies it in again).
	source.setEntries(entry)
	if _, err := manager.PlanAppDirectoryUpdate(ctx, manifest.ID,
		"/selected/package"); err != nil {
		t.Fatalf("PlanAppDirectoryUpdate after uninstall = %v", err)
	}
}
