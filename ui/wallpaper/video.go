package wallpaper

import (
	"errors"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// VideoPlayer is one window's handle on a video player. The app uses the
// system media framework through ui/video; tests inject a decoder-backed
// ui.NewVideoPlayer. The window only shows it and drives play and pause
// through this seam.
type VideoPlayer interface {
	// Ready reports whether the player has a picture to show.
	Ready() bool
	// Size is the video's picture size in pixels: 0×0 until Ready.
	Size() (width, height int)
	// Err reports what stopped the player before its first picture.
	Err() error
	Play()
	Pause()
	SetMuted(muted bool)
	SetLoop(loop bool)
	Close()
	// Element is the player the ui.Video element shows.
	Element() *ui.VideoPlayer
}

// systemVideo adapts the system media framework's player to VideoPlayer.
type systemVideo struct{ player *ui.VideoPlayer }

func (v *systemVideo) Ready() bool              { return v.player.Ready() }
func (v *systemVideo) Size() (int, int)         { return v.player.Size() }
func (v *systemVideo) Err() error               { return v.player.Err() }
func (v *systemVideo) Play()                    { v.player.Play() }
func (v *systemVideo) Pause()                   { v.player.Pause() }
func (v *systemVideo) SetMuted(muted bool)      { v.player.SetMuted(muted) }
func (v *systemVideo) SetLoop(loop bool)        { v.player.SetLoop(loop) }
func (v *systemVideo) Close()                   { v.player.Close() }
func (v *systemVideo) Element() *ui.VideoPlayer { return v.player }

// openSystemVideo opens a stored file with the system's media framework.
func openSystemVideo(path string) (VideoPlayer, error) {
	player, err := video.Open(path)
	if err != nil {
		return nil, err
	}
	return &systemVideo{player: player}, nil
}

// videoState is one opened player and the stored name it plays.
type videoState struct {
	name   string
	player VideoPlayer
}

// videoElementState is the element the window-root slot shows this frame. A
// zero value means the slot is empty: the player is not ready, or the window
// is not in video mode.
type videoElementState struct {
	valid   bool
	player  *ui.VideoPlayer
	fit     ui.Fit
	posX    float32
	posY    float32
	scaleX  float32
	scaleY  float32
	originX float32
	originY float32
	opacity float32
}

// videoElementFor computes the element's placement from the block's fill,
// anchor, and flips and the video's natural size. Scale (and any fill that is
// not Plain, since video cannot tile) covers the window and mirrors the anchor
// and window centre when flipped; Plain shows the picture at its natural size
// and mirrors it in place about its own centre.
func videoElementFor(block domainpreferences.Wallpaper, win ui.Rect, width, height int) videoElementState {
	if width <= 0 || height <= 0 || block.Opacity <= 0 {
		return videoElementState{}
	}
	ax, ay := anchorFractions(block.Anchor)
	state := videoElementState{
		fit: ui.Cover, posX: ax, posY: ay,
		scaleX: 1, scaleY: 1, originX: 0.5, originY: 0.5,
		opacity: clampOpacity(block.Opacity),
	}
	if block.Fill == domainpreferences.WallpaperFillPlain {
		state.fit = ui.NaturalSize
		if block.FlipH {
			state.scaleX = -1
			state.originX = plainFlipOrigin(ax, float32(width), win.W)
		}
		if block.FlipV {
			state.scaleY = -1
			state.originY = plainFlipOrigin(ay, float32(height), win.H)
		}
		return state
	}
	if block.FlipH {
		state.posX = 1 - ax
		state.scaleX = -1
	}
	if block.FlipV {
		state.posY = 1 - ay
		state.scaleY = -1
	}
	return state
}

// plainFlipOrigin is the transform origin that mirrors a naturally sized
// picture about its own centre in a window. A window of no size keeps the
// element's centre.
func plainFlipOrigin(anchor, picture, window float32) float32 {
	if window <= 0 {
		return 0.5
	}
	return anchor + (0.5-anchor)*picture/window
}

// beginVideo resolves the video block into this frame's mode: a ready player
// is shown, a loading one keeps the previous media, and an unsupported system
// or open failure falls back to the base.
func (w *Window) beginVideo(c *ui.Context, block domainpreferences.Wallpaper) {
	if !w.manager.src.VideoAllowed() {
		w.failMedia(block.File, ProblemVideoUnsupported)
		return
	}
	if w.video != nil && w.video.name == block.File {
		w.closePending()
		w.enterVideo(c)
		return
	}
	if w.pending == nil || w.pending.name != block.File {
		w.closePending()
		path := w.manager.src.Path(block.File)
		if path == "" {
			w.failMedia(block.File, ProblemMissing)
			return
		}
		player, err := w.manager.opts.OpenVideo(path)
		if err != nil {
			w.failMedia(block.File, videoOpenProblem(err))
			return
		}
		player.SetMuted(true)
		player.SetLoop(true)
		w.pending = &videoState{name: block.File, player: player}
	}
	pending := w.pending
	if err := pending.player.Err(); err != nil {
		problem := videoLoadProblem(err)
		w.closePending()
		w.failMedia(block.File, problem)
		return
	}
	if pending.player.Ready() {
		if width, height := pending.player.Size(); width > 0 && height > 0 {
			w.adoptPendingVideo(c)
			return
		}
	}
	// The new player is loading. Keep the old media and its mode so a file
	// swap never flashes the base.
	switch {
	case w.video != nil:
		w.enterVideo(c)
	case w.mode == modeStill || w.mode == modeAnimated:
		w.holdPrevious(c)
	default:
		// A fresh video: the mode is video while it loads, but the slot stays
		// empty until the player has a picture.
		w.mode = modeVideo
		w.kind = MediaVideo
		w.bitmap, w.clip, w.clipBitmap = nil, nil, nil
		w.element = videoElementState{}
	}
}

// adoptPendingVideo makes the ready replacement the committed player and
// closes the one it replaces, on the UI thread.
func (w *Window) adoptPendingVideo(c *ui.Context) {
	if w.video != nil {
		w.video.player.Close()
	}
	w.video = w.pending
	w.pending = nil
	w.videoPausedSet = false
	w.enterVideo(c)
}

// enterVideo commits video mode for the ready committed player.
func (w *Window) enterVideo(c *ui.Context) {
	w.mode = modeVideo
	w.kind = MediaVideo
	w.bitmap = nil
	w.clip = nil
	w.clipBitmap = nil
	w.applyVideoPlayback(c)
	w.updateVideoElement(c)
}

// applyVideoPlayback plays or pauses the committed player only when the
// shared pause state changes. Reduce Motion holds a video on its first frame;
// hidden, inactive, low-power, suspended, and phone-background holds are the
// same ones animated media follow.
func (w *Window) applyVideoPlayback(c *ui.Context) {
	if w.video == nil {
		return
	}
	paused := w.paused(c) || c.Preferences().ReduceMotion
	if w.videoPausedSet && paused == w.videoPaused {
		return
	}
	if paused {
		w.video.player.Pause()
	} else {
		w.video.player.Play()
	}
	w.videoPaused = paused
	w.videoPausedSet = true
}

// updateVideoElement recomputes the window-root element from the committed
// player and the current block. The element exists only once the player is
// ready with a non-zero picture.
func (w *Window) updateVideoElement(c *ui.Context) {
	w.element = videoElementState{}
	if w.mode != modeVideo || w.video == nil || !w.video.player.Ready() {
		return
	}
	width, height := w.video.player.Size()
	if width <= 0 || height <= 0 {
		return
	}
	element := videoElementFor(w.block, c.Root().LayoutBounds(), width, height)
	element.player = w.video.player.Element()
	element.valid = element.player != nil
	w.element = element
}

// holdPrevious keeps the committed media painting while a new file loads. An
// animated playhead keeps stepping; a video keeps its clock and pause state.
func (w *Window) holdPrevious(c *ui.Context) {
	switch w.mode {
	case modeVideo:
		w.applyVideoPlayback(c)
		w.updateVideoElement(c)
	case modeAnimated:
		if w.clip != nil {
			w.advanceClip(c)
		}
	}
}

// failMedia records a terminal media problem for the controls and drops the
// committed media, so the window renders its plain base.
func (w *Window) failMedia(name string, problem Problem) {
	w.manager.noteProblem(name, problem)
	w.stopMedia()
}

// stopMedia releases every committed player and returns to the base.
func (w *Window) stopMedia() {
	w.closeVideo()
	w.mode = modeOff
	w.bitmap = nil
	w.clip = nil
	w.clipBitmap = nil
	w.element = videoElementState{}
	w.videoPaused = false
	w.videoPausedSet = false
}

// closeVideo closes the committed and loading players.
func (w *Window) closeVideo() {
	if w.video != nil {
		w.video.player.Close()
		w.video = nil
	}
	w.closePending()
}

// closePending closes a replacement player that has not been adopted.
func (w *Window) closePending() {
	if w.pending != nil {
		w.pending.player.Close()
		w.pending = nil
	}
}

// videoOpenProblem maps an open failure to the inline message: a system
// without a media framework is unsupported, any other open error is a read
// failure.
func videoOpenProblem(err error) Problem {
	if errors.Is(err, video.ErrUnsupported) {
		return ProblemVideoUnsupported
	}
	return ProblemRead
}

// videoLoadProblem maps a player that failed before its first picture.
func videoLoadProblem(err error) Problem {
	if errors.Is(err, video.ErrUnsupported) {
		return ProblemVideoUnsupported
	}
	return ProblemCorrupt
}
