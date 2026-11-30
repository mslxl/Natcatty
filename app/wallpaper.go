package app

import (
	"log"
	"path/filepath"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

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
// lookups arrive with the override surface; until then every target reads,
// edits, and clears the global block, and a Host target is ignored.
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

	// pick and importMedia are the two effect seams Choose drives. They are
	// fields so a test can supply a fixed picker and a controlled import
	// without a native dialog or a live filesystem race.
	pick        func() (string, wallpaper.Problem)
	importMedia func(string) (appwallpaper.ImportResult, appwallpaper.Problem, error)

	global    domainpreferences.Wallpaper
	refs      map[string]int
	described map[string]wallpaperDescription
	imports   map[wallpaper.Target]wallpaperImport
	// importSeq orders imports per target. Clear or a newer Choose bumps it,
	// so a result that arrives late is ignored instead of undoing the edit.
	importSeq uint64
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
// lose the reason. seq identifies the import the state belongs to: a result
// carrying another sequence is stale and must not touch the setting.
type wallpaperImport struct {
	running bool
	problem wallpaper.Problem
	seq     uint64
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
	r.pick = r.pickPath
	r.importMedia = svc.Import
	r.global = prefs.Settings().Appearance.Wallpaper
	if r.global.File != "" {
		r.refs[r.global.File] = 1
	}
	return r
}

// startWallpaper is the desktop Wallpaper startup hook: it builds the media
// service and rendering manager, acquires the loaded global reference, and
// sweeps crash leftovers. loadErr is the preferences load result; when it is
// non-nil the loaded state is defaults, which name no file, so a sweep would
// delete the user's media. The hook then skips entirely and the caller returns
// the error. The phone composition root wires its own Wallpaper startup,
// including this sweep, with the phone slice (ticket 18).
func startWallpaper(loadErr error, userData string, prefs *apppreferences.Service,
	runOnMain func(func()), notify func()) (*wallpaperRuntime, *wallpaper.Manager) {
	if loadErr != nil {
		return nil, nil
	}
	svc := appwallpaper.NewService(filepath.Join(userData, "wallpapers"), appwallpaper.Limits{})
	runtime := newWallpaperRuntime(svc, prefs, runOnMain, notify)
	manager := wallpaper.NewManager(runtime, wallpaper.Options{Notify: notify})
	runtime.setManager(manager)
	runtime.sweep()
	return runtime, manager
}

// sweep deletes stored media that no loaded reference names and stale
// temporary files. The runtime passes every reference it holds, so a later
// Host override (ticket 17) is protected by the same map with no change here.
// A failed delete is logged and left for the next startup.
func (r *wallpaperRuntime) sweep() {
	r.mu.Lock()
	referenced := make(map[string]bool, len(r.refs))
	for name := range r.refs {
		referenced[name] = true
	}
	r.mu.Unlock()

	report := r.svc.Sweep(referenced)
	for _, err := range report.Errors {
		log.Printf("natcatty: wallpaper sweep: %v", err)
	}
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
		if err := r.svc.Remove(remove); err != nil {
			log.Printf("natcatty: wallpaper: remove %s: %v", remove, err)
		}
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
// its plain base. A stored file that disappears (or is restored on disk) is
// described once per epoch: the result stays until the media changes, so a
// failure is not retried on every frame.
func (r *wallpaperRuntime) Info(name string) (wallpaper.MediaInfo, bool) {
	if name == "" {
		return wallpaper.MediaInfo{}, false
	}
	info, problem := r.describe(name)
	return info, problem == appwallpaper.ProblemNone
}

// describe returns the epoch-cached header description of a stored file. A
// failure is logged once per name and epoch, when the description is read:
// the cached result replays without another log or file access.
func (r *wallpaperRuntime) describe(name string) (wallpaper.MediaInfo, appwallpaper.Problem) {
	r.mu.Lock()
	epoch := r.epoch
	if entry, ok := r.described[name]; ok && entry.epoch == epoch {
		r.mu.Unlock()
		return entry.info, entry.problem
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
	if problem != appwallpaper.ProblemNone {
		log.Printf("natcatty: wallpaper %s unavailable: %s", name, problem)
	}
	return converted, problem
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
	if block.File != "" {
		info, problem := r.describe(block.File)
		switch problem {
		case appwallpaper.ProblemNone:
		case appwallpaper.ProblemMissing:
			view.State = wallpaper.StateMissing
			return view
		default:
			view.State = wallpaper.StateFailed
			view.Problem = wallpaper.Problem(problem)
			return view
		}
		if info.Kind == wallpaper.MediaStill {
			view.Preview = r.preview(block.File)
			view.PreviewTile = func(deviceW, deviceH int, scale float32) *ui.Bitmap {
				return r.previewTile(block.File, deviceW, deviceH, scale, block.FlipH, block.FlipV)
			}
		}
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

// Set applies one display edit to the target's block and saves it. The edit
// is draw-time: the media is unchanged, so no decode, upload, or tile build
// happens; only a flip with Tile rebuilds the pattern, by design. A save
// failure is reported inline and leaves the previous block in effect.
func (r *wallpaperRuntime) Set(target wallpaper.Target, edit func(*domainpreferences.Wallpaper)) {
	if target.Host != "" || edit == nil {
		return
	}
	err := r.prefs.Update(func(settings *domainpreferences.Settings) {
		edit(&settings.Appearance.Wallpaper)
	})
	r.mu.Lock()
	switch state := r.imports[target]; {
	case err != nil:
		state.problem = wallpaper.ProblemSave
		r.imports[target] = state
	case !state.running:
		// A past import or save problem clears on a successful edit, while an
		// import in flight keeps its state and its sequence.
		delete(r.imports, target)
	}
	r.mu.Unlock()
	r.notifyInvalidate()
}

// preview returns the decoded still for the controls' thumbnail, or nil while
// it loads. View runs on the UI thread, where the bitmap adoption happens.
func (r *wallpaperRuntime) preview(name string) *ui.Bitmap {
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	if manager == nil {
		return nil
	}
	return manager.Preview(name)
}

// previewTile composes the thumbnail's tile synchronously, cached by device
// size, scale, file, and flips.
func (r *wallpaperRuntime) previewTile(name string, deviceW, deviceH int,
	scale float32, flipH, flipV bool) *ui.Bitmap {
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	if manager == nil {
		return nil
	}
	return manager.PreviewTile(name, deviceW, deviceH, scale, flipH, flipV)
}

// Choose opens the native picker and imports the chosen file on a goroutine.
// The previous Wallpaper stays in effect until the import succeeds; a
// cancelled or failed pick leaves it unchanged. Choose, ClearImage, and the
// result apply run on the UI thread, so a clear or a newer choose that lands
// while the import runs is ordered before the stale result is rejected.
func (r *wallpaperRuntime) Choose(target wallpaper.Target) {
	if target.Host != "" {
		return
	}
	seq := r.beginImport(target)
	r.notifyInvalidate()

	path, problem := r.pick()
	if path == "" {
		if r.setImport(target, seq, wallpaperImport{problem: problem, seq: seq}) {
			r.notifyInvalidate()
		}
		return
	}

	go func() {
		result, importProblem, err := r.importMedia(path)
		if err != nil && importProblem == appwallpaper.ProblemNone {
			importProblem = appwallpaper.ProblemRead
		}
		r.onMain(func() {
			r.applyImport(target, seq, result, importProblem)
		})
	}()
}

// beginImport marks the target importing under a fresh sequence. A later
// Clear or Choose advances the sequence, which makes this import's result
// stale.
func (r *wallpaperRuntime) beginImport(target wallpaper.Target) uint64 {
	return r.storeImport(target, wallpaperImport{running: true})
}

// storeImport replaces the target's state under a fresh sequence and returns
// that sequence.
func (r *wallpaperRuntime) storeImport(target wallpaper.Target, state wallpaperImport) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.importSeq++
	state.seq = r.importSeq
	r.imports[target] = state
	return state.seq
}

// ClearImage removes the media from the target and saves the effect. The
// display settings stay. An in-flight import for the target is cancelled
// first, so its late result cannot restore the file this clear removes. The
// old file is released by the preferences change hook once the save succeeds.
func (r *wallpaperRuntime) ClearImage(target wallpaper.Target) {
	if target.Host != "" {
		return
	}
	r.cancelImport(target)
	err := r.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.Appearance.Wallpaper.File = ""
	})
	if err != nil {
		r.storeImport(target, wallpaperImport{problem: wallpaper.ProblemSave})
	}
	r.notifyInvalidate()
}

// cancelImport invalidates the target's in-flight import and clears its state.
func (r *wallpaperRuntime) cancelImport(target wallpaper.Target) {
	r.storeImport(target, wallpaperImport{})
}

// pickPath opens the still-image picker and returns the chosen path. A
// cancelled pick returns an empty path and ProblemNone; a dialog failure
// reports Read.
func (r *wallpaperRuntime) pickPath() (string, wallpaper.Problem) {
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

// applyImport lands a finished import on the UI thread. A result for a
// superseded import (the user cleared or chose again meanwhile) is ignored, so
// a finishing import never undoes a later edit; any file it stored is left for
// the startup sweep. Success saves the new file name through the preferences
// service; a save failure discards the just-imported file when nothing else
// references it and keeps the old setting.
func (r *wallpaperRuntime) applyImport(target wallpaper.Target, seq uint64,
	result appwallpaper.ImportResult, problem appwallpaper.Problem) {
	if !r.importCurrent(target, seq) {
		return
	}
	if problem != appwallpaper.ProblemNone {
		r.setImport(target, seq, wallpaperImport{problem: wallpaper.Problem(problem), seq: seq})
		r.notifyInvalidate()
		return
	}
	err := r.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.Appearance.Wallpaper.File = result.Name
	})
	if err != nil {
		if r.importCurrent(target, seq) {
			r.discardImport(result.Name)
			r.setImport(target, seq, wallpaperImport{problem: wallpaper.ProblemSave, seq: seq})
			r.notifyInvalidate()
		}
		return
	}
	// The change hook ran SyncGlobal with the epoch in effect before this
	// import. Bump once more and seed the header result, so a name that had
	// been missing or failed is described and loaded again.
	r.acceptImport(result)
	r.setImport(target, seq, wallpaperImport{seq: seq})
	r.notifyInvalidate()
}

// importCurrent reports whether the target's state still belongs to seq's
// import.
func (r *wallpaperRuntime) importCurrent(target wallpaper.Target, seq uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.imports[target]
	return current.seq == seq && current.running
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
		if err := r.svc.Remove(name); err != nil {
			log.Printf("natcatty: wallpaper: remove %s: %v", name, err)
		}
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

// setImport stores state only if the target's import is still seq's. It
// reports whether the state was stored, so a late result cannot overwrite a
// newer one.
func (r *wallpaperRuntime) setImport(target wallpaper.Target, seq uint64, state wallpaperImport) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.imports[target].seq != seq {
		return false
	}
	r.imports[target] = state
	return true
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

// acquireLocked adds one reference. The global block holds one; each Host
// override (ticket 17) will hold its own, so the same stored file can reach a
// count above one without any change here.
func (r *wallpaperRuntime) acquireLocked(name string) {
	if name != "" {
		r.refs[name]++
	}
}

// releaseLocked drops one reference and returns the name to delete when the
// last one is gone.
func (r *wallpaperRuntime) releaseLocked(name string) string {
	if name == "" {
		return ""
	}
	switch count := r.refs[name]; {
	case count > 1:
		r.refs[name] = count - 1
		return ""
	case count == 1:
		delete(r.refs, name)
		return name
	default:
		// A name with no reference is not ours to delete.
		return ""
	}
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
