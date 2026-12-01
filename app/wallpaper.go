package app

import (
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appwallpaper "github.com/mslxl/natcatty/application/wallpaper"
	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// wallpaperRuntime is the composition root's Wallpaper state: it owns the
// stored media reference counts, the memory-only per-Host overrides, serves
// the rendering core's Source, and implements the controls' Controller. It is
// the only place that opens the native picker or writes the Wallpaper
// preference.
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

	global domainpreferences.Wallpaper
	// overrides holds each Host's full Wallpaper snapshot. It is memory-only:
	// nothing here is written to preferences or travels in Portable.
	overrides map[model.HostID]domainpreferences.Wallpaper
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
		overrides: make(map[model.HostID]domainpreferences.Wallpaper),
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

// desktopPreferenceHook composes the desktop's live response to a preferences
// change. The desktop installs its full preferences hook with
// SetChangeHook, which replaces whatever the service was built with, so the
// Wallpaper block must be published here: the rendering runtime serves every
// open window from its own snapshot, and a change it never sees leaves those
// windows drawing the old media until the next launch.
func desktopPreferenceHook(runtime *wallpaperRuntime,
	next func(domainpreferences.Settings)) func(domainpreferences.Settings) {
	return func(current domainpreferences.Settings) {
		if runtime != nil {
			runtime.SyncGlobal(current.Appearance.Wallpaper)
		}
		if next != nil {
			next(current)
		}
	}
}

// startWallpaper is the desktop Wallpaper startup hook: it builds the media
// service and rendering manager, acquires the loaded global reference, and
// sweeps crash leftovers. loadErr is the preferences load result; when it is
// non-nil the loaded state is defaults, which name no file, so a sweep would
// delete the user's media. The hook then skips entirely and the caller returns
// the error. The phone composition root calls startWallpaperWithLimits with
// the phone slice (ticket 18).
func startWallpaper(loadErr error, userData string, prefs *apppreferences.Service,
	runOnMain func(func()), notify func()) (*wallpaperRuntime, *wallpaper.Manager) {
	return startWallpaperWithLimits(loadErr, userData, prefs, appwallpaper.Limits{},
		runOnMain, notify)
}

// startWallpaperWithLimits is startWallpaper for a platform whose import caps
// differ. Desktop passes the zero Limits; phones pass Limits{Phone: true}.
func startWallpaperWithLimits(loadErr error, userData string, prefs *apppreferences.Service,
	limits appwallpaper.Limits, runOnMain func(func()), notify func()) (*wallpaperRuntime, *wallpaper.Manager) {
	if loadErr != nil {
		return nil, nil
	}
	svc := appwallpaper.NewService(filepath.Join(userData, "wallpapers"), limits)
	runtime := newWallpaperRuntime(svc, prefs, runOnMain, notify)
	manager := wallpaper.NewManager(runtime, wallpaper.Options{
		Notify:   notify,
		LowPower: wallpaperLowPower,
	})
	runtime.setManager(manager)
	runtime.sweep()
	return runtime, manager
}

// sweep deletes stored media that no loaded reference names and stale
// temporary files. The runtime passes every reference it holds, so a Host
// override is protected by the same map. A failed delete is logged and left
// for the next startup.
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
		r.noteMediaChangeLocked()
	}
	r.mu.Unlock()
	r.removeStored(remove)
}

// Global returns the current app-wide block.
func (r *wallpaperRuntime) Global() domainpreferences.Wallpaper {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.global
}

// Effective returns the block a window showing host draws: the Host's override
// when it has one, else the app-wide block.
func (r *wallpaperRuntime) Effective(host model.HostID) domainpreferences.Wallpaper {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.effectiveLocked(host)
}

// effectiveLocked is Effective under the runtime lock. A Host has either its
// own full snapshot or the global block; the two are never merged.
func (r *wallpaperRuntime) effectiveLocked(host model.HostID) domainpreferences.Wallpaper {
	if host != "" {
		if block, ok := r.overrides[host]; ok {
			return block
		}
	}
	return r.global
}

// HasOverride reports whether the Host has its own Wallpaper snapshot.
func (r *wallpaperRuntime) HasOverride(host model.HostID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.overrides[host]
	return ok
}

// Epoch returns the media epoch the rendering core caches read against.
func (r *wallpaperRuntime) Epoch() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.epoch
}

// Path returns a stored file's path, or "" for a non-canonical name.
func (r *wallpaperRuntime) Path(name string) string { return r.svc.Path(name) }

// VideoAllowed reports whether this build renders video Wallpapers. The
// rendering manager asks before opening a player, so a phone never does.
func (r *wallpaperRuntime) VideoAllowed() bool { return r.svc.VideoAllowed() }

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
	block := r.Effective(target.Host)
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
		view.Kind = info.Kind
		switch info.Kind {
		case wallpaper.MediaStill:
			view.Preview = r.preview(block.File)
			view.PreviewTile = func(deviceW, deviceH int, scale float32) *ui.Bitmap {
				return r.previewTile(block.File, deviceW, deviceH, scale, block.FlipH, block.FlipV)
			}
		case wallpaper.MediaAnimated:
			// The thumbnail shows the animation's first frame; the manager
			// adopts it as the poster once the shared frames decode.
			view.Preview = r.preview(block.File)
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

// Set applies one display edit to the target's block. The global block is
// saved to preferences; a Host override is a memory-only snapshot, created
// from the currently effective block on the first edit. The edit is draw-time:
// the media is unchanged, so no decode, upload, or tile build happens; only a
// flip with Tile rebuilds the pattern, by design. A global save failure is
// reported inline and leaves the previous block in effect.
func (r *wallpaperRuntime) Set(target wallpaper.Target, edit func(*domainpreferences.Wallpaper)) {
	if edit == nil {
		return
	}
	if target.Host != "" {
		r.setOverride(target, edit)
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

// setOverride applies a display edit to a Host snapshot. The first edit
// copies the effective block, so later global changes never reach it; when no
// override exists yet, its file is referenced now because the snapshot owns a
// reference of its own.
func (r *wallpaperRuntime) setOverride(target wallpaper.Target, edit func(*domainpreferences.Wallpaper)) {
	r.mu.Lock()
	_, existed := r.overrides[target.Host]
	block := r.effectiveLocked(target.Host)
	beforeFile := block.File
	edit(&block)
	remove := ""
	if block.File != beforeFile {
		r.acquireLocked(block.File)
		if existed {
			remove = r.releaseLocked(beforeFile)
		}
		r.noteMediaChangeLocked()
	} else if !existed {
		r.acquireLocked(block.File)
	}
	r.overrides[target.Host] = block
	if state := r.imports[target]; !state.running {
		delete(r.imports, target)
	}
	r.mu.Unlock()
	r.removeStored(remove)
	r.notifyInvalidate()
}

// noteMediaChangeLocked starts a new media epoch, so a file that previously
// failed to load is described and decoded again. The caller holds the lock.
func (r *wallpaperRuntime) noteMediaChangeLocked() {
	r.epoch++
	r.described = make(map[string]wallpaperDescription)
}

// removeStored deletes a stored file whose last reference was released. A
// failed delete is logged and left for the next startup sweep.
func (r *wallpaperRuntime) removeStored(name string) {
	if name == "" {
		return
	}
	if err := r.svc.Remove(name); err != nil {
		log.Printf("natcatty: wallpaper: remove %s: %v", name, err)
	}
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

// ClearImage removes the media from the target. The display settings stay. An
// in-flight import for the target is cancelled first, so its late result
// cannot restore the file this clear removes. A global clear is saved to
// preferences and its old file is released by the preferences change hook; a
// Host clear snapshots the effective block without its file and releases the
// override's own reference.
func (r *wallpaperRuntime) ClearImage(target wallpaper.Target) {
	r.cancelImport(target)
	if target.Host != "" {
		r.clearOverride(target.Host)
		return
	}
	err := r.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.Appearance.Wallpaper.File = ""
	})
	if err != nil {
		r.storeImport(target, wallpaperImport{problem: wallpaper.ProblemSave})
	}
	r.notifyInvalidate()
}

// clearOverride stores host's snapshot with no media, creating it from the
// effective block on the first edit. Only a snapshot that already existed owns
// a reference to release.
func (r *wallpaperRuntime) clearOverride(host model.HostID) {
	r.mu.Lock()
	previous, existed := r.overrides[host]
	block := r.effectiveLocked(host)
	beforeFile := block.File
	block.File = ""
	r.overrides[host] = block
	remove := ""
	if existed {
		remove = r.releaseLocked(previous.File)
	}
	if beforeFile != "" {
		r.noteMediaChangeLocked()
	}
	r.mu.Unlock()
	r.removeStored(remove)
	r.notifyInvalidate()
}

// UseGlobalDefault deletes a Host's override, so every window showing that
// Host draws the app-wide block again, and releases the snapshot's media
// reference. An in-flight import is cancelled first: its late result must not
// recreate the override the user just removed.
func (r *wallpaperRuntime) UseGlobalDefault(target wallpaper.Target) {
	if target.Host == "" {
		return
	}
	r.cancelImport(target)
	r.mu.Lock()
	previous, existed := r.overrides[target.Host]
	if existed {
		delete(r.overrides, target.Host)
		remove := r.releaseLocked(previous.File)
		r.noteMediaChangeLocked()
		r.mu.Unlock()
		r.removeStored(remove)
		r.notifyInvalidate()
		return
	}
	r.mu.Unlock()
}

// RemoveHost drops a deleted Host's override and releases its media. It is
// called by every Vault deletion path that can reach the runtime; when a path
// cannot, the override never existed on disk, so the next startup sweep sees
// the file as unreferenced.
func (r *wallpaperRuntime) RemoveHost(host model.HostID) {
	if host == "" {
		return
	}
	target := wallpaper.Target{Host: host}
	r.mu.Lock()
	previous, existed := r.overrides[host]
	delete(r.overrides, host)
	// A late import result checks this state's sequence and is rejected.
	delete(r.imports, target)
	remove := ""
	if existed {
		remove = r.releaseLocked(previous.File)
		r.noteMediaChangeLocked()
	}
	r.mu.Unlock()
	if !existed {
		return
	}
	r.removeStored(remove)
	r.notifyInvalidate()
}

// cancelImport invalidates the target's in-flight import and clears its state.
func (r *wallpaperRuntime) cancelImport(target wallpaper.Target) {
	r.storeImport(target, wallpaperImport{})
}

// wallpaperImageExtensions names the image formats the picker offers: stills
// and the animated GIF, APNG, and WebP. Phones forward extensions only (MIME
// types are dropped), so the list is concrete; video is absent from the phone
// picker because phones never play it.
var wallpaperImageExtensions = []string{"png", "jpg", "jpeg", "webp", "gif", "apng"}

// wallpaperVideoExtensions is the desktop picker's video filter. Phones never
// offer it.
var wallpaperVideoExtensions = []string{"mp4", "mov"}

// wallpaperStagingPrefix names the durable copy of a phone picker's temporary
// file. It carries the media service's ".tmp-" prefix, so the startup sweep
// deletes a leftover after a crash.
const wallpaperStagingPrefix = ".tmp-pick-"

// pickPath opens the desktop image picker and returns the chosen path. A
// cancelled pick returns an empty path and ProblemNone; a dialog failure
// reports Read.
func (r *wallpaperRuntime) pickPath() (string, wallpaper.Problem) {
	return r.openImagePicker(true)
}

// pickPhonePath is the phone pick seam. Its picker offers image types only,
// because phones forward extensions and drop MIME types and video is not
// offered there. The system picker hands the app a copy in its temporary
// directory, which may be reclaimed once the picker returns, so the chosen
// file is copied into the media directory before this returns. The
// asynchronous import then reads that durable copy.
func (r *wallpaperRuntime) pickPhonePath() (string, wallpaper.Problem) {
	path, problem := r.openImagePicker(false)
	if path == "" {
		return "", problem
	}
	return r.stagePhonePick(path)
}

// openImagePicker opens the image picker. allFiles means the desktop: its
// filter also offers MP4 and MOV, and its All-files filter lets any file be
// chosen and rejected with its reason. The phone leaves both out, so video is
// never offered there.
func (r *wallpaperRuntime) openImagePicker(allFiles bool) (string, wallpaper.Problem) {
	m := locales.In("en")
	if tag := mygo.App.Locale(); tag != "" {
		m = locales.In(tag)
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		// Attach the picker to the window that asked for it (a sheet on
		// macOS), so it cannot open behind the Settings window.
		Parent:  mygo.FocusedWindow(),
		Title:   m.SettingsWallpaperChoose(),
		Filters: wallpaperPickerFilters(m, allFiles),
	})
	if err != nil {
		return "", wallpaper.ProblemRead
	}
	if len(paths) == 0 {
		return "", wallpaper.ProblemNone
	}
	return paths[0], wallpaper.ProblemNone
}

// wallpaperPickerFilters are the filters the image picker offers. The named
// filter lists concrete extensions, so a picker that drops MIME types still
// offers the image formats; the optional All-files filter is the desktop's.
func wallpaperPickerFilters(m locales.Messages, allFiles bool) []mygo.FileFilter {
	extensions := wallpaperImageExtensions
	if allFiles {
		extensions = append(append([]string{}, wallpaperImageExtensions...), wallpaperVideoExtensions...)
	}
	filters := []mygo.FileFilter{
		{Name: m.SettingsWallpaperTitle(), Extensions: extensions},
	}
	if allFiles {
		filters = append(filters, mygo.FileFilter{
			Name: m.VaultImportFileFilterAll(), Extensions: []string{"*"},
		})
	}
	return filters
}

// stagePhonePick copies one picked file into a durable staging file. The file
// size cap is applied before the copy; Import still applies the header and
// pixel caps to the staged bytes.
func (r *wallpaperRuntime) stagePhonePick(path string) (string, wallpaper.Problem) {
	info, err := os.Stat(path)
	if err != nil {
		log.Printf("natcatty: wallpaper: stat picked file: %v", err)
		return "", wallpaper.ProblemRead
	}
	if info.Size() > appwallpaper.MaxStaticFileBytes {
		return "", wallpaper.ProblemTooLarge
	}
	staged, err := stageWallpaperSource(r.svc.Dir(), path)
	if err != nil {
		log.Printf("natcatty: wallpaper: stage picked file: %v", err)
		return "", wallpaper.ProblemRead
	}
	return staged, wallpaper.ProblemNone
}

// importStagedPhone imports the durable copy pickPhonePath made and removes
// the copy afterwards, whichever way the import ended. Import stores its own
// content-addressed file before returning, so removing the copy never removes
// the Wallpaper.
func (r *wallpaperRuntime) importStagedPhone(path string) (appwallpaper.ImportResult, appwallpaper.Problem, error) {
	result, problem, err := r.svc.Import(path)
	if path != "" {
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			log.Printf("natcatty: wallpaper: remove staged pick %s: %v", path, removeErr)
		}
	}
	return result, problem, err
}

// stageWallpaperSource copies src into a synced temporary file in dir. The
// caller owns the file and removes it after the import. The copy is bounded
// by the file-size cap, so a source that grows between the stat and the copy
// is still rejected by Import instead of filling the disk.
func stageWallpaperSource(dir, src string) (string, error) {
	source, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer source.Close()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(dir, wallpaperStagingPrefix+"*")
	if err != nil {
		return "", err
	}
	path := temp.Name()
	fail := func(err error) (string, error) {
		_ = temp.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := temp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := io.Copy(temp, io.LimitReader(source, appwallpaper.MaxStaticFileBytes+1)); err != nil {
		return fail(err)
	}
	if err := temp.Sync(); err != nil {
		return fail(err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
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
		r.setImport(target, seq, wallpaperImport{problem: r.uiProblem(problem), seq: seq})
		r.notifyInvalidate()
		return
	}
	if target.Host != "" {
		r.applyOverrideImport(target, seq, result)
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

// applyOverrideImport lands a finished import on a Host override. The snapshot
// is the effective block with the imported file; the override acquires the new
// name and releases the one it held. There is no preferences write to fail, so
// a successful import cannot leave the previous state behind.
func (r *wallpaperRuntime) applyOverrideImport(target wallpaper.Target, seq uint64,
	result appwallpaper.ImportResult) {
	r.mu.Lock()
	_, existed := r.overrides[target.Host]
	block := r.effectiveLocked(target.Host)
	beforeFile := block.File
	block.File = result.Name
	r.overrides[target.Host] = block
	r.acquireLocked(result.Name)
	remove := ""
	if existed {
		remove = r.releaseLocked(beforeFile)
	}
	r.mu.Unlock()
	// The epoch change makes the rendering core describe and load the new
	// name, and the seeded header result makes the controls show it at once.
	r.acceptImport(result)
	r.removeStored(remove)
	r.setImport(target, seq, wallpaperImport{seq: seq})
	r.notifyInvalidate()
}

// uiProblem converts an application-level failure to the UI's reason. A
// phone rejects a video import with the same application problem a desktop
// reports when its system cannot play one; the two get distinct messages.
func (r *wallpaperRuntime) uiProblem(problem appwallpaper.Problem) wallpaper.Problem {
	if problem == appwallpaper.ProblemVideoUnsupported && !r.svc.VideoAllowed() {
		return wallpaper.ProblemVideoOnPhone
	}
	return wallpaper.Problem(problem)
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

// acquireLocked adds one reference. The global block holds one and each Host
// override holds its own, so the same stored file can reach a count above one.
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
