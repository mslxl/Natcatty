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
	// Paused additionally pauses animated media, as the phone app in the
	// background does. Nil means never.
	Paused func() bool
}

// Window is one native window's committed Wallpaper render state: the block
// and bitmap the next draw uses. It is UI-thread only.
type Window struct {
	manager *Manager
	id      string
	opts    WindowOptions

	block  domainpreferences.Wallpaper
	bitmap *ui.Bitmap
	// kind is the family of the bitmap committed this frame. An animated
	// block stored as Tile renders as Scale, so drawing consults it.
	kind MediaKind
	off  bool

	// clip is this window's playhead into the shared animation. It is nil for
	// a still.
	clip *clipPlayhead
	// clipBitmap is the window's own animated frame. It is separate from the
	// manager's shared still bitmap: uploads only ever rewrite this one.
	clipBitmap *ui.Bitmap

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
// still loads, the previous media and its mode stay committed so a file swap
// never flashes the base; a terminal failure clears it. An animated block is
// advanced (or held) here, and its due frame is uploaded on this thread.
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
	if !ok {
		// The media cannot be described: it is missing or unusable. Drop any
		// committed frame so nothing stale keeps painting, and stop the
		// playhead.
		w.bitmap = nil
		w.clip = nil
		w.clipBitmap = nil
		return
	}

	switch info.Kind {
	case MediaAnimated:
		animation, ok := w.manager.clip(block.File)
		if !ok {
			if w.manager.Problem(block.File) != ProblemNone {
				w.bitmap = nil
				w.clip = nil
				w.clipBitmap = nil
				return
			}
			// Loading: the previous media keeps playing, as a still swap does.
			if w.bitmap == nil {
				return
			}
			if w.clip != nil {
				w.advanceClip(c)
			}
			w.off = w.bitmap == nil
			return
		}
		if w.clip == nil {
			w.clip = &clipPlayhead{shown: -1}
		}
		w.clip.adopt(animation, c.Now())
		w.kind = MediaAnimated
		w.advanceClip(c)
		w.off = w.bitmap == nil

	case MediaStill:
		bitmap, ok := w.manager.bitmap(block.File)
		if !ok {
			if w.manager.Problem(block.File) != ProblemNone {
				w.bitmap = nil
				w.clip = nil
				w.clipBitmap = nil
				return
			}
			// Loading: keep the previous media until the new one is ready.
			if w.bitmap == nil {
				return
			}
			if w.clip != nil {
				w.advanceClip(c)
			}
			w.off = w.bitmap == nil
			return
		}
		w.bitmap = bitmap
		w.kind = MediaStill
		// The still shares the manager's bitmap; release this window's
		// animated frame rather than holding a whole canvas for nothing.
		w.clip = nil
		w.clipBitmap = nil
		w.off = false

	default:
		// Video mode is ticket 21; until it exists the window stays on base.
		w.bitmap = nil
		w.clip = nil
		w.clipBitmap = nil
	}
}

// advanceClip steps this window's playhead and uploads the due frame into its
// own bitmap. Pause conditions hold the current frame and schedule nothing;
// Reduce Motion shows frame 0 and schedules nothing; otherwise the next frame
// change is scheduled on this window's clock.
func (w *Window) advanceClip(c *ui.Context) {
	if w.clip == nil || w.clip.animation == nil {
		return
	}
	paused := w.paused(c)
	reduce := c.Preferences().ReduceMotion
	frame, upload, wait := w.clip.step(c.Now(), paused, reduce)
	if upload {
		picture := w.clip.animation.Frames[frame]
		if w.clipBitmap == nil {
			w.clipBitmap = ui.NewBitmap(picture)
		} else {
			w.clipBitmap.Update(picture)
		}
		w.manager.noteUpload()
		w.clip.shown = frame
	}
	if w.clipBitmap != nil {
		w.bitmap = w.clipBitmap
	}
	if wait > 0 {
		c.After(wait)
	}
}

// paused reports whether animated media must hold now: the window shows
// nothing, is not the active window, the system reports low power, the system
// sleeps or locks, or the app is in the background. It never pauses on idle.
func (w *Window) paused(c *ui.Context) bool {
	if c.WindowHidden() || !c.WindowActive() {
		return true
	}
	if w.manager.isSuspended() {
		return true
	}
	if w.opts.Paused != nil && w.opts.Paused() {
		return true
	}
	return w.manager.lowPowerAt(c.Now())
}

// draw paints one participating surface's Wallpaper into box, a surface box
// in window coordinates; win is the window content rect the image is
// anchored to. Scale and Plain sample the committed frame at draw time; Tile
// draws the precomposed pattern, but only for a still: an animated or video
// block stored as Tile renders as Scale without changing the stored value.
func (w *Window) draw(p *ui.Painter, box, win ui.Rect, block domainpreferences.Wallpaper) {
	if block.Fill == domainpreferences.WallpaperFillTile && w.kind == MediaStill {
		w.drawTile(p, box, win, block)
		return
	}
	if w.kind != MediaStill {
		block.Fill = domainpreferences.WallpaperFillScale
	}
	drawStill(p, box, win, w.bitmap, block)
}

// active reports whether this window paints a Wallpaper this frame.
func (w *Window) active() bool {
	return !w.off && w.bitmap != nil && w.block.File != "" && w.block.Opacity > 0
}
