package wallpaper

import (
	"errors"
	"image"
	"log"
	"os"
	"sync"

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
}

// Options configure a Manager.
type Options struct {
	// Notify invalidates every window. Decode goroutines may call it from any
	// goroutine; the app passes its thread-safe invalidate hook.
	Notify func()
}

// Manager owns the shared still bitmap per stored file and the per-window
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

	windowsMu sync.Mutex
	windows   map[string]*Window
}

// material is one stored file's decode state, shared by every window.
type material struct {
	epoch   uint64
	loading bool
	decoded image.Image // decoded off the UI thread, awaiting adoption
	source  image.Image // kept for tile composition, immutable
	bitmap  *ui.Bitmap  // adopted on the UI thread
	problem Problem     // a terminal failure for this epoch
}

// NewManager returns a Manager reading src.
func NewManager(src Source, opts Options) *Manager {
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

// CloseWindow forgets a window's render state. The shared bitmaps stay cached
// because another window may show the same file.
func (m *Manager) CloseWindow(id string) {
	m.windowsMu.Lock()
	delete(m.windows, id)
	m.windowsMu.Unlock()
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

// Preview returns the adopted still for name, or nil while it loads or after
// it failed. The controls' thumbnail draws it. It runs on the UI thread, like
// the frame that calls it, and starts the decode on first use.
func (m *Manager) Preview(name string) *ui.Bitmap {
	if name == "" {
		return nil
	}
	bitmap, ok := m.bitmap(name)
	if !ok {
		return nil
	}
	return bitmap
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

// bitmap returns the adopted bitmap for name, or false while it loads or after
// it failed. A decode is started once per name and epoch.
func (m *Manager) bitmap(name string) (*ui.Bitmap, bool) {
	epoch := m.src.Epoch()
	m.mu.Lock()
	entry := m.materials[name]
	if entry == nil {
		entry = &material{epoch: epoch}
		m.materials[name] = entry
	}
	if entry.epoch != epoch {
		// Content-addressed names never change their bytes, so a previously
		// decoded bitmap stays valid; only the failure record is retried.
		entry.epoch = epoch
		entry.problem = ProblemNone
		entry.loading = false
	}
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
	if entry.problem != ProblemNone || entry.loading {
		m.mu.Unlock()
		return nil, false
	}
	entry.loading = true
	path := m.src.Path(name)
	m.mu.Unlock()
	go m.load(name, epoch, path)
	return nil, false
}

// load reads and decodes one still off the UI thread and publishes the result
// for the next frame's adoption. A result for a superseded epoch is dropped.
// A terminal failure is logged once, when it is recorded: the material is not
// retried until the media epoch changes.
func (m *Manager) load(name string, epoch uint64, path string) {
	decoded, problem := decodeStill(path)
	logged := false
	m.mu.Lock()
	entry := m.materials[name]
	if entry != nil && entry.epoch == epoch {
		entry.loading = false
		if problem != ProblemNone {
			entry.problem = problem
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
