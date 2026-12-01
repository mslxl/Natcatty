package wallpaper

import (
	"errors"
	"image"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// Source is the app runtime's read side: the effective Wallpaper block, the
// media description and path for a stored name, and the media epoch.
//
// The epoch changes whenever the media a block names may have changed (an
// import, a replacement, or an override edit). A media that failed to load is
// not retried until the epoch changes.
type Source interface {
	Global() domainpreferences.Wallpaper
	// Effective returns the block a window showing host draws: that Host's
	// override when it has one, else the global block. An empty Host has no
	// override.
	Effective(host model.HostID) domainpreferences.Wallpaper
	Info(name string) (MediaInfo, bool)
	Path(name string) string
	Epoch() uint64
	// VideoAllowed reports whether this build renders video Wallpapers.
	// Phones return false, so a block naming one stays base-only and no
	// player is opened.
	VideoAllowed() bool
}

// Options configure a Manager.
type Options struct {
	// Notify invalidates every window. Decode goroutines may call it from any
	// goroutine; the app passes its thread-safe invalidate hook.
	Notify func()
	// LowPower reports the system's low-power or battery-saver mode. It is
	// polled at most every 30 s from an animated window's frame, on the UI
	// thread. Nil means the system never reports low power.
	LowPower func() bool
	// OpenVideo opens a stored video file. Nil uses the system's media
	// framework; tests inject a decoder-backed ui.VideoPlayer and can hold
	// its Ready state.
	OpenVideo func(path string) (VideoPlayer, error)
}

// Manager owns the shared decoded media per stored file and the per-window
// render state. Its decode work runs off the UI thread; adoption and drawing
// happen on the UI thread.
type Manager struct {
	src  Source
	opts Options

	mu        sync.Mutex
	materials map[string]*material
	// previewTile caches the controls' thumbnail tile; its key names the
	// device size, scale, file, and flips, so only those change it.
	previewTile    *ui.Bitmap
	previewTileKey tileKey
	uploads        int
	tileBuilds     int
	decodes        int
	// suspended holds animated media while the system sleeps or the screen
	// locks. lowPower is the last poll of Options.LowPower, read no more than
	// once per lowPowerPollInterval.
	suspended       bool
	lowPower        bool
	lowPowerChecked time.Time

	windowsMu sync.Mutex
	windows   map[string]*Window
}

// material is one stored file's decode state, shared by every window. Stills
// keep one bitmap and their decoded source; clips keep immutable frames and a
// poster for the controls' thumbnail.
type material struct {
	epoch   uint64
	loading bool
	problem Problem // a terminal failure for this epoch

	// A still.
	decoded image.Image // decoded off the UI thread, awaiting adoption
	source  image.Image // kept for tile composition, immutable
	bitmap  *ui.Bitmap  // adopted on the UI thread

	// An animated image.
	animation *Animation
	poster    *ui.Bitmap // the first frame, for the controls' thumbnail
}

// NewManager returns a Manager reading src.
func NewManager(src Source, opts Options) *Manager {
	if opts.OpenVideo == nil {
		opts.OpenVideo = openSystemVideo
	}
	return &Manager{
		src:       src,
		opts:      opts,
		materials: make(map[string]*material),
		windows:   make(map[string]*Window),
	}
}

// Window returns the render state bound to id, creating it on first use. A
// window is created once per native window and forgotten by CloseWindow. The
// options are refreshed on every call, so a test or a rebuilt window can point
// an existing id at a different Host without recreating it.
func (m *Manager) Window(id string, opts WindowOptions) *Window {
	m.windowsMu.Lock()
	defer m.windowsMu.Unlock()
	if window, ok := m.windows[id]; ok {
		window.opts = opts
		return window
	}
	window := &Window{manager: m, id: id, opts: opts}
	m.windows[id] = window
	return window
}

// CloseWindow forgets a window's render state and closes its video player.
// The shared bitmaps stay cached because another window may show the same
// file.
func (m *Manager) CloseWindow(id string) {
	m.windowsMu.Lock()
	if window, ok := m.windows[id]; ok {
		window.stopMedia()
	}
	delete(m.windows, id)
	m.windowsMu.Unlock()
}

// noteProblem records a terminal media failure the window observed, such as a
// video the system cannot play, so the controls can show its message. It is
// logged once per change and cleared by the next media epoch.
func (m *Manager) noteProblem(name string, problem Problem) {
	if name == "" || problem == ProblemNone {
		return
	}
	epoch := m.src.Epoch()
	m.mu.Lock()
	entry := m.materialLocked(name, epoch)
	changed := entry.problem != problem
	entry.problem = problem
	m.mu.Unlock()
	if changed {
		log.Printf("natcatty: wallpaper %s unavailable: %s", name, problem)
	}
}

// Problem reports the terminal load failure of a stored file for the current
// media epoch, or ProblemNone. A result from an older epoch is discarded, so a
// new import retries a file that previously failed.
func (m *Manager) Problem(name string) Problem {
	if name == "" {
		return ProblemNone
	}
	epoch := m.src.Epoch()
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.materials[name]
	if entry == nil || entry.epoch != epoch {
		return ProblemNone
	}
	return entry.problem
}

// Preview returns the adopted still, or an animated image's poster (its first
// frame), for the controls' thumbnail. It is nil while the media loads or
// after it failed. It runs on the UI thread, like the frame that calls it, and
// starts the decode on first use.
func (m *Manager) Preview(name string) *ui.Bitmap {
	if name == "" {
		return nil
	}
	info, ok := m.src.Info(name)
	if !ok {
		return nil
	}
	switch info.Kind {
	case MediaAnimated:
		return m.poster(name)
	case MediaVideo:
		// MyGo exposes no video frame to copy; the controls draw a Video
		// badge instead.
		return nil
	}
	bitmap, ok := m.bitmap(name)
	if !ok {
		return nil
	}
	return bitmap
}

// poster returns an animated image's first frame as the thumbnail bitmap. The
// upload happens on the UI thread, once per loaded animation.
func (m *Manager) poster(name string) *ui.Bitmap {
	animation, ok := m.clip(name)
	if !ok {
		return nil
	}
	m.mu.Lock()
	entry := m.materials[name]
	if entry == nil || entry.animation != animation {
		m.mu.Unlock()
		return nil
	}
	poster := entry.poster
	m.mu.Unlock()
	if poster != nil {
		return poster
	}
	poster = ui.NewBitmap(animation.Frames[0])
	m.mu.Lock()
	if entry.animation == animation && entry.poster == nil {
		entry.poster = poster
		m.uploads++
	}
	m.mu.Unlock()
	return poster
}

// BitmapUploads reports how many bitmaps this manager has made for windows
// and their thumbnails. Tests and the performance gate use it to prove that a
// draw-time edit uploads nothing.
func (m *Manager) BitmapUploads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.uploads
}

// TileBuilds reports how many tile patterns this manager has composed,
// including the controls' synchronous thumbnail tile. Tests use it to prove
// the tile rebuilds only on a device-size, scale, file, or flip change.
func (m *Manager) TileBuilds() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tileBuilds
}

// Decodes reports how many stored files this manager has decoded. Tests use
// it to prove every window shares one decode per file.
func (m *Manager) Decodes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.decodes
}

// noteTileBuild counts one started or synchronous tile build.
func (m *Manager) noteTileBuild() {
	m.mu.Lock()
	m.tileBuilds++
	m.mu.Unlock()
}

// noteUpload counts one bitmap made from decoded pixels.
func (m *Manager) noteUpload() {
	m.mu.Lock()
	m.uploads++
	m.mu.Unlock()
}

// noteDecode counts one media decode attempt.
func (m *Manager) noteDecode() {
	m.mu.Lock()
	m.decodes++
	m.mu.Unlock()
}

// SetSuspended holds or resumes every animated window, for the system going
// to sleep or the screen locking. It is safe from any goroutine.
func (m *Manager) SetSuspended(suspended bool) {
	m.mu.Lock()
	changed := m.suspended != suspended
	m.suspended = suspended
	m.mu.Unlock()
	if changed && m.opts.Notify != nil {
		m.opts.Notify()
	}
}

// isSuspended reports the suspend state.
func (m *Manager) isSuspended() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.suspended
}

// lowPowerAt polls the low-power provider at most once per
// lowPowerPollInterval and returns the last reading. A flip invalidates every
// window, so animations hold as soon as the system reports battery saver and
// resume when it clears.
func (m *Manager) lowPowerAt(now time.Time) bool {
	if m.opts.LowPower == nil {
		return false
	}
	m.mu.Lock()
	due := m.lowPowerChecked.IsZero() || now.Sub(m.lowPowerChecked) >= lowPowerPollInterval
	checked := m.lowPowerChecked
	value := m.lowPower
	m.mu.Unlock()
	if !due {
		return value
	}
	// The provider is external code and is called without the lock; only the
	// UI thread reads it, so no second poll can interleave.
	value = m.opts.LowPower()
	m.mu.Lock()
	changed := !checked.IsZero() && value != m.lowPower
	m.lowPower = value
	m.lowPowerChecked = now
	m.mu.Unlock()
	if changed && m.opts.Notify != nil {
		m.opts.Notify()
	}
	return value
}

// tileSource returns the decoded pixels of a stored still for tiling, or nil
// until the still has decoded.
func (m *Manager) tileSource(name string) image.Image {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry := m.materials[name]; entry != nil {
		return entry.source
	}
	return nil
}

// materialLocked returns name's material for epoch, creating it and clearing a
// superseded epoch's failure. It must be called with m.mu held.
func (m *Manager) materialLocked(name string, epoch uint64) *material {
	entry := m.materials[name]
	if entry == nil {
		entry = &material{epoch: epoch}
		m.materials[name] = entry
	}
	if entry.epoch != epoch {
		// Content-addressed names never change their bytes, so previously
		// decoded pixels stay valid; only the failure record is retried.
		entry.epoch = epoch
		entry.problem = ProblemNone
		entry.loading = false
	}
	return entry
}

// bitmap returns the adopted still bitmap for name, or false while it loads or
// after it failed. A decode is started once per name and epoch.
func (m *Manager) bitmap(name string) (*ui.Bitmap, bool) {
	epoch := m.src.Epoch()
	m.mu.Lock()
	entry := m.materialLocked(name, epoch)
	if entry.bitmap != nil {
		bitmap := entry.bitmap
		m.mu.Unlock()
		return bitmap, true
	}
	if entry.decoded != nil {
		decoded := entry.decoded
		entry.decoded = nil
		m.mu.Unlock()
		// ui.NewBitmap touches the render state, so it runs on the UI thread,
		// where begin calls this.
		bitmap := ui.NewBitmap(decoded)
		m.mu.Lock()
		entry.bitmap = bitmap
		m.uploads++
		m.mu.Unlock()
		return bitmap, true
	}
	if entry.animation != nil || entry.poster != nil ||
		entry.problem != ProblemNone || entry.loading {
		m.mu.Unlock()
		return nil, false
	}
	entry.loading = true
	path := m.src.Path(name)
	m.mu.Unlock()
	go m.load(name, epoch, path, MediaStill)
	return nil, false
}

// clip returns the shared immutable frames for name, or false while they
// load or after they failed. Every window showing the file gets the same
// Animation; each owns its playhead.
func (m *Manager) clip(name string) (*Animation, bool) {
	epoch := m.src.Epoch()
	m.mu.Lock()
	entry := m.materialLocked(name, epoch)
	if entry.animation != nil {
		animation := entry.animation
		m.mu.Unlock()
		return animation, true
	}
	if entry.bitmap != nil || entry.source != nil || entry.decoded != nil ||
		entry.problem != ProblemNone || entry.loading {
		m.mu.Unlock()
		return nil, false
	}
	entry.loading = true
	path := m.src.Path(name)
	m.mu.Unlock()
	go m.load(name, epoch, path, MediaAnimated)
	return nil, false
}

// load reads and decodes one file off the UI thread and publishes the result
// for the next frame's adoption. A result for a superseded epoch is dropped.
// A terminal failure is logged once, when it is recorded: the material is not
// retried until the media epoch changes.
func (m *Manager) load(name string, epoch uint64, path string, kind MediaKind) {
	m.noteDecode()
	var (
		decoded   image.Image
		animation *Animation
		problem   Problem
	)
	if kind == MediaAnimated {
		animation, problem = decodeClip(path, name)
	} else {
		decoded, problem = decodeStill(path)
	}
	logged := false
	m.mu.Lock()
	entry := m.materials[name]
	if entry != nil && entry.epoch == epoch {
		entry.loading = false
		if problem != ProblemNone {
			entry.problem = problem
		} else if kind == MediaAnimated {
			entry.animation = animation
		} else {
			entry.decoded = decoded
			// Tiles and the controls' thumbnail compose from the decoded
			// pixels, so the material keeps them for as long as it is cached.
			entry.source = decoded
		}
		logged = problem != ProblemNone
	}
	m.mu.Unlock()
	if logged {
		log.Printf("natcatty: wallpaper %s unavailable: %s", name, problem)
	}
	if m.opts.Notify != nil {
		m.opts.Notify()
	}
}

// decodeClip reads and decodes one stored animated file. GIF and APNG use the
// MyGo decoders; animated WebP uses the pure-Go libwebp transcoding, so no cgo
// or system libwebp is involved. A canonical name's extension is the sniffed
// format.
func decodeClip(path, name string) (*Animation, Problem) {
	var decode func([]byte) (*Animation, error)
	switch {
	case strings.HasSuffix(name, ".gif"):
		decode = DecodeAnimatedGIF
	case strings.HasSuffix(name, ".apng"):
		decode = DecodeAnimatedAPNG
	case strings.HasSuffix(name, ".webp"):
		decode = DecodeAnimatedWebP
	default:
		// Anything else is animated media this build does not play.
		return nil, ProblemUnsupported
	}
	if path == "" {
		return nil, ProblemMissing
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ProblemMissing
		}
		return nil, ProblemRead
	}
	animation, err := decode(data)
	if err != nil {
		return nil, ProblemCorrupt
	}
	return animation, ProblemNone
}

// decodeStill reads and decodes one stored still file.
func decodeStill(path string) (image.Image, Problem) {
	if path == "" {
		return nil, ProblemMissing
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ProblemMissing
		}
		return nil, ProblemRead
	}
	decoded, err := DecodeStill(data)
	if err != nil {
		return nil, ProblemCorrupt
	}
	return decoded, ProblemNone
}
