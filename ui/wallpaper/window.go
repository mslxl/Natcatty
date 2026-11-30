package wallpaper

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// WindowOptions bind a Window to the Hosts it shows. One window shows at most
// one Host's Wallpaper at a time, so the focused Host is resolved every frame
// and a multi-Host window swaps only when the effective block differs.
type WindowOptions struct {
	// Host is the window's active Host, nil or false when the window has
	// none; such a window draws the global block.
	Host func() (model.HostID, bool)
}

// Window is one native window's committed Wallpaper render state: the block
// and bitmap the next draw uses. It is UI-thread only.
type Window struct {
	manager *Manager
	id      string
	opts    WindowOptions

	block  domainpreferences.Wallpaper
	bitmap *ui.Bitmap
	off    bool

	// tile is the precomposed Tile pattern this window draws. It is
	// independent of the still bitmap: the same decoded source composes it.
	tile tileState
}

// Frame wraps a window's content builder. It makes this window the current
// wallpaper scope for the duration of the build, commits the frame's render
// state, then builds the content. Every participating surface inside calls
// Surface and receives this window's base and draw callback.
func (w *Window) Frame(content func(*ui.Context)) func(*ui.Context) {
	return func(c *ui.Context) {
		previous := current
		current = w
		defer func() { current = previous }()
		w.begin(c)
		content(c)
	}
}

// begin resolves the effective block and media into this frame's state.
//
// A missing file, a failed load, High Contrast, opacity 0, or no file at all
// commits Off and every surface keeps its plain base. While a replacement
// still loads, the previous bitmap and its mode stay committed so a file swap
// never flashes the base; a terminal failure clears it.
func (w *Window) begin(c *ui.Context) {
	block := w.manager.src.Global()
	if w.opts.Host != nil {
		if host, ok := w.opts.Host(); ok {
			block = w.manager.src.Effective(host)
		}
	}
	w.block = block
	w.off = true
	// A finished tile build is adopted here, before the surfaces paint, so the
	// async compose never touches the raster state and never draws in the
	// frame that requested it.
	w.adoptTile()
	w.dropTileForOtherFile()
	if block.File == "" || block.Opacity <= 0 || c.Preferences().HighContrast {
		return
	}
	info, ok := w.manager.src.Info(block.File)
	if !ok || info.Kind != MediaStill {
		return
	}
	bitmap, ok := w.manager.bitmap(block.File)
	if !ok {
		if w.manager.Problem(block.File) != ProblemNone {
			w.bitmap = nil
			return
		}
		// Still loading: keep the previous media until the new one is ready.
		w.off = w.bitmap == nil
		return
	}
	w.bitmap = bitmap
	w.off = false
}

// draw paints one participating surface's Wallpaper into box, a surface box
// in window coordinates; win is the window content rect the image is
// anchored to. Scale and Plain sample the still at draw time; Tile draws the
// precomposed pattern.
func (w *Window) draw(p *ui.Painter, box, win ui.Rect, block domainpreferences.Wallpaper) {
	if block.Fill == domainpreferences.WallpaperFillTile {
		w.drawTile(p, box, win, block)
		return
	}
	drawStill(p, box, win, w.bitmap, block)
}

// active reports whether this window paints a Wallpaper this frame.
func (w *Window) active() bool {
	return !w.off && w.bitmap != nil && w.block.File != "" && w.block.Opacity > 0
}
