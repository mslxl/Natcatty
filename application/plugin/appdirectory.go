package plugin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

// appDirectoryGroup is the container loader group for app-directory packages.
// It is separate from the installed group so an installed copy and an
// app-directory copy of the same id never share a fiber identity.
const appDirectoryGroup = "app-directory"

// appDirectoryKeyID recognizes the explicit source-qualified key the Settings
// adapter passes for app-directory actions. An explicit key always targets the
// app-directory copy, so an installed copy with the same id keeps its own
// actions.
func appDirectoryKeyID(key string) (string, bool) {
	prefix := string(domainplugin.SourceAppDirectory) + "/"
	if !strings.HasPrefix(key, prefix) {
		return "", false
	}
	id := strings.TrimPrefix(key, prefix)
	return id, id != ""
}

// AppDirectoryEntry is one package discovered under the install-relative
// plugins directory. Problem is the structural validation failure that kept a
// package from being usable; Manifest is still populated when it decoded.
type AppDirectoryEntry struct {
	// Directory is the absolute package directory.
	Directory string
	// ID is the manifest id when it decoded, otherwise the directory name.
	ID       string
	Manifest domainplugin.Manifest
	// Digest is the deterministic tree digest computed by the loader. It is
	// empty for a package that failed before the tree was read.
	Digest  string
	Problem string
}

// AppDirectorySource discovers app-directory packages without seeding user
// data or executing guest code. Writable reports whether the install root
// permits update and uninstall. RemovePackage deletes one package directory
// and must refuse a path outside the install root.
type AppDirectorySource interface {
	Scan(ctx context.Context) ([]AppDirectoryEntry, error)
	Writable() bool
	RemovePackage(ctx context.Context, directory string) error
}

// AppDirectoryStateStore persists per-user app-directory enable state, the
// approved digest, and grants. It is deliberately separate from install.json
// and builtins.json: the install root, not this store, owns the package.
type AppDirectoryStateStore interface {
	AppDirectoryRecords(ctx context.Context) ([]domainplugin.InstallRecord, error)
	AppDirectoryRecord(ctx context.Context, id string) (domainplugin.InstallRecord, bool, error)
	SaveAppDirectoryRecord(ctx context.Context, record domainplugin.InstallRecord) error
	DeleteAppDirectoryRecord(ctx context.Context, id string) error
}

// MemoryAppDirectoryStateStore is a deterministic state store for tests and
// for a host without persistent state.
type MemoryAppDirectoryStateStore struct {
	mu      sync.Mutex
	records map[string]domainplugin.InstallRecord
}

// NewMemoryAppDirectoryStateStore returns an empty store.
func NewMemoryAppDirectoryStateStore() *MemoryAppDirectoryStateStore {
	return &MemoryAppDirectoryStateStore{records: make(map[string]domainplugin.InstallRecord)}
}

// AppDirectoryRecords implements AppDirectoryStateStore.
func (s *MemoryAppDirectoryStateStore) AppDirectoryRecords(
	_ context.Context) ([]domainplugin.InstallRecord, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domainplugin.InstallRecord, 0, len(s.records))
	for _, record := range s.records {
		out = append(out, record)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// AppDirectoryRecord implements AppDirectoryStateStore.
func (s *MemoryAppDirectoryStateStore) AppDirectoryRecord(_ context.Context,
	id string) (domainplugin.InstallRecord, bool, error) {
	if s == nil {
		return domainplugin.InstallRecord{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[id]
	return record, ok, nil
}

// SaveAppDirectoryRecord implements AppDirectoryStateStore.
func (s *MemoryAppDirectoryStateStore) SaveAppDirectoryRecord(_ context.Context,
	record domainplugin.InstallRecord) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = make(map[string]domainplugin.InstallRecord)
	}
	s.records[record.ID] = record
	return nil
}

// DeleteAppDirectoryRecord implements AppDirectoryStateStore.
func (s *MemoryAppDirectoryStateStore) DeleteAppDirectoryRecord(_ context.Context,
	id string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, id)
	return nil
}

// AppDirectoryStatus is the app-directory-specific part of the plugin read
// model. It is nil for every other source.
type AppDirectoryStatus struct {
	Path              string
	Digest            string
	RecordedDigest    string
	DigestRecorded    bool
	DigestChanged     bool
	NeedsApproval     bool
	Conflict          bool
	ConflictWith      string
	Malformed         bool
	Problem           string
	Missing           bool
	Writable          bool
	Unavailable       bool
	UnavailableReason string
	Views             []AppDirectoryView
	// Update reports a user-selected replacement that has been staged and is
	// waiting for review or publication. It is nil when no update is pending.
	Update *AppDirectoryUpdateStatus
}

// AppDirectoryUpdateStatus is the progress of one staged replacement. Stage is
// "staged" while the review is open and "applying" during publication.
type AppDirectoryUpdateStatus struct {
	FromVersion string
	ToVersion   string
	FromDigest  string
	ToDigest    string
	Stage       string
	// StagedDirectory is the hidden staged copy, retained across listing so
	// crash reconciliation does not delete a pending review's bytes.
	StagedDirectory string
}

// AppDirectoryView is one declared View Contribution in the read model.
type AppDirectoryView struct {
	ID         string
	Title      string
	Placements []domainplugin.Placement
}

// WithAppDirectory configures the read-only discovery source and the separate
// per-user state store. Without a source no app-directory plugins are listed.
func WithAppDirectory(source AppDirectorySource,
	state AppDirectoryStateStore) ManagerOption {
	return func(o *managerOptions) {
		o.appDirectory = source
		if state != nil {
			o.appDirectoryState = state
		}
	}
}

// AppDirectoryApprovalError reports that the current package has no approved
// digest or no complete grant set, so enabling requires a consent review.
type AppDirectoryApprovalError struct {
	ID             string
	Path           string
	RecordedDigest string
	CurrentDigest  string
}

func (e *AppDirectoryApprovalError) Error() string {
	return fmt.Sprintf("plugin: %s: %s: record %s, current %s",
		domainplugin.ReasonApprovalRequired, e.ID, shortDigest(e.RecordedDigest),
		shortDigest(e.CurrentDigest))
}

// Code returns the stable reason code.
func (e *AppDirectoryApprovalError) Code() string {
	return domainplugin.ReasonApprovalRequired
}

// ErrAppDirectoryStaleReview reports package bytes that changed between the
// consent review and the enable click. The plugin stays unloaded; the user
// must review the new bytes before they can be approved.
var ErrAppDirectoryStaleReview = errors.New(
	"plugin: app-directory package changed after review")

// AppDirectoryStaleReviewError names the reviewed and current digests.
type AppDirectoryStaleReviewError struct {
	ID             string
	ReviewedDigest string
	CurrentDigest  string
}

func (e *AppDirectoryStaleReviewError) Error() string {
	if e.ReviewedDigest == "" {
		return fmt.Sprintf("plugin: %s: %s: no current review, current %s",
			domainplugin.ReasonPackageChanged, e.ID, shortDigest(e.CurrentDigest))
	}
	return fmt.Sprintf("plugin: %s: %s: reviewed %s, current %s",
		domainplugin.ReasonPackageChanged, e.ID, shortDigest(e.ReviewedDigest),
		shortDigest(e.CurrentDigest))
}

// Code returns the stable reason code.
func (e *AppDirectoryStaleReviewError) Code() string {
	return domainplugin.ReasonPackageChanged
}

// Unwrap lets callers test with errors.Is(err, ErrAppDirectoryStaleReview).
func (e *AppDirectoryStaleReviewError) Unwrap() error {
	return ErrAppDirectoryStaleReview
}

// AppDirectoryInvalidError reports a malformed app-directory package.
type AppDirectoryInvalidError struct {
	ID      string
	Problem string
}

func (e *AppDirectoryInvalidError) Error() string {
	return fmt.Sprintf("plugin: %s: %s: %s",
		domainplugin.ReasonPackageMalformed, e.ID, e.Problem)
}

// Code returns the stable reason code.
func (e *AppDirectoryInvalidError) Code() string {
	return domainplugin.ReasonPackageMalformed
}

// AppDirectoryConflictError reports an app-directory package whose id is
// already used by a higher-precedence copy.
type AppDirectoryConflictError struct {
	ID   string
	With string
}

func (e *AppDirectoryConflictError) Error() string {
	return fmt.Sprintf("plugin: %s: %s conflicts with %s",
		domainplugin.ReasonPackageConflict, e.ID, e.With)
}

// Code returns the stable reason code.
func (e *AppDirectoryConflictError) Code() string {
	return domainplugin.ReasonPackageConflict
}

// ErrReadOnlyAppDirectory reports an update or uninstall that the install root
// cannot support.
var ErrReadOnlyAppDirectory = errors.New("plugin: install directory is read-only")

// ReadOnlyAppDirectoryError names the package directory that cannot change.
type ReadOnlyAppDirectoryError struct {
	ID   string
	Path string
}

func (e *ReadOnlyAppDirectoryError) Error() string {
	return fmt.Sprintf("plugin: %s: %s: %s",
		domainplugin.ReasonReadOnlyInstallDirectory, e.ID, e.Path)
}

// Unwrap lets callers test with errors.Is(err, ErrReadOnlyAppDirectory).
func (e *ReadOnlyAppDirectoryError) Unwrap() error { return ErrReadOnlyAppDirectory }

// freshAppDirectoryEntries discards the cached scan. The next List or Enable
// rescans the install root without executing plugin code.
func (m *Manager) freshAppDirectoryEntries() {
	if m == nil {
		return
	}
	m.appDirMu.Lock()
	m.appDirScanned = false
	m.appDirEntries = nil
	m.appDirScanErr = nil
	m.appDirMu.Unlock()
}

func (m *Manager) appDirectoryEntries(ctx context.Context) ([]AppDirectoryEntry, error) {
	if m == nil || m.appDirectory == nil {
		return nil, nil
	}
	m.appDirMu.Lock()
	if m.appDirScanned {
		entries := append([]AppDirectoryEntry(nil), m.appDirEntries...)
		err := m.appDirScanErr
		m.appDirMu.Unlock()
		return entries, err
	}
	m.appDirMu.Unlock()
	entries, err := m.appDirectory.Scan(ctx)
	m.appDirMu.Lock()
	m.appDirEntries = append([]AppDirectoryEntry(nil), entries...)
	m.appDirScanned = true
	m.appDirScanErr = err
	m.appDirMu.Unlock()
	return entries, err
}

func (m *Manager) appDirectoryEntry(ctx context.Context,
	id string) (AppDirectoryEntry, bool, error) {
	entries, err := m.appDirectoryEntries(ctx)
	if err != nil {
		return AppDirectoryEntry{}, false, err
	}
	var found *AppDirectoryEntry
	for i := range entries {
		if entries[i].ID != id {
			continue
		}
		if found != nil {
			return AppDirectoryEntry{}, false, &AppDirectoryConflictError{
				ID: id, With: string(domainplugin.SourceAppDirectory),
			}
		}
		found = &entries[i]
	}
	if found == nil {
		return AppDirectoryEntry{}, false, nil
	}
	return *found, true, nil
}

func (m *Manager) appDirectoryRecord(ctx context.Context,
	id string) (domainplugin.InstallRecord, bool, error) {
	if m == nil || m.appDirectoryState == nil {
		return domainplugin.InstallRecord{}, false, nil
	}
	record, ok, err := m.appDirectoryState.AppDirectoryRecord(ctx, id)
	if err != nil || !ok {
		return record, ok, err
	}
	record.Source = domainplugin.SourceAppDirectory
	return record, true, nil
}

func (m *Manager) saveAppDirectoryRecord(ctx context.Context,
	record domainplugin.InstallRecord) error {
	if m == nil || m.appDirectoryState == nil {
		return nil
	}
	record.Source = domainplugin.SourceAppDirectory
	return m.appDirectoryState.SaveAppDirectoryRecord(ctx, record)
}

func (m *Manager) appDirectoryFiber(id string) (*Fiber, bool) {
	if m == nil || m.container == nil {
		return nil, false
	}
	return m.container.Fiber(domainplugin.NewFiberID(appDirectoryGroup, id, 1))
}

func (m *Manager) appDirectoryUnavailable() (bool, string) {
	if m == nil || m.container == nil {
		return false, ""
	}
	status := m.container.RuntimeStatus()
	if status.Engine != EngineUnavailable {
		return false, ""
	}
	return true, status.Notice()
}

// appDirectoryConflictWith names the higher-precedence copy occupying id.
// Development wins over built-in, built-in over an installed copy, and every
// one of them over app-directory. Two discovered directories with the same id
// conflict with each other.
func (m *Manager) appDirectoryConflictWith(ctx context.Context, id string) (string, error) {
	m.mu.Lock()
	_, development := m.dev[id]
	_, builtin := m.builtins[id]
	m.mu.Unlock()
	switch {
	case development:
		return string(domainplugin.SourceDevelopment), nil
	case builtin:
		return string(domainplugin.SourceBuiltIn), nil
	}
	if m.store != nil {
		if _, ok, err := m.store.Record(ctx, id); err != nil {
			return "", err
		} else if ok {
			return "installed", nil
		}
	}
	entries, err := m.appDirectoryEntries(ctx)
	if err != nil {
		return "", err
	}
	count := 0
	for _, entry := range entries {
		if entry.ID == id {
			count++
		}
	}
	if count > 1 {
		return string(domainplugin.SourceAppDirectory), nil
	}
	return "", nil
}

// appDirectorySummaries renders discovered packages and approved state records
// in the same read model as installed, development, and built-in plugins.
func (m *Manager) appDirectorySummaries(ctx context.Context) ([]InstalledPlugin, error) {
	if m == nil || m.appDirectory == nil {
		return nil, nil
	}
	entries, err := m.appDirectoryEntries(ctx)
	if err != nil {
		return nil, err
	}
	states, err := m.appDirectoryStateRecords(ctx)
	if err != nil {
		return nil, err
	}
	entryIDs := make(map[string]int, len(entries))
	for _, entry := range entries {
		entryIDs[entry.ID]++
	}
	writable := m.appDirectory.Writable()
	unavailable, unavailableReason := m.appDirectoryUnavailable()
	out := make([]InstalledPlugin, 0, len(entries)+len(states))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		record, approved := states[entry.ID]
		summary := m.appDirectorySummary(ctx, entry, record, approved,
			entryIDs[entry.ID] > 1, writable, unavailable, unavailableReason)
		out = append(out, summary)
		seen[entry.ID] = true
	}
	// A state record whose package disappeared from the app directory is still
	// listed, so the user can see the plugin and why it is unavailable.
	for id, record := range states {
		if seen[id] {
			continue
		}
		out = append(out, m.appDirectoryMissingSummary(id, record, writable,
			unavailable, unavailableReason))
	}
	return out, nil
}

func (m *Manager) appDirectoryStateRecords(
	ctx context.Context) (map[string]domainplugin.InstallRecord, error) {
	if m == nil || m.appDirectoryState == nil {
		return map[string]domainplugin.InstallRecord{}, nil
	}
	records, err := m.appDirectoryState.AppDirectoryRecords(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domainplugin.InstallRecord, len(records))
	for _, record := range records {
		record.Source = domainplugin.SourceAppDirectory
		out[record.ID] = record
	}
	return out, nil
}

func (m *Manager) appDirectorySummary(ctx context.Context, entry AppDirectoryEntry,
	record domainplugin.InstallRecord, approved, duplicate, writable, unavailable bool,
	unavailableReason string) InstalledPlugin {
	manifest := entry.Manifest
	name := manifest.Name
	if name == "" {
		name = entry.ID
	}
	summary := InstalledPlugin{
		ID:            entry.ID,
		Key:           string(domainplugin.SourceAppDirectory) + "/" + entry.ID,
		Name:          name,
		Version:       manifest.Version,
		Source:        domainplugin.SourceAppDirectory,
		Status:        StatusDisabled,
		Enabled:       record.Enabled,
		Reason:        record.Reason,
		PackageSHA256: entry.Digest,
		InstalledAt:   record.InstalledAt,
		Permissions:   appDirectoryPermissionStatuses(manifest, record),
		AppDirectory: &AppDirectoryStatus{
			Path:              entry.Directory,
			Digest:            entry.Digest,
			RecordedDigest:    record.PackageSHA256,
			DigestRecorded:    record.PackageSHA256 != "",
			DigestChanged:     approved && record.PackageSHA256 != entry.Digest,
			Malformed:         entry.Problem != "",
			Problem:           entry.Problem,
			Writable:          writable,
			Unavailable:       unavailable,
			UnavailableReason: unavailableReason,
			Views:             appDirectoryViews(manifest),
		},
	}
	summary.AppDirectory.NeedsApproval =
		appDirectoryNeedsApproval(manifest, record, approved) ||
			summary.AppDirectory.DigestChanged
	summary.AppDirectory.Update = m.appDirectoryUpdateStatus(entry.ID)
	if duplicate {
		summary.AppDirectory.Conflict = true
		summary.AppDirectory.ConflictWith = string(domainplugin.SourceAppDirectory)
	} else if with, err := m.appDirectoryConflictWith(ctx, entry.ID); err == nil &&
		with != "" {
		summary.AppDirectory.Conflict = true
		summary.AppDirectory.ConflictWith = with
	}
	switch {
	case entry.Problem != "":
		summary.Status = StatusFailed
		summary.Reason = domainplugin.ReasonPackageMalformed
		summary.AppDirectory.NeedsApproval = false
	case summary.AppDirectory.Conflict:
		summary.Reason = domainplugin.ReasonPackageConflict
		summary.AppDirectory.NeedsApproval = false
	}
	if entry.Problem == "" && !summary.AppDirectory.Conflict {
		if fiber, ok := m.appDirectoryFiber(entry.ID); ok {
			summary.State = fiber.State()
			summary.Reason = fiber.Reason()
			if summary.Reason == "" && fiber.State() != domainplugin.StateActive {
				summary.Reason = record.Reason
			}
			switch fiber.State() {
			case domainplugin.StateActive:
				summary.Status = StatusActive
			case domainplugin.StateFailed:
				summary.Status = StatusFailed
			case domainplugin.StatePending, domainplugin.StateLoading,
				domainplugin.StateUnloading:
				summary.Status = StatusPending
			}
		}
	}
	if summary.AppDirectory.Conflict || entry.Problem != "" || unavailable {
		if unavailable && !summary.AppDirectory.Conflict && entry.Problem == "" {
			summary.Reason = domainplugin.ReasonPlatformUnavailable
		}
		return summary
	}
	if summary.AppDirectory.DigestChanged && record.Enabled {
		summary.Status = StatusPending
		summary.Reason = domainplugin.ReasonPackageChanged
		return summary
	}
	if record.Enabled && summary.Status == StatusDisabled {
		summary.Status = StatusPending
		if summary.Reason == "" && summary.AppDirectory.NeedsApproval {
			summary.Reason = domainplugin.ReasonApprovalRequired
		}
	}
	if !record.Enabled && record.Reason != "" {
		summary.Status = StatusPending
	}
	return summary
}

func (m *Manager) appDirectoryMissingSummary(id string,
	record domainplugin.InstallRecord, writable, unavailable bool,
	unavailableReason string) InstalledPlugin {
	name := record.Name
	if name == "" {
		name = id
	}
	summary := InstalledPlugin{
		ID:            id,
		Key:           string(domainplugin.SourceAppDirectory) + "/" + id,
		Name:          name,
		Version:       record.Version,
		Source:        domainplugin.SourceAppDirectory,
		Status:        StatusPending,
		Enabled:       record.Enabled,
		Reason:        domainplugin.ReasonPackageMissing,
		PackageSHA256: record.PackageSHA256,
		InstalledAt:   record.InstalledAt,
		Permissions:   permissionStatuses(record),
		AppDirectory: &AppDirectoryStatus{
			RecordedDigest:    record.PackageSHA256,
			DigestRecorded:    record.PackageSHA256 != "",
			Writable:          writable,
			Unavailable:       unavailable,
			UnavailableReason: unavailableReason,
			Missing:           true,
		},
	}
	if unavailable {
		summary.Reason = domainplugin.ReasonPlatformUnavailable
	}
	return summary
}

func appDirectoryNeedsApproval(manifest domainplugin.Manifest,
	record domainplugin.InstallRecord, approved bool) bool {
	if !approved || record.PackageSHA256 == "" {
		return true
	}
	return !grantsSatisfyManifest(record, manifest)
}

func grantsSatisfyManifest(record domainplugin.InstallRecord,
	manifest domainplugin.Manifest) bool {
	required, _, err := manifest.Permissions.Requests()
	if err != nil {
		return false
	}
	for _, request := range required {
		if !record.HasScopeGrant(request.Permission, request.Scope) {
			return false
		}
	}
	return true
}

func appDirectoryPermissionStatuses(manifest domainplugin.Manifest,
	record domainplugin.InstallRecord) []PermissionStatus {
	required, optional, err := manifest.Permissions.Requests()
	if err != nil {
		return nil
	}
	out := make([]PermissionStatus, 0, len(required)+len(optional))
	for _, request := range required {
		grant, ok := record.Grant(request.Permission)
		granted := record.HasScopeGrant(request.Permission, request.Scope)
		out = append(out, PermissionStatus{
			Permission: request.Permission, Scope: grantedScope(grant, request.Scope),
			Required: true, Granted: granted, Pending: ok && grant.Pending && !granted,
		})
	}
	for _, request := range optional {
		grant, ok := record.Grant(request.Permission)
		granted := record.HasScopeGrant(request.Permission, request.Scope)
		out = append(out, PermissionStatus{
			Permission: request.Permission, Scope: grantedScope(grant, request.Scope),
			Granted: granted, Pending: ok && grant.Pending && !granted,
		})
	}
	return out
}

func appDirectoryViews(manifest domainplugin.Manifest) []AppDirectoryView {
	if len(manifest.Contributions.Views) == 0 {
		return nil
	}
	out := make([]AppDirectoryView, 0, len(manifest.Contributions.Views))
	for _, view := range manifest.Contributions.Views {
		out = append(out, AppDirectoryView{
			ID: view.ID, Title: view.Title,
			Placements: append([]domainplugin.Placement(nil), view.Placements...),
		})
	}
	return out
}

func shortDigest(digest string) string {
	if len(digest) <= 12 {
		return digest
	}
	return digest[:12]
}

// appDirectoryReviewedDigest returns the digest the latest successful review
// showed, if that review is still the one an enable may approve.
func (m *Manager) appDirectoryReviewedDigest(id string) (string, bool) {
	m.appDirMu.Lock()
	defer m.appDirMu.Unlock()
	digest, ok := m.appDirReviews[id]
	return digest, ok
}

func (m *Manager) setAppDirectoryReview(id, digest string) {
	m.appDirMu.Lock()
	defer m.appDirMu.Unlock()
	if m.appDirReviews == nil {
		m.appDirReviews = make(map[string]string)
	}
	m.appDirReviews[id] = digest
}

func (m *Manager) clearAppDirectoryReview(id string) {
	m.appDirMu.Lock()
	defer m.appDirMu.Unlock()
	delete(m.appDirReviews, id)
}

// appDirectoryConsentReview builds the approval screen for one package. The
// digest is the tree digest computed from the files the host will load, not a
// signature and not a compiled-in pin.
func (m *Manager) appDirectoryConsentReview(ctx context.Context,
	id string) (domainplugin.ConsentReview, error) {
	// The review must show the digest of the bytes a following enable will
	// load, so it never reuses a scan taken before the package was replaced.
	// The previous binding stays in place while the rescan runs; it is only
	// replaced once this review succeeds.
	m.freshAppDirectoryEntries()
	entry, ok, err := m.appDirectoryEntry(ctx, id)
	if err != nil {
		return domainplugin.ConsentReview{}, err
	}
	if !ok {
		return domainplugin.ConsentReview{}, fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if entry.Problem != "" {
		return domainplugin.ConsentReview{}, &AppDirectoryInvalidError{
			ID: id, Problem: entry.Problem,
		}
	}
	if with, err := m.appDirectoryConflictWith(ctx, id); err != nil {
		return domainplugin.ConsentReview{}, err
	} else if with != "" {
		return domainplugin.ConsentReview{}, &AppDirectoryConflictError{ID: id, With: with}
	}
	manifest := entry.Manifest
	review := domainplugin.ConsentReview{
		ID: manifest.ID, Name: manifest.Name, Version: manifest.Version,
		Source: domainplugin.SourceAppDirectory,
		Path:   entry.Directory, Digest: entry.Digest,
	}
	if record, approved, err := m.appDirectoryRecord(ctx, id); err != nil {
		return domainplugin.ConsentReview{}, err
	} else if approved && record.PackageSHA256 != entry.Digest {
		review.PreviousDigest = record.PackageSHA256
	}
	required, optional, err := manifest.Permissions.Requests()
	if err != nil {
		return domainplugin.ConsentReview{}, err
	}
	for _, request := range required {
		review.Required = append(review.Required, domainplugin.PermissionConsent{
			Permission: request.Permission, Scope: request.Scope, Required: true,
		})
	}
	for _, request := range optional {
		review.Optional = append(review.Optional, domainplugin.PermissionConsent{
			Permission: request.Permission, Scope: request.Scope,
		})
	}
	for _, view := range manifest.Contributions.Views {
		review.Views = append(review.Views, domainplugin.ViewConsent{
			ID: view.ID, Title: view.Title,
			Placements: append([]domainplugin.Placement(nil), view.Placements...),
		})
	}
	for _, section := range manifest.Contributions.VaultSections {
		review.VaultSections = append(review.VaultSections,
			domainplugin.VaultSectionConsent{
				ID: section.ID, View: section.View, Title: section.Title,
				TitleKey: section.TitleKey, Icon: section.Icon, Order: section.Order,
			})
	}
	for _, command := range manifest.Contributions.Commands {
		review.Commands = append(review.Commands, domainplugin.CommandConsent{
			ID: command.ID, Title: command.Title,
		})
	}
	m.setAppDirectoryReview(id, entry.Digest)
	return review, nil
}

// enableAppDirectory approves and activates one app-directory package. A nil
// decision slice is the direct re-enable path: it succeeds only when the
// current digest was already approved and the recorded grants still satisfy
// the manifest. A non-nil slice, including an empty one, is the reviewed
// approval path; denial is recorded and the package stays disabled.
func (m *Manager) enableAppDirectory(ctx context.Context, id string,
	decisions []domainplugin.PermissionDecision) error {
	// Approval records the digest of the bytes this enable will load. A cached
	// scan could predate a replacement, so re-read the package first; a changed
	// digest then reports approval required instead of loading new bytes under
	// the old approval.
	m.freshAppDirectoryEntries()
	entry, ok, err := m.appDirectoryEntry(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if entry.Problem != "" {
		return &AppDirectoryInvalidError{ID: id, Problem: entry.Problem}
	}
	if with, err := m.appDirectoryConflictWith(ctx, id); err != nil {
		return err
	} else if with != "" {
		return &AppDirectoryConflictError{ID: id, With: with}
	}
	// A reviewed approval is bound to the digest the review displayed. A
	// decision set without a successful review binding is never approvable:
	// the caller may be submitting rows for bytes a failed re-review could not
	// confirm. A nil decision slice is the already-approved direct path and is
	// checked against the stored digest separately.
	if decisions != nil {
		reviewed, seen := m.appDirectoryReviewedDigest(id)
		if !seen || reviewed != entry.Digest {
			return &AppDirectoryStaleReviewError{
				ID: id, ReviewedDigest: reviewed, CurrentDigest: entry.Digest,
			}
		}
	}
	if unavailable, _ := m.appDirectoryUnavailable(); unavailable {
		status := m.container.RuntimeStatus()
		return &UnavailableError{GOOS: status.GOOS, GOARCH: status.GOARCH}
	}
	record, approved, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		return err
	}
	if record.Enabled {
		if fiber, live := m.appDirectoryFiber(id); live &&
			fiber.State() == domainplugin.StateActive {
			return fmt.Errorf("%w: %s", ErrAlreadyEnabled, id)
		}
	}
	record.ID = id
	record.Name = entry.Manifest.Name
	record.Version = entry.Manifest.Version
	record.Source = domainplugin.SourceAppDirectory
	record.Required, record.Optional, err = entry.Manifest.Permissions.Requests()
	if err != nil {
		return err
	}
	record.Dependencies = append([]domainplugin.Dependency(nil),
		entry.Manifest.Dependencies...)
	record.VaultSections = append([]domainplugin.VaultSection(nil),
		entry.Manifest.Contributions.VaultSections...)
	digestMatches := approved && record.PackageSHA256 == entry.Digest
	if decisions == nil {
		if !digestMatches || !grantsSatisfyManifest(record, entry.Manifest) {
			return &AppDirectoryApprovalError{
				ID: id, Path: entry.Directory, RecordedDigest: record.PackageSHA256,
				CurrentDigest: entry.Digest,
			}
		}
		record.Grants = m.currentGrants(record, entry.Manifest)
		record.NormalizeGrants(string(SubjectForInstalled(domainplugin.SourceAppDirectory, id)))
		record.Enabled = true
		record.Reason = ""
		if err := m.saveAppDirectoryRecord(ctx, record); err != nil {
			return err
		}
		m.authority.SetGrants(
			SubjectForInstalled(domainplugin.SourceAppDirectory, id), record.Grants)
		m.audit.Record(domainplugin.AuditEvent{
			Time: m.now().UTC(), Event: domainplugin.AuditEnable, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
		})
		return m.loadAppDirectory(ctx, id, entry.Directory)
	}

	index, err := decisionIndex(record, decisions)
	if err != nil {
		return err
	}
	now := m.now().UTC()
	var grants []domainplugin.PermissionGrant
	var remembered []domainplugin.RememberedGrant
	for _, request := range record.Required {
		decision, provided := index[request.Permission]
		grant, grantErr := m.grantFor(request, decision, provided, false, now)
		if grantErr != nil || !provided || !decision.Allow {
			reason := domainplugin.PermissionReason(
				domainplugin.ReasonPermissionDenied, request.Permission)
			if grantErr != nil {
				reason = grantErr.Error()
			}
			record.Enabled = false
			record.Reason = reason
			if saveErr := m.saveAppDirectoryRecord(ctx, record); saveErr != nil {
				return errors.Join(grantErr, saveErr)
			}
			m.audit.Record(domainplugin.AuditEvent{
				Time: now, Event: domainplugin.AuditDeny, PluginID: id,
				Source: domainplugin.SourceAppDirectory, Version: record.Version,
				Permission: request.Permission, Scope: scopePointer(request.Scope),
				Reason: "required",
			})
			m.audit.Record(domainplugin.AuditEvent{
				Time: now, Event: domainplugin.AuditActivation, PluginID: id,
				Source: domainplugin.SourceAppDirectory, Version: record.Version,
				State: domainplugin.StatePending, Reason: reason,
			})
			if grantErr != nil {
				return grantErr
			}
			return &PermissionDeniedError{Permission: request.Permission}
		}
		grants = append(grants, grant)
	}
	for _, request := range record.Optional {
		decision, provided := index[request.Permission]
		if !provided || !decision.Allow {
			continue
		}
		grant, grantErr := m.grantFor(request, decision, provided, true, now)
		if grantErr != nil {
			return grantErr
		}
		grants = append(grants, grant)
		if decision.Remember {
			remembered = append(remembered, domainplugin.RememberedGrant{
				Permission: request.Permission, Scope: grant.Scope, GrantedAt: now,
			})
		}
	}
	for _, remember := range remembered {
		record.Remember(remember)
	}
	firstApproval := !approved || record.PackageSHA256 == ""
	digestChanged := approved && record.PackageSHA256 != entry.Digest
	// Merge the reviewed rows into the stored persistent grants instead of
	// replacing them: a grant added at runtime for a sibling scope and a grant
	// for a permission the manifest does not declare both survive a
	// re-approval. AddGrant replaces only the grant with the same stable id, so
	// reviewing the same resource again never duplicates it.
	instance := string(SubjectForInstalled(domainplugin.SourceAppDirectory, id))
	record.Grants = persistentGrants(record.Grants)
	record.NormalizeGrants(instance)
	for i := range grants {
		grants[i].Instance = instance
		grants[i] = grants[i].Normalize()
	}
	for _, grant := range grants {
		record.AddGrant(grant)
	}
	record.NormalizeGrants(instance)
	grants = record.Grants
	record.Enabled = true
	record.Reason = ""
	record.PackageSHA256 = entry.Digest
	record.VaultSections = append([]domainplugin.VaultSection(nil),
		entry.Manifest.Contributions.VaultSections...)
	if !approved {
		record.InstalledAt = now
	}
	if err := m.saveAppDirectoryRecord(ctx, record); err != nil {
		return err
	}
	m.clearAppDirectoryReview(id)
	m.authority.SetGrants(
		SubjectForInstalled(domainplugin.SourceAppDirectory, id), grants)
	event := domainplugin.AuditEvent{
		Time: now, PluginID: id, Source: domainplugin.SourceAppDirectory,
		Version: record.Version,
	}
	if firstApproval {
		event.Event = domainplugin.AuditEnable
	} else {
		event.Event = domainplugin.AuditUpdate
		event.Reason = "app-directory digest approved"
	}
	m.audit.Record(event)
	if digestChanged {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditTrust, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
			Reason: "digest changed; re-approved",
		})
	}
	for _, grant := range grants {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditGrant, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
			Permission: grant.Permission, Scope: scopePointer(grant.Scope),
			Reason: grantReason(grant),
		})
	}
	return m.loadAppDirectory(ctx, id, entry.Directory)
}

// currentGrants keeps every persistent grant and marks the manifest's required
// and optional rows. It is how a direct re-enable avoids a second permission
// prompt without discarding grants the user added through a consent or picker.
func (m *Manager) currentGrants(record domainplugin.InstallRecord,
	manifest domainplugin.Manifest) []domainplugin.PermissionGrant {
	required, optional, err := manifest.Permissions.Requests()
	if err != nil {
		return nil
	}
	grants, _, err := m.mergeManifestGrants(
		record.Grants, required, optional, nil, m.now().UTC())
	if err != nil {
		return nil
	}
	return grants
}

func (m *Manager) loadAppDirectory(ctx context.Context, id, directory string) error {
	if err := m.appDirectoryActivationGuard(id); err != nil {
		if record, ok, recordErr := m.appDirectoryRecord(ctx, id); recordErr == nil && ok {
			record.Reason = err.Error()
			_ = m.saveAppDirectoryRecord(ctx, record)
		}
		return err
	}
	_, loadErr := m.container.LoadAppDirectory(ctx, directory)
	if loadErr == nil {
		m.clearDiagnostic(id)
		return nil
	}
	reason, validation := configLoadReason(loadErr)
	if record, ok, err := m.appDirectoryRecord(ctx, id); err == nil && ok {
		record.Reason = reason
		_ = m.saveAppDirectoryRecord(ctx, record)
	}
	if validation != nil {
		m.setDiagnostic(id, validation)
	} else {
		m.clearDiagnostic(id)
	}
	return loadErr
}

func (m *Manager) appDirectoryActivationGuard(id string) error {
	if m == nil || m.appDirGuard == nil {
		return nil
	}
	return m.appDirGuard(id)
}

func (m *Manager) disableAppDirectory(ctx context.Context, id string) error {
	record, ok, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if !record.Enabled {
		return fmt.Errorf("%w: %s", ErrNotEnabled, id)
	}
	now := m.now().UTC()
	var unloadErr error
	if fiber, live := m.appDirectoryFiber(id); live {
		m.releaseRemoteArtifacts(ctx, fiber.ID(), "disable")
	}
	m.authority.Reset(SubjectForInstalled(domainplugin.SourceAppDirectory, id))
	if fiber, live := m.appDirectoryFiber(id); live {
		unloadErr = m.container.Unload(ctx, fiber.ID())
	}
	for _, grant := range record.Grants {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditRevoke, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
			Permission: grant.Permission, Scope: scopePointer(grant.Scope),
			Reason: "disable",
		})
	}
	// Unlike an installed record, the app-directory record keeps its grants:
	// disabling suspends them, and re-enabling the same digest resumes them
	// without a second prompt.
	record.Enabled = false
	record.Reason = ""
	saveErr := m.saveAppDirectoryRecord(ctx, record)
	if saveErr == nil {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditDisable, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
		})
	}
	return errors.Join(unloadErr, saveErr)
}

func (m *Manager) revokeAppDirectory(ctx context.Context, id string,
	permission domainplugin.Permission) error {
	record, ok, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if !record.Enabled {
		return fmt.Errorf("%w: %s", ErrNotEnabled, id)
	}
	if _, exists := record.Grant(permission); !exists {
		return fmt.Errorf("%w: %s", ErrPermissionNotGranted, permission)
	}
	now := m.now().UTC()
	if permission == domainplugin.PermissionHostsProcess {
		if fiber, live := m.appDirectoryFiber(id); live {
			m.releaseRemoteArtifacts(ctx, fiber.ID(), "revoke")
		}
	}
	m.authority.Revoke(SubjectForInstalled(domainplugin.SourceAppDirectory, id),
		permission)
	required := recordIsRequired(record, permission)
	record.RemoveGrant(permission)
	record.Reason = ""
	var unloadErr error
	if required {
		if fiber, live := m.appDirectoryFiber(id); live {
			unloadErr = m.container.Unload(ctx, fiber.ID())
		}
		record.Enabled = false
		record.Reason = domainplugin.PermissionReason(
			domainplugin.ReasonPermissionRevoked, permission)
	}
	saveErr := m.saveAppDirectoryRecord(ctx, record)
	if saveErr == nil {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditRevoke, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
			Permission: permission, Reason: revokeReason(required),
		})
	}
	if permission == domainplugin.PermissionMCPTools {
		m.notifyMCPToolsChanged()
	}
	return errors.Join(unloadErr, saveErr)
}

func (m *Manager) requestOptionalAppDirectory(ctx context.Context, id string,
	permission domainplugin.Permission, scope domainplugin.Scope,
	allow, remember bool) error {
	record, ok, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if !record.Enabled {
		return fmt.Errorf("%w: %s", ErrNotEnabled, id)
	}
	request, declared := optionalRequest(record, permission)
	if !declared {
		return fmt.Errorf("%w: %s", ErrOptionalNotDeclared, permission)
	}
	kind, _ := domainplugin.ScopeKindFor(string(permission))
	if scope.IsZero() {
		scope = request.Scope
	}
	if !scope.IsZero() {
		scope.Kind = kind
		if err := scope.Validate(); err != nil {
			return &InvalidRequestError{Permission: permission, Problem: err.Error()}
		}
	}
	if scope.IsZero() && domainplugin.IsResourceScoped(string(permission)) {
		return &InvalidRequestError{
			Permission: permission,
			Problem:    "a first-use request requires a resource scope",
		}
	}
	subject := SubjectForInstalled(domainplugin.SourceAppDirectory, id)
	if err := m.authority.Check(subject, permission, scope); err == nil {
		return nil
	}
	now := m.now().UTC()
	if record.WasRemembered(permission, scope) {
		grant := domainplugin.PermissionGrant{
			Permission: permission, Scope: scope, Optional: true, GrantedAt: now,
			Persistence: domainplugin.GrantPersistencePersistent,
			Origin:      domainplugin.GrantOriginConsent, Instance: string(subject),
		}
		record.AddGrant(grant)
		if err := m.saveAppDirectoryRecord(ctx, record); err != nil {
			return err
		}
		m.authority.Grant(subject, grant)
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditGrant, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
			Permission: permission, Scope: scopePointer(scope),
			Reason: "optional remembered",
		})
		if permission == domainplugin.PermissionMCPTools {
			m.notifyMCPToolsChanged()
		}
		return nil
	}
	if !allow {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditDeny, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: record.Version,
			Permission: permission, Scope: scopePointer(scope),
			Reason: "optional first use",
		})
		return &OptionalDeniedError{Permission: permission}
	}
	grant := domainplugin.PermissionGrant{
		Permission: permission, Scope: scope, Optional: true, GrantedAt: now,
		Persistence: domainplugin.GrantPersistencePersistent,
		Origin:      domainplugin.GrantOriginConsent, Instance: string(subject),
	}
	record.AddGrant(grant)
	if remember {
		record.Remember(domainplugin.RememberedGrant{
			Permission: permission, Scope: scope, GrantedAt: now,
		})
	}
	if err := m.saveAppDirectoryRecord(ctx, record); err != nil {
		return err
	}
	m.authority.Grant(subject, grant)
	m.audit.Record(domainplugin.AuditEvent{
		Time: now, Event: domainplugin.AuditGrant, PluginID: id,
		Source: domainplugin.SourceAppDirectory, Version: record.Version,
		Permission: permission, Scope: scopePointer(scope),
		Reason: rememberReason(remember),
	})
	if permission == domainplugin.PermissionMCPTools {
		m.notifyMCPToolsChanged()
	}
	return nil
}

// RefreshAppDirectory rescans the install root and reconciles running
// packages. A changed, malformed, conflicting, or disappeared package unloads
// the instance immediately; the approved record keeps its enabled intent and
// the next summary shows the package as needing approval.
func (m *Manager) RefreshAppDirectory(ctx context.Context) error {
	if m == nil || m.appDirectory == nil {
		return nil
	}
	m.freshAppDirectoryEntries()
	entries, scanErr := m.appDirectoryEntries(ctx)
	records, err := m.appDirectoryStateRecords(ctx)
	if err != nil {
		return errors.Join(scanErr, err)
	}
	byID := make(map[string]AppDirectoryEntry, len(entries))
	counts := make(map[string]int, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
		counts[entry.ID]++
	}
	var errs []error
	for id, record := range records {
		if !record.Enabled {
			continue
		}
		entry, present := byID[id]
		changed := !present || counts[id] > 1 || entry.Problem != "" ||
			entry.Digest != record.PackageSHA256
		conflictWith := ""
		if present {
			if with, conflictErr := m.appDirectoryConflictWith(ctx, id); conflictErr != nil {
				errs = append(errs, conflictErr)
			} else {
				conflictWith = with
			}
		}
		if changed || conflictWith != "" {
			if fiber, live := m.appDirectoryFiber(id); live {
				m.releaseRemoteArtifacts(ctx, fiber.ID(), "refresh")
				m.authority.Reset(
					SubjectForInstalled(domainplugin.SourceAppDirectory, id))
				if unloadErr := m.container.Unload(ctx, fiber.ID()); unloadErr != nil {
					errs = append(errs, unloadErr)
				}
			}
			reason := domainplugin.ReasonPackageChanged
			switch {
			case !present:
				reason = domainplugin.ReasonPackageMissing
			case counts[id] > 1:
				reason = domainplugin.ReasonPackageConflict
			case entry.Problem != "":
				reason = domainplugin.ReasonPackageMalformed
			case conflictWith != "":
				reason = domainplugin.ReasonPackageConflict
			}
			m.audit.Record(domainplugin.AuditEvent{
				Time: m.now().UTC(), Event: domainplugin.AuditActivation,
				PluginID: id, Source: domainplugin.SourceAppDirectory,
				Version: record.Version, State: domainplugin.StatePending,
				Reason: reason,
			})
		}
	}
	return errors.Join(append([]error{scanErr}, errs...)...)
}

// RestoreAppDirectory activates every approved app-directory package whose
// current digest matches the recorded one and whose grants still satisfy the
// manifest. It must run after built-ins are registered and development
// directories are loaded so duplicate precedence is already known.
func (m *Manager) RestoreAppDirectory(ctx context.Context) error {
	if m == nil || m.appDirectory == nil {
		return nil
	}
	// Finish or roll back a publication interrupted by a crash before
	// discovery decides the package is missing.
	if err := m.reconcileAppDirectory(ctx); err != nil {
		return err
	}
	m.freshAppDirectoryEntries()
	entries, err := m.appDirectoryEntries(ctx)
	if err != nil {
		return err
	}
	states, err := m.appDirectoryStateRecords(ctx)
	if err != nil {
		return err
	}
	byID := make(map[string]AppDirectoryEntry, len(entries))
	counts := make(map[string]int, len(entries))
	for _, entry := range entries {
		byID[entry.ID] = entry
		counts[entry.ID]++
	}
	var errs []error
	for id, record := range states {
		if !record.Enabled {
			continue
		}
		entry, present := byID[id]
		if !present || counts[id] > 1 || entry.Problem != "" {
			continue
		}
		if entry.Digest != record.PackageSHA256 {
			m.audit.Record(domainplugin.AuditEvent{
				Time: m.now().UTC(), Event: domainplugin.AuditActivation,
				PluginID: id, Source: domainplugin.SourceAppDirectory,
				Version: entry.Manifest.Version, State: domainplugin.StatePending,
				Reason: domainplugin.ReasonPackageChanged,
			})
			continue
		}
		if with, err := m.appDirectoryConflictWith(ctx, id); err != nil {
			errs = append(errs, err)
			continue
		} else if with != "" {
			continue
		}
		if !grantsSatisfyManifest(record, entry.Manifest) {
			continue
		}
		if unavailable, _ := m.appDirectoryUnavailable(); unavailable {
			continue
		}
		if guardErr := m.appDirectoryActivationGuard(id); guardErr != nil {
			record.Reason = guardErr.Error()
			_ = m.saveAppDirectoryRecord(ctx, record)
			continue
		}
		record.NormalizeGrants(string(SubjectForInstalled(domainplugin.SourceAppDirectory, id)))
		m.authority.SetGrants(
			SubjectForInstalled(domainplugin.SourceAppDirectory, id), record.Grants)
		if _, loadErr := m.container.LoadAppDirectory(ctx, entry.Directory); loadErr != nil {
			reason, validation := configLoadReason(loadErr)
			record.Reason = reason
			_ = m.saveAppDirectoryRecord(ctx, record)
			if validation != nil {
				m.setDiagnostic(id, validation)
			}
			errs = append(errs, loadErr)
			continue
		}
		record.Reason = ""
		_ = m.saveAppDirectoryRecord(ctx, record)
		m.clearDiagnostic(id)
	}
	return errors.Join(errs...)
}

// uninstallAppDirectory removes a package from a writable install root. Purge
// calls the generic provider-profile purge before removing the plugin's
// private storage, so every namespace and profile reference is still readable
// while it is enumerated. Disable never purges.
func (m *Manager) uninstallAppDirectory(ctx context.Context, id string,
	purge bool) error {
	// Removal targets the package directory that is present now, not the one a
	// scan listed before an update.
	m.freshAppDirectoryEntries()
	entry, ok, err := m.appDirectoryEntry(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if !m.appDirectory.Writable() {
		return &ReadOnlyAppDirectoryError{ID: id, Path: entry.Directory}
	}
	if dependents, err := m.enabledDependents(ctx, id); err != nil {
		return err
	} else if len(dependents) > 0 {
		return &DependentsError{ID: id, Dependents: dependents}
	}
	var unloadErr error
	if fiber, live := m.appDirectoryFiber(id); live {
		m.releaseRemoteArtifacts(ctx, fiber.ID(), "uninstall")
		unloadErr = m.container.Unload(ctx, fiber.ID())
	}
	m.authority.Reset(SubjectForInstalled(domainplugin.SourceAppDirectory, id))
	if m.services != nil {
		_ = m.services.ClearWebviewStorage(id)
	}
	if purge {
		if m.pluginDataPurger != nil {
			if err := m.pluginDataPurger.PurgePluginData(ctx, id); err != nil {
				unloadErr = errors.Join(unloadErr,
					fmt.Errorf("plugin: purge provider data for %s: %w", id, err))
			}
		}
		if m.dataProfilePurger != nil {
			if _, err := m.dataProfilePurger.PurgeProviderProfiles(ctx, id); err != nil {
				unloadErr = errors.Join(unloadErr,
					fmt.Errorf("plugin: purge data profiles for %s: %w", id, err))
			}
		}
	}
	if err := m.appDirectory.RemovePackage(ctx, entry.Directory); err != nil {
		return errors.Join(unloadErr, err)
	}
	// The package is gone, so a staged replacement and the review binding that
	// pointed at it are dead. Release them instead of leaving a plan that locks
	// the id against a fresh install.
	if progress := m.appDirectoryUpdateStatus(id); progress != nil {
		if discardErr := m.DiscardAppDirectoryUpdate(ctx, UpdatePlan{
			ID: id, AppDirectory: &AppDirectoryUpdatePlan{
				ToDigest: progress.ToDigest,
				Staged:   AppDirectoryStagedPackage{Directory: progress.StagedDirectory},
			},
		}); discardErr != nil {
			unloadErr = errors.Join(unloadErr, discardErr)
		}
	}
	m.clearAppDirectoryReview(id)
	if purge && m.store != nil {
		if err := m.store.PurgeData(ctx, id); err != nil {
			unloadErr = errors.Join(unloadErr,
				fmt.Errorf("plugin: purge private storage for %s: %w", id, err))
		}
	}
	if m.appDirectoryState != nil {
		if err := m.appDirectoryState.DeleteAppDirectoryRecord(ctx, id); err != nil {
			unloadErr = errors.Join(unloadErr, err)
		}
	}
	if err := m.scheduler.Forget(ctx, id); err != nil {
		unloadErr = errors.Join(unloadErr,
			fmt.Errorf("plugin: forget scheduler jobs for %s: %w", id, err))
	}
	m.freshAppDirectoryEntries()
	now := m.now().UTC()
	m.audit.Record(domainplugin.AuditEvent{
		Time: now, Event: domainplugin.AuditUninstall, PluginID: id,
		Source: domainplugin.SourceAppDirectory, Version: entry.Manifest.Version,
	})
	if purge {
		m.audit.Record(domainplugin.AuditEvent{
			Time: now, Event: domainplugin.AuditPurge, PluginID: id,
			Source: domainplugin.SourceAppDirectory, Version: entry.Manifest.Version,
		})
	}
	return unloadErr
}

// purgeAppDirectoryData deletes user data for a discovered package without
// removing the package itself.
func (m *Manager) purgeAppDirectoryData(ctx context.Context, id string) error {
	if _, ok, err := m.appDirectoryRecord(ctx, id); err != nil {
		return err
	} else if !ok {
		if _, found, entryErr := m.appDirectoryEntry(ctx, id); entryErr != nil {
			return entryErr
		} else if !found {
			return fmt.Errorf("%w: %s", ErrNotInstalled, id)
		}
	}
	if m.store != nil {
		if err := m.store.PurgeData(ctx, id); err != nil {
			return err
		}
	}
	if m.pluginDataPurger != nil {
		if err := m.pluginDataPurger.PurgePluginData(ctx, id); err != nil {
			return fmt.Errorf("plugin: purge provider data for %s: %w", id, err)
		}
	}
	m.audit.Record(domainplugin.AuditEvent{
		Time: m.now().UTC(), Event: domainplugin.AuditPurge, PluginID: id,
		Source: domainplugin.SourceAppDirectory,
	})
	return nil
}

// appDirectoryManifest returns the current discovered manifest for settings.
func (m *Manager) appDirectoryManifest(ctx context.Context,
	id string) (domainplugin.Manifest, error) {
	entry, ok, err := m.appDirectoryEntry(ctx, id)
	if err != nil {
		return domainplugin.Manifest{}, err
	}
	if !ok {
		return domainplugin.Manifest{}, fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	if entry.Problem != "" {
		return domainplugin.Manifest{}, &AppDirectoryInvalidError{
			ID: id, Problem: entry.Problem,
		}
	}
	return entry.Manifest, nil
}

// appDirectorySettings returns one settings page for a discovered package.
func (m *Manager) appDirectorySettings(ctx context.Context,
	id string) (PluginSettingsView, error) {
	manifest, err := m.appDirectoryManifest(ctx, id)
	if err != nil {
		return PluginSettingsView{}, err
	}
	stored := map[string]any{}
	if m.configStore != nil {
		stored, err = m.configStore.Load(ctx, id)
		if err != nil {
			return PluginSettingsView{}, err
		}
	}
	values, validation := EffectiveSettings(manifest.Settings, stored)
	name := manifest.Name
	if name == "" {
		name = id
	}
	return settingsView(id, name, manifest.Settings, values, validation,
		m.localizerFor(ctx, id)), nil
}

// saveAppDirectorySettings persists configuration for a discovered package and
// retries activation when it is enabled.
func (m *Manager) saveAppDirectorySettings(ctx context.Context, id string,
	values map[string]any) error {
	manifest, err := m.appDirectoryManifest(ctx, id)
	if err != nil {
		return err
	}
	normalized, validation := domainplugin.NormalizeSettings(manifest.Settings, values)
	if validation != nil {
		return validation
	}
	if m.configStore == nil {
		return ErrConfigStoreNotConfigured
	}
	persisted := manifest.Settings.Persisted(normalized)
	if err := m.configStore.Save(ctx, id, persisted); err != nil {
		return err
	}
	effective, _ := EffectiveSettings(manifest.Settings, persisted)
	for _, field := range manifest.Settings.Fields {
		if !field.Volatile {
			continue
		}
		if value, ok := normalized[field.Key]; ok {
			effective[field.Key] = domainplugin.CloneSettingValue(value)
		}
	}
	if fiber, live := m.appDirectoryFiber(id); live {
		if session, ok := m.services.Session(fiber.ID()); ok {
			session.UpdateConfig(effective)
			m.container.UpdateSettings(fiber.ID(), effective)
			if _, err := m.services.SettingsChanged(fiber.Ref()); err != nil {
				return err
			}
			m.clearDiagnostic(id)
			return nil
		}
		if err := m.container.Unload(ctx, fiber.ID()); err != nil {
			return err
		}
	}
	record, approved, err := m.appDirectoryRecord(ctx, id)
	if err != nil {
		return err
	}
	if !approved || !record.Enabled {
		// No live subscription exists, but the generation still advances so a
		// later activation reads the new values as one change.
		if _, err := m.services.SettingsChanged(PluginRef{ID: record.ID, Name: record.Name,
			Version: record.Version, Source: domainplugin.SourceAppDirectory}); err != nil {
			return err
		}
		m.clearDiagnostic(id)
		return nil
	}
	entry, ok, err := m.appDirectoryEntry(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotInstalled, id)
	}
	record.NormalizeGrants(string(SubjectForInstalled(domainplugin.SourceAppDirectory, id)))
	m.authority.SetGrants(
		SubjectForInstalled(domainplugin.SourceAppDirectory, id), record.Grants)
	if _, err := m.container.LoadAppDirectory(ctx, entry.Directory); err != nil {
		reason, settingsErr := configLoadReason(err)
		record.Reason = reason
		if settingsErr != nil {
			m.setDiagnostic(id, settingsErr)
		}
		_ = m.saveAppDirectoryRecord(ctx, record)
		return err
	}
	record.Reason = ""
	if err := m.saveAppDirectoryRecord(ctx, record); err != nil {
		return err
	}
	if _, err := m.services.SettingsChanged(PluginRef{ID: record.ID, Name: record.Name,
		Version: record.Version, Source: domainplugin.SourceAppDirectory}); err != nil {
		return err
	}
	m.clearDiagnostic(id)
	return nil
}
