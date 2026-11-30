package wallpaper

import (
	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// Window is one native window's committed Wallpaper render state: the block
// and bitmap the next draw uses. It is UI-thread only.
type Window struct {
	manager *Manager
	id      string

	block  domainpreferences.Wallpaper
	bitmap *ui.Bitmap
	off    bool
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
	w.block = block
	w.off = true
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

// active reports whether this window paints a Wallpaper this frame.
func (w *Window) active() bool {
	return !w.off && w.bitmap != nil && w.block.File != "" && w.block.Opacity > 0
}
