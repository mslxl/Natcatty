package wallpaper

import "github.com/egoist/mygo/ui"

// The build-time current window scope. MyGo builds all UI on the main thread,
// so the package globals need no lock: Window.Frame installs the window before
// its content builds and restores the previous value after.
var (
	current   *Window
	muteDepth int
)

// Surface returns what one participating surface passes to Element.Background
// and Element.Draw: its base fill and the callback that paints the Wallpaper
// into the element's box, or nil when the surface paints none. With no bound
// window, no Wallpaper, opacity 0, High Contrast, or unusable media it returns
// the base and no painter, so a wallpaper-less window behaves exactly as
// before.
func Surface(c *ui.Context, base ui.Color) (ui.Color, func(*ui.Painter, ui.Rect)) {
	if muteDepth > 0 {
		return base, nil
	}
	return surface(c, base)
}

// Mask is Surface for the outermost element of a moving copy: it ignores the
// mute scope, so the copy paints the stationary crop while everything built
// inside the copy returns its plain base.
func Mask(c *ui.Context, base ui.Color) (ui.Color, func(*ui.Painter, ui.Rect)) {
	return mask(c, base)
}

// surface is the shared draw path. Video mode has no per-surface draw: the
// one window-root video element shows through every participating surface, so
// a surface returns Transparent. Mask paints the theme background instead, to
// hide the video under a moving copy.
func surface(c *ui.Context, base ui.Color) (ui.Color, func(*ui.Painter, ui.Rect)) {
	window := current
	if window == nil || !window.active() {
		return base, nil
	}
	if window.mode == modeVideo {
		return ui.Transparent, nil
	}
	win := c.Root().LayoutBounds()
	block := window.block
	return base, func(p *ui.Painter, box ui.Rect) {
		window.draw(p, box, win, block)
	}
}

// mask is Mask's draw path: in video mode it paints the window theme
// background, the same base the transparent surfaces reveal.
func mask(c *ui.Context, base ui.Color) (ui.Color, func(*ui.Painter, ui.Rect)) {
	window := current
	if window == nil || !window.active() {
		return base, nil
	}
	if window.mode == modeVideo {
		return c.Theme().Background, nil
	}
	win := c.Root().LayoutBounds()
	block := window.block
	return base, func(p *ui.Painter, box ui.Rect) {
		window.draw(p, box, win, block)
	}
}

// Active reports whether the current window paints a Wallpaper this frame. It
// is used to suppress the window material while the image is visible.
func Active() bool {
	return current != nil && current.active()
}

// Muted runs build with every nested Surface returning its plain base, for a
// moving copy whose outermost element paints the stationary crop with Mask.
func Muted(build func()) {
	muteDepth++
	defer func() { muteDepth-- }()
	build()
}
