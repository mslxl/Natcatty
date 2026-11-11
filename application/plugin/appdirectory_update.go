package plugin

import (
	"context"
	"errors"
	"fmt"
	"time"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// AppDirectoryStagedPackage is one validated replacement written under the
// install root's private staging area. Discovery ignores the staging area, so
// nothing observes these bytes until ReplacePackage publishes them.
type AppDirectoryStagedPackage struct {
	Directory string
	Manifest  domainplugin.Manifest
	Digest    string
}

// AppDirectoryUpdateSource stages and publishes a user-selected replacement.
// A source that cannot update (for example a host without a writable install
// root) does not implement it.
type AppDirectoryUpdateSource interface {
	// StageUpdate validates source, a package directory or .natplug archive,
	// without executing guest code, and writes a staged copy under the install
	// root.
	StageUpdate(ctx context.Context, source string) (AppDirectoryStagedPackage, error)
	// ReplacePackage validates the staged tree again, proves it still matches
	// expectDigest, and publishes it over target.
	ReplacePackage(ctx context.Context, staged, target, expectDigest string) error
	// DiscardStaged removes one staged copy.
	DiscardStaged(ctx context.Context, staged string) error
}

// AppDirectoryUpdatePlan is the app-directory-specific part of an UpdatePlan.
// The package is already staged when the review opens; nothing is visible to
// the loader until the user confirms.
type AppDirectoryUpdatePlan struct {
	FromVersion string
	FromDigest  string
	ToVersion   string
	ToDigest    string
	Staged      AppDirectoryStagedPackage
	Views       []domainplugin.ViewConsent
	Commands    []domainplugin.CommandConsent
}

// AppDirectoryRecovery repairs a package publication interrupted between its
// renames. keepStaged names every staged copy an open review still owns,
// across all plugins, not only the one being listed or planned.
type AppDirectoryRecovery interface {
	ReconcilePackages(ctx context.Context, keepStaged []string) error
}

// ErrAppDirectoryUpdateUnsupported reports a host whose app-directory source
// cannot stage a replacement.
var ErrAppDirectoryUpdateUnsupported = errors.New(
	"plugin: this app-directory source does not support updates")

// ErrAppDirectoryUpdateInProgress reports a second update review for a plugin
// that already has one staged.
var ErrAppDirectoryUpdateInProgress = errors.New(
	"plugin: an app-directory update is already staged")

// appDirectoryUpdateStatus returns a copy of the pending progress for id.
func (m *Manager) appDirectoryUpdateStatus(id string) *AppDirectoryUpdateStatus {
	if m == nil {
		return nil
	}
	m.appDirMu.Lock()
	defer m.appDirMu.Unlock()
	progress, ok := m.appDirUpdates[id]
	if !ok {
		return nil
	}
	return &progress
}

func (m *Manager) setAppDirectoryUpdate(id string,
	progress AppDirectoryUpdateStatus) {
	m.appDirMu.Lock()
	defer m.appDirMu.Unlock()
	if m.appDirUpdates == nil {
		m.appDirUpdates = make(map[string]AppDirectoryUpdateStatus)
	}
	m.appDirUpdates[id] = progress
}

func (m *Manager) clearAppDirectoryUpdate(id string) {
	m.appDirMu.Lock()
	defer m.appDirMu.Unlock()
	delete(m.appDirUpdates, id)
}

// appDirectoryUpdateID accepts either a bare plugin id or the source-qualified
// key the Settings adapter uses, so both surfaces address the same package.
func appDirectoryUpdateID(id string) string {
	if appID, ok := appDirectoryKeyID(id); ok {
		return appID
	}
	return id
}

// reconcileAppDirectoryLocked repairs an interrupted publication. The caller
// holds appDirUpdateMu, so no stage or publish is running.
func (m *Manager) reconcileAppDirectoryLocked(ctx context.Context) error {
	if m == nil || m.appDirectory == nil {
		return nil
	}
	recoverer, ok := m.appDirectory.(AppDirectoryRecovery)
	if !ok {
		return nil
	}
	// Every open plan owns its staged tree, whichever plugin it belongs to.
	// Reconciliation is global, so a keep list limited to the current plugin
	// would delete another plugin's review bytes.
	m.appDirMu.Lock()
	keep := make([]string, 0, len(m.appDirUpdates))
	for _, progress := range m.appDirUpdates {
		if progress.StagedDirectory != "" {
			keep = append(keep, progress.StagedDirectory)
		}
	}
	m.appDirMu.Unlock()
	return recoverer.ReconcilePackages(ctx, keep)
}

// reconcileAppDirectory repairs leftover publication state when no update is
// in flight. Listing and startup both call it, so a crash cannot leave the
// only copy of a package hidden under the staging directory.
func (m *Manager) reconcileAppDirectory(ctx context.Context) error {
	m.appDirUpdateMu.Lock()
	defer m.appDirUpdateMu.Unlock()
	return m.reconcileAppDirectoryLocked(ctx)
}

func (m *Manager) appDirectoryUpdater() (AppDirectoryUpdateSource, error) {
	if m == nil || m.appDirectory == nil {
		return nil, ErrAppDirectoryUpdateUnsupported
	}
	updater, ok := m.appDirectory.(AppDirectoryUpdateSource)
	if !ok {
		return nil, ErrAppDirectoryUpdateUnsupported
	}
	return updater, nil
}

// PlanAppDirectoryUpdate validates a user-selected directory or .natplug
// archive, stages it under a writable install root, and returns a reviewable
// plan. The current package keeps running and the staged bytes stay hidden
// until ApplyAppDirectoryUpdate.
func (m *Manager) PlanAppDirectoryUpdate(ctx context.Context, id,
	sourcePath string) (UpdatePlan, error) {
	id = appDirectoryUpdateID(id)
	m.appDirUpdateMu.Lock()
	defer m.appDirUpdateMu.Unlock()
	if err := m.reconcileAppDirectoryLocked(ctx); err != nil {
		return UpdatePlan{}, err
	}
	updater, err := m.appDirectoryUpdater()
	if err != nil {
		return UpdatePlan{}, err
	}
	if !m.appDirectory.Writable() {
		return UpdatePlan{}, &ReadOnlyAppDirectoryError{ID: id}
	}
	if progress := m.appDirectoryUpdateStatus(id); progress != nil &&
		progress.Stage != "" {
		return UpdatePlan{}, fmt.Errorf("%w: %s", ErrAppDirectoryUpdateInProgress, id)
	}
	// Planning is based on the package present now, not on a scan that could
	// predate a replacement.
	m.freshAppDirectoryEntries()
	entry, ok, err := m.appDirectoryEntry(ctx, id)
	if err != nil {
		return UpdatePlan{}, err
	}
	if !ok {
		return UpdatePlan{}, fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if entry.Problem != "" {
		return UpdatePlan{}, &AppDirectoryInvalidError{ID: id, Problem: entry.Problem}
	}
	if with, err := m.appDirectoryConflictWith(ctx, id); err != nil {
		return UpdatePlan{}, err
	} else if with != "" {
		return UpdatePlan{}, &AppDirectoryConflictError{ID: id, With: with}
	}
	staged, err := updater.StageUpdate(ctx, sourcePath)
	if err != nil {
		return UpdatePlan{}, err
	}
	discard := func() {
		_ = updater.DiscardStaged(context.Background(), staged.Directory)
	}
	if staged.Manifest.ID != id {
		discard()
		return UpdatePlan{}, &VersionError{ID: id, Problem: fmt.Sprintf(
			"selected package id %q does not match the installed app-directory package",
			staged.Manifest.ID)}
	}
	if staged.Manifest.Version == entry.Manifest.Version && staged.Digest == entry.Digest {
		discard()
		return UpdatePlan{}, fmt.Errorf("%w: %s is already version %s",
			ErrNoUpdateAvailable, id, staged.Manifest.Version)
	}
	oldRequired, oldOptional, err := entry.Manifest.Permissions.Requests()
	if err != nil {
		discard()
		return UpdatePlan{}, err
	}
	// A previously approved package compares permissions against the approved
	// declaration, so the diff is exactly what the user approved last time.
	record, approved, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		discard()
		return UpdatePlan{}, err
	}
	if approved {
		oldRequired, oldOptional = record.Request()
	}
	newRequired, newOptional, err := staged.Manifest.Permissions.Requests()
	if err != nil {
		discard()
		return UpdatePlan{}, err
	}
	diff := domainplugin.DiffPermissions(oldRequired, oldOptional,
		newRequired, newOptional)
	plan := UpdatePlan{
		ID:              id,
		From:            entry.Manifest.Version,
		To:              staged.Manifest.Version,
		Diff:            diff,
		RequiresConsent: updateRequiredConsent(record, approved, newRequired, diff),
		PackageSHA256:   staged.Digest,
		AppDirectory: &AppDirectoryUpdatePlan{
			FromVersion: entry.Manifest.Version,
			FromDigest:  entry.Digest,
			ToVersion:   staged.Manifest.Version,
			ToDigest:    staged.Digest,
			Staged:      staged,
			Views:       appDirectoryViewConsents(staged.Manifest),
			Commands:    appDirectoryCommandConsents(staged.Manifest),
		},
	}
	m.setAppDirectoryUpdate(id, AppDirectoryUpdateStatus{
		FromVersion:     entry.Manifest.Version,
		ToVersion:       staged.Manifest.Version,
		FromDigest:      entry.Digest,
		ToDigest:        staged.Digest,
		Stage:           "staged",
		StagedDirectory: staged.Directory,
	})
	return plan, nil
}

// ApplyAppDirectoryUpdate publishes a reviewed replacement. The current
// package is untouched until every newly required permission is allowed; a
// denied decision discards the staged copy and leaves the old package enabled
// or disabled exactly as it was. A stale plan is refused instead of loading
// bytes the review did not show.
func (m *Manager) ApplyAppDirectoryUpdate(ctx context.Context, plan UpdatePlan,
	decisions []domainplugin.PermissionDecision) error {
	plan.ID = appDirectoryUpdateID(plan.ID)
	m.appDirUpdateMu.Lock()
	defer m.appDirUpdateMu.Unlock()
	update := plan.AppDirectory
	if update == nil {
		return errors.New("plugin: not an app-directory update plan")
	}
	updater, err := m.appDirectoryUpdater()
	if err != nil {
		return err
	}
	progress := m.appDirectoryUpdateStatus(plan.ID)
	pending := progress != nil
	discard := func() {
		m.clearAppDirectoryUpdate(plan.ID)
		_ = updater.DiscardStaged(context.Background(),
			update.Staged.Directory)
	}
	if !pending || progress.Stage != "staged" ||
		progress.ToDigest != update.ToDigest ||
		update.Staged.Manifest.ID != plan.ID {
		discard()
		return fmt.Errorf("%w: %s", ErrStaleUpdatePlan, plan.ID)
	}
	if !m.appDirectory.Writable() {
		discard()
		return &ReadOnlyAppDirectoryError{ID: plan.ID}
	}
	m.freshAppDirectoryEntries()
	entry, ok, err := m.appDirectoryEntry(ctx, plan.ID)
	if err != nil {
		discard()
		return err
	}
	if !ok {
		discard()
		return fmt.Errorf("%w: %s", ErrNotInstalled, plan.ID)
	}
	if entry.Digest != update.FromDigest ||
		entry.Manifest.Version != update.FromVersion {
		discard()
		return fmt.Errorf("%w: current %s %s, plan expected %s %s",
			ErrStaleUpdatePlan, entry.Manifest.Version, shortDigest(entry.Digest),
			update.FromVersion, shortDigest(update.FromDigest))
	}
	if staged := update.Staged; staged.Digest != update.ToDigest ||
		staged.Manifest.Version != update.ToVersion {
		discard()
		return fmt.Errorf("%w: staged package does not match the review",
			ErrStaleUpdatePlan)
	}
	record, approved, err := m.appDirectoryRecord(ctx, plan.ID)
	if err != nil {
		discard()
		return err
	}
	record.ID = plan.ID
	record.Name = update.Staged.Manifest.Name
	record.Version = update.ToVersion
	record.Source = domainplugin.SourceAppDirectory
	record.Required, record.Optional, err = update.Staged.Manifest.Permissions.Requests()
	if err != nil {
		discard()
		return err
	}
	record.Dependencies = append([]domainplugin.Dependency(nil),
		update.Staged.Manifest.Dependencies...)
	index, err := decisionIndex(record, decisions)
	if err != nil {
		discard()
		return err
	}
	now := m.now().UTC()
	for _, request := range plan.RequiresConsent {
		decision, provided := index[request.Permission]
		if !provided || !decision.Allow {
			// Denial is not a partial update: the old package keeps its bytes
			// and its enabled or disabled state.
			discard()
			m.audit.Record(domainplugin.AuditEvent{
				Time: now, Event: domainplugin.AuditDeny, PluginID: plan.ID,
				Source: domainplugin.SourceAppDirectory, Version: update.ToVersion,
				Permission: request.Permission, Scope: scopePointer(request.Scope),
				Reason: "app-directory update required",
			})
			return &PermissionDeniedError{Permission: request.Permission}
		}
	}
	grants, err := m.updateGrants(record, approved, index, now)
	if err != nil {
		discard()
		return err
	}
	wasEnabled := record.Enabled
	subject := SubjectForInstalled(domainplugin.SourceAppDirectory, plan.ID)
	var unloadErr error
	if wasEnabled {
		// The guest must release the module before the directory is replaced;
		// Windows cannot rename a file that is still mapped.
		if fiber, live := m.appDirectoryFiber(plan.ID); live {
			unloadErr = m.container.Unload(ctx, fiber.ID())
		}
		m.authority.Reset(subject)
	}
	if unloadErr != nil {
		discard()
		return unloadErr
	}
	m.setAppDirectoryUpdate(plan.ID, AppDirectoryUpdateStatus{
		FromVersion:     update.FromVersion,
		ToVersion:       update.ToVersion,
		FromDigest:      update.FromDigest,
		ToDigest:        update.ToDigest,
		Stage:           "applying",
		StagedDirectory: update.Staged.Directory,
	})
	if err := updater.ReplacePackage(ctx, update.Staged.Directory,
		entry.Directory, update.ToDigest); err != nil {
		discard()
		if !wasEnabled {
			return err
		}
		// The old package was only unloaded to release its files. A failed
		// publication leaves it in place, so put the enabled plugin back
		// instead of leaving it silently unloaded.
		m.authority.SetGrants(subject, record.Grants)
		if reloadErr := m.loadAppDirectory(ctx, plan.ID, entry.Directory); reloadErr != nil {
			return errors.Join(err, reloadErr)
		}
		return err
	}
	record.Grants = grants
	record.PackageSHA256 = update.ToDigest
	if !approved {
		record.InstalledAt = now
	}
	if wasEnabled {
		record.Enabled = true
		record.Reason = ""
	}
	m.freshAppDirectoryEntries()
	m.clearAppDirectoryUpdate(plan.ID)
	if err := m.saveAppDirectoryRecord(ctx, record); err != nil {
		return err
	}
	m.audit.Record(domainplugin.AuditEvent{
		Time: now, Event: domainplugin.AuditUpdate, PluginID: plan.ID,
		Source: domainplugin.SourceAppDirectory, Version: update.ToVersion,
		Reason: "app-directory package updated",
	})
	m.audit.Record(domainplugin.AuditEvent{
		Time: now, Event: domainplugin.AuditTrust, PluginID: plan.ID,
		Source: domainplugin.SourceAppDirectory, Version: update.ToVersion,
		Reason: "app-directory update approved",
	})
	if !wasEnabled {
		return nil
	}
	m.authority.SetGrants(subject, grants)
	for _, grant := range grants {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditGrant, PluginID: plan.ID,
			Source: domainplugin.SourceAppDirectory, Version: update.ToVersion,
			Permission: grant.Permission, Scope: scopePointer(grant.Scope),
			Reason: grantReason(grant),
		})
	}
	return m.loadAppDirectory(ctx, plan.ID, entry.Directory)
}

// updateRequiredConsent lists every required permission the review must ask
// for: the permission diff plus any required row the record does not already
// grant. A never-approved package updates only through a complete approval.
func updateRequiredConsent(record domainplugin.InstallRecord, approved bool,
	newRequired []domainplugin.PermissionRequest,
	diff domainplugin.PermissionDiff) []domainplugin.PermissionRequest {
	required := diff.RequiringConsent()
	seen := make(map[domainplugin.Permission]bool, len(required))
	for _, request := range required {
		seen[request.Permission] = true
	}
	for _, request := range newRequired {
		if seen[request.Permission] {
			continue
		}
		if approved {
			if grant, ok := record.Grant(request.Permission); ok &&
				!grant.Pending && grant.Scope.Equal(request.Scope) {
				continue
			}
		}
		required = append(required, request)
		seen[request.Permission] = true
	}
	return required
}

// updateGrants keeps every existing grant that still matches the new manifest
// and turns the review's decisions into grants for the new rows. Optional rows
// the user left unchecked stay ungranted.
func (m *Manager) updateGrants(record domainplugin.InstallRecord, approved bool,
	index map[domainplugin.Permission]domainplugin.PermissionDecision,
	now time.Time) ([]domainplugin.PermissionGrant, error) {
	out := make([]domainplugin.PermissionGrant, 0,
		len(record.Required)+len(record.Optional))
	for _, request := range record.Required {
		if approved {
			if grant, ok := record.Grant(request.Permission); ok &&
				!grant.Pending && grant.Scope.Equal(request.Scope) {
				grant.Optional = false
				out = append(out, grant)
				continue
			}
		}
		decision, provided := index[request.Permission]
		if !provided || !decision.Allow {
			return nil, &PermissionDeniedError{Permission: request.Permission}
		}
		grant, err := m.grantFor(request, decision, provided, false, now)
		if err != nil {
			return nil, err
		}
		out = append(out, grant)
	}
	for _, request := range record.Optional {
		if approved {
			if grant, ok := record.Grant(request.Permission); ok &&
				!grant.Pending && grant.Scope.Equal(request.Scope) {
				grant.Optional = true
				out = append(out, grant)
				continue
			}
		}
		decision, provided := index[request.Permission]
		if !provided || !decision.Allow {
			continue
		}
		grant, err := m.grantFor(request, decision, provided, true, now)
		if err != nil {
			return nil, err
		}
		out = append(out, grant)
	}
	return out, nil
}

// DiscardAppDirectoryUpdate removes a staged replacement and closes its
// review without touching the installed package.
func (m *Manager) DiscardAppDirectoryUpdate(ctx context.Context,
	plan UpdatePlan) error {
	plan.ID = appDirectoryUpdateID(plan.ID)
	m.appDirUpdateMu.Lock()
	defer m.appDirUpdateMu.Unlock()
	update := plan.AppDirectory
	if update == nil {
		return nil
	}
	progress := m.appDirectoryUpdateStatus(plan.ID)
	if progress == nil || progress.ToDigest != update.ToDigest {
		return nil
	}
	m.clearAppDirectoryUpdate(plan.ID)
	updater, err := m.appDirectoryUpdater()
	if err != nil {
		return err
	}
	return updater.DiscardStaged(ctx, update.Staged.Directory)
}

func appDirectoryViewConsents(manifest domainplugin.Manifest) []domainplugin.ViewConsent {
	if len(manifest.Contributions.Views) == 0 {
		return nil
	}
	out := make([]domainplugin.ViewConsent, 0, len(manifest.Contributions.Views))
	for _, view := range manifest.Contributions.Views {
		out = append(out, domainplugin.ViewConsent{
			ID: view.ID, Title: view.Title,
			Placements: append([]domainplugin.Placement(nil), view.Placements...),
		})
	}
	return out
}

func appDirectoryCommandConsents(manifest domainplugin.Manifest) []domainplugin.CommandConsent {
	if len(manifest.Contributions.Commands) == 0 {
		return nil
	}
	out := make([]domainplugin.CommandConsent, 0, len(manifest.Contributions.Commands))
	for _, command := range manifest.Contributions.Commands {
		out = append(out, domainplugin.CommandConsent{
			ID: command.ID, Title: command.Title,
		})
	}
	return out
}
