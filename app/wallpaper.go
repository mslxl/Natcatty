package app

import (
	"sync"

	"github.com/egoist/mygo"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appwallpaper "github.com/mslxl/natcatty/application/wallpaper"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// wallpaperRuntime is the composition root's Wallpaper state: it owns the
// stored media reference counts, serves the rendering core's Source, and
// implements the controls' Controller. It is the only place that opens the
// native picker or writes the Wallpaper preference.
//
// The global block is wired in this slice. An override map and its Host
// lookups arrive with the override surface; until then every target reads and
// edits the global block.
type wallpaperRuntime struct {
	mu        sync.Mutex
	svc       *appwallpaper.Service
	prefs     *apppreferences.Service
	notify    func()
	runOnMain func(func())

	// manager is attached once, after construction and before any window
	// builds. View reads it through managerProblem so tests can construct a
	// runtime without one.
	manager *wallpaper.Manager

	global    domainpreferences.Wallpaper
	refs      map[string]int
	described map[string]wallpaperDescription
	imports   map[wallpaper.Target]wallpaperImport
	epoch     uint64
}

// wallpaperDescription is the UI-shaped header description cached per stored
// name. It is valid for one media epoch: a file that was missing is retried
// after an epoch change.
type wallpaperDescription struct {
	epoch   uint64
	info    wallpaper.MediaInfo
	problem appwallpaper.Problem
}

// wallpaperImport is one target's in-flight or failed import. A failed import
// is remembered until the next Choose or Clear, so closing Settings does not
// lose the reason.
type wallpaperImport struct {
	running bool
	problem wallpaper.Problem
}

// newWallpaperRuntime builds the runtime from the loaded preferences and
// acquires the global media reference.
func newWallpaperRuntime(svc *appwallpaper.Service, prefs *apppreferences.Service,
	runOnMain func(func()), notify func()) *wallpaperRuntime {
	r := &wallpaperRuntime{
		svc:       svc,
		prefs:     prefs,
		runOnMain: runOnMain,
		notify:    notify,
		refs:      make(map[string]int),
		described: make(map[string]wallpaperDescription),
		imports:   make(map[wallpaper.Target]wallpaperImport),
	}
	r.global = prefs.Settings().Appearance.Wallpaper
	if r.global.File != "" {
		r.refs[r.global.File] = 1
	}
	return r
}

// setManager attaches the rendering manager. It runs once during composition,
// before the first window exists.
func (r *wallpaperRuntime) setManager(manager *wallpaper.Manager) {
	r.mu.Lock()
	r.manager = manager
	r.mu.Unlock()
}

// SyncGlobal applies a preferences change. A new file name acquires its
// reference before the old one is released, so a deduped replacement never
// deletes the file another window is about to draw. A name change also bumps
// the media epoch, which makes a previously failed load retry.
func (r *wallpaperRuntime) SyncGlobal(block domainpreferences.Wallpaper) {
	r.mu.Lock()
	old := r.global.File
	r.global = block
	changed := old != block.File
	remove := ""
	if changed {
		r.acquireLocked(block.File)
		remove = r.releaseLocked(old)
		r.epoch++
		r.described = make(map[string]wallpaperDescription)
	}
	r.mu.Unlock()
	if remove != "" {
		_ = r.svc.Remove(remove)
	}
}

// Global returns the current app-wide block.
func (r *wallpaperRuntime) Global() domainpreferences.Wallpaper {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.global
}

// Epoch returns the media epoch the rendering core caches read against.
func (r *wallpaperRuntime) Epoch() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.epoch
}

// Path returns a stored file's path, or "" for a non-canonical name.
func (r *wallpaperRuntime) Path(name string) string { return r.svc.Path(name) }

// Info describes a stored file, caching the header result for the media
// epoch. A missing or failed description reports false, so the window renders
// its plain base.
func (r *wallpaperRuntime) Info(name string) (wallpaper.MediaInfo, bool) {
	if name == "" {
		return wallpaper.MediaInfo{}, false
	}
	r.mu.Lock()
	epoch := r.epoch
	if entry, ok := r.described[name]; ok && entry.epoch == epoch {
		r.mu.Unlock()
		return entry.info, entry.problem == appwallpaper.ProblemNone
	}
	r.mu.Unlock()

	info, problem, err := r.svc.Describe(name)
	if err != nil && problem == appwallpaper.ProblemNone {
		problem = appwallpaper.ProblemRead
	}
	converted := toUIMediaInfo(info)
	r.mu.Lock()
	if r.epoch == epoch {
		r.described[name] = wallpaperDescription{epoch: epoch, info: converted, problem: problem}
	}
	r.mu.Unlock()
	return converted, problem == appwallpaper.ProblemNone
}

// View reports the effective block and its inline import/load state. Import
// in flight wins over a missing file, which wins over a failed import or
// load, which wins over OK.
func (r *wallpaperRuntime) View(target wallpaper.Target) wallpaper.ViewModel {
	block := r.Global()
	view := wallpaper.ViewModel{Block: block, State: wallpaper.StateOK}

	r.mu.Lock()
	importing := r.imports[target]
	r.mu.Unlock()
	if importing.running {
		view.State = wallpaper.StateImporting
		return view
	}
	if block.File != "" && !r.svc.Exists(block.File) {
		view.State = wallpaper.StateMissing
		return view
	}
	if importing.problem != wallpaper.ProblemNone {
		view.State = wallpaper.StateFailed
		view.Problem = importing.problem
		return view
	}
	if problem := r.managerProblem(block.File); problem != wallpaper.ProblemNone {
		view.State = wallpaper.StateFailed
		view.Problem = problem
	}
	return view
}

// Choose opens the native picker and imports the chosen file on a goroutine.
// The previous Wallpaper stays in effect until the import succeeds; a
// cancelled or failed pick leaves it unchanged.
func (r *wallpaperRuntime) Choose(target wallpaper.Target) {
	if target.Host != "" {
		return
	}
	r.setImport(target, wallpaperImport{running: true})
	r.notifyInvalidate()

	path, problem := r.pick()
	if path == "" {
		r.setImport(target, wallpaperImport{problem: problem})
		r.notifyInvalidate()
		return
	}

	go func() {
		result, importProblem, err := r.svc.Import(path)
		if err != nil && importProblem == appwallpaper.ProblemNone {
			importProblem = appwallpaper.ProblemRead
		}
		r.onMain(func() {
			r.applyImport(target, result, importProblem)
		})
	}()
}

// ClearImage removes the media from the target and saves the effect. The
// display settings stay. The old file is released by the preferences change
// hook once the save succeeds.
func (r *wallpaperRuntime) ClearImage(target wallpaper.Target) {
	if target.Host != "" {
		return
	}
	r.setImport(target, wallpaperImport{})
	err := r.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.Appearance.Wallpaper.File = ""
	})
	if err != nil {
		r.setImport(target, wallpaperImport{problem: wallpaper.ProblemSave})
	}
	r.notifyInvalidate()
}

// pick opens the still-image picker and returns the chosen path. A cancelled
// pick returns an empty path and ProblemNone; a dialog failure reports Read.
func (r *wallpaperRuntime) pick() (string, wallpaper.Problem) {
	m := locales.In("en")
	if tag := mygo.App.Locale(); tag != "" {
		m = locales.In(tag)
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: m.SettingsWallpaperChoose(),
		Filters: []mygo.FileFilter{
			{Name: m.SettingsWallpaperTitle(), Extensions: []string{"png", "jpg", "jpeg", "webp"}},
			{Name: m.VaultImportFileFilterAll(), Extensions: []string{"*"}},
		},
	})
	if err != nil {
		return "", wallpaper.ProblemRead
	}
	if len(paths) == 0 {
		return "", wallpaper.ProblemNone
	}
	return paths[0], wallpaper.ProblemNone
}

// applyImport lands a finished import on the UI thread. Success saves the new
// file name through the preferences service; a save failure discards the
// just-imported file when nothing else references it.
func (r *wallpaperRuntime) applyImport(target wallpaper.Target, result appwallpaper.ImportResult,
	problem appwallpaper.Problem) {
	if problem != appwallpaper.ProblemNone {
		r.setImport(target, wallpaperImport{problem: wallpaper.Problem(problem)})
		r.notifyInvalidate()
		return
	}
	err := r.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.Appearance.Wallpaper.File = result.Name
	})
	if err != nil {
		r.discardImport(result.Name)
		r.setImport(target, wallpaperImport{problem: wallpaper.ProblemSave})
		r.notifyInvalidate()
		return
	}
	// The change hook ran SyncGlobal with the epoch in effect before this
	// import. Bump once more and seed the header result, so a name that had
	// been missing or failed is described and loaded again.
	r.acceptImport(result)
	r.setImport(target, wallpaperImport{})
	r.notifyInvalidate()
}

// acceptImport caches the imported header result and makes the rendering core
// retry the name under the new epoch.
func (r *wallpaperRuntime) acceptImport(result appwallpaper.ImportResult) {
	r.mu.Lock()
	r.epoch++
	r.described[result.Name] = wallpaperDescription{
		epoch:   r.epoch,
		info:    toUIMediaInfo(result.Info),
		problem: appwallpaper.ProblemNone,
	}
	r.mu.Unlock()
}

// discardImport removes an imported file that was not referenced anywhere.
// Identical content another block already references stays.
func (r *wallpaperRuntime) discardImport(name string) {
	r.mu.Lock()
	unreferenced := name != "" && r.refs[name] == 0
	if unreferenced {
		delete(r.described, name)
	}
	r.mu.Unlock()
	if unreferenced {
		_ = r.svc.Remove(name)
	}
}

// managerProblem reads the rendering core's failure record for a stored name.
func (r *wallpaperRuntime) managerProblem(name string) wallpaper.Problem {
	if name == "" {
		return wallpaper.ProblemNone
	}
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	if manager == nil {
		return wallpaper.ProblemNone
	}
	return manager.Problem(name)
}

func (r *wallpaperRuntime) setImport(target wallpaper.Target, state wallpaperImport) {
	r.mu.Lock()
	r.imports[target] = state
	r.mu.Unlock()
}

func (r *wallpaperRuntime) notifyInvalidate() {
	if r.notify != nil {
		r.notify()
	}
}

func (r *wallpaperRuntime) onMain(fn func()) {
	if r.runOnMain != nil {
		r.runOnMain(fn)
		return
	}
	fn()
}

func (r *wallpaperRuntime) acquireLocked(name string) {
	if name != "" {
		r.refs[name]++
	}
}

// releaseLocked drops one reference and returns the name to delete when none
// remain.
func (r *wallpaperRuntime) releaseLocked(name string) string {
	if name == "" {
		return ""
	}
	if r.refs[name] > 1 {
		r.refs[name]--
		return ""
	}
	delete(r.refs, name)
	return name
}

// toUIMediaInfo converts the application service's description to the UI
// package's copy at the package boundary.
func toUIMediaInfo(info appwallpaper.MediaInfo) wallpaper.MediaInfo {
	return wallpaper.MediaInfo{
		Kind:     toUIMediaKind(info.Kind),
		Width:    info.Width,
		Height:   info.Height,
		Frames:   info.Frames,
		Duration: info.Duration,
		FPS:      info.FPS,
		Pixels:   info.Pixels,
	}
}

func toUIMediaKind(kind appwallpaper.MediaKind) wallpaper.MediaKind {
	switch kind {
	case appwallpaper.MediaAnimated:
		return wallpaper.MediaAnimated
	case appwallpaper.MediaVideo:
		return wallpaper.MediaVideo
	default:
		return wallpaper.MediaStill
	}
}
