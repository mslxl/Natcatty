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

// windowMode is the composition mode the window is in this frame.
type windowMode int

const (
	modeOff windowMode = iota
	modeStill
	modeAnimated
	modeVideo
)

// Window is one native window's committed Wallpaper render state: the block
// and bitmap the next draw uses. It is UI-thread only.
type Window struct {
	manager *Manager
	id      string
	opts    WindowOptions

	block  domainpreferences.Wallpaper
	bitmap *ui.Bitmap
	// kind is the family of the media committed this frame. An animated or
	// video block stored as Tile renders as Scale, so drawing consults it.
	kind MediaKind
	mode windowMode

	// video is the committed player, kept until a replacement is ready;
	// pending is that replacement while it loads.
	video   *videoState
	pending *videoState
	// videoPaused is the last pause state applied to the committed player,
	// and videoPausedSet tells whether one was applied yet.
	videoPaused    bool
	videoPausedSet bool
	// element is the window-root video element this frame shows.
	element videoElementState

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
// state, builds the stable window-root slot behind the content, then builds
// the content. Every participating surface inside calls Surface and receives
// this window's base and draw callback.
func (w *Window) Frame(content func(*ui.Context)) func(*ui.Context) {
	return func(c *ui.Context) {
		previous := current
		current = w
		defer func() { current = previous }()
		w.begin(c)
		w.buildSlot(c)
		content(c)
	}
}

// buildSlot builds the stable absolute slot that is always the window's first
// child, so showing or hiding the video element never moves the content. In
// video mode the slot holds the committed player's visible element once it is
// ready, plus the loading replacement's element when a swap is in flight.
// The replacement's element is built every frame but is fully transparent:
// MyGo advances a system player only while a ui.Video builds it, and that
// advance is what sets Ready, Size, and Err. Withholding the element until
// ready would deadlock the first video and every swap.
func (w *Window) buildSlot(c *ui.Context) {
	slot := ui.Column(c).Absolute().Fill().Background(ui.Transparent).IgnoreInput(true)
	slot.Children(func() {
		if w.element.valid && w.element.player != nil {
			ui.Video(c, w.element.player).
				Fill().
				Fit(w.element.fit).
				ObjectPosition(w.element.posX, w.element.posY).
				Opacity(w.element.opacity).
				Scale(w.element.scaleX, w.element.scaleY).
				TransformOrigin(w.element.originX, w.element.originY).
				Clip().
				IgnoreInput(true)
		}
		if w.pending == nil {
			return
		}
		player := w.pending.player.Element()
		if player == nil {
			return
		}
		hidden := ui.Column(c).Absolute().Fill().Clip().
			Background(ui.Transparent).Opacity(0).IgnoreInput(true)
		hidden.Children(func() {
			ui.Video(c, player).Fill().Fit(ui.Cover).Opacity(0).Clip().IgnoreInput(true)
		})
	})
}

// begin resolves the effective block and media into this frame's state.
//
// A missing file, a failed load, High Contrast, opacity 0, or no file at all
// commits Off and every surface keeps its plain base. While a replacement
// loads, the previous media and its mode stay committed so a file swap never
// flashes the base; a terminal failure clears it. An animated block is
// advanced (or held) here, and its due frame is uploaded on this thread.
func (w *Window) begin(c *ui.Context) {
	block := w.manager.src.Global()
	if w.opts.Host != nil {
		if host, ok := w.opts.Host(); ok {
			block = w.manager.src.Effective(host)
		}
	}
	w.block = block
	// A finished tile build is adopted here, before the surfaces paint, so the
	// async compose never touches the raster state and never draws in the
	// frame that requested it.
	w.adoptTile()
	w.dropTileForOtherFile()
	if block.File == "" || block.Opacity <= 0 || c.Preferences().HighContrast {
		w.stopMedia()
		return
	}
	info, ok := w.manager.src.Info(block.File)
	if !ok {
		// The media cannot be described: it is missing or unusable. Drop any
		// committed frame so nothing stale keeps painting.
		w.stopMedia()
		return
	}

	switch info.Kind {
	case MediaVideo:
		w.beginVideo(c, block)
	case MediaAnimated:
		w.beginAnimated(c, block)
	default:
		w.beginStill(c, block)
	}
}

// beginStill commits a decoded still, or keeps the previous media while the
// new file decodes.
func (w *Window) beginStill(c *ui.Context, block domainpreferences.Wallpaper) {
	bitmap, ok := w.manager.bitmap(block.File)
	if !ok {
		if problem := w.manager.Problem(block.File); problem != ProblemNone {
			w.stopMedia()
			return
		}
		w.holdPrevious(c)
		return
	}
	w.closeVideo()
	w.bitmap = bitmap
	w.kind = MediaStill
	w.mode = modeStill
	// The still shares the manager's bitmap; release this window's animated
	// frame rather than holding a whole canvas for nothing.
	w.clip = nil
	w.clipBitmap = nil
	w.element = videoElementState{}
}

// beginAnimated commits a decoded animation, or keeps the previous media while
// the new file decodes.
func (w *Window) beginAnimated(c *ui.Context, block domainpreferences.Wallpaper) {
	animation, ok := w.manager.clip(block.File)
	if !ok {
		if problem := w.manager.Problem(block.File); problem != ProblemNone {
			w.stopMedia()
			return
		}
		w.holdPrevious(c)
		return
	}
	w.closeVideo()
	if w.clip == nil {
		w.clip = &clipPlayhead{shown: -1}
	}
	w.clip.adopt(animation, c.Now())
	w.kind = MediaAnimated
	w.mode = modeAnimated
	w.element = videoElementState{}
	w.advanceClip(c)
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

// active reports whether this window has a Wallpaper this frame. Video mode
// is active from the moment it commits, even while its player loads: every
// surface is transparent and the root theme background shows through.
func (w *Window) active() bool {
	return w.mode != modeOff && w.block.File != "" && w.block.Opacity > 0
}
