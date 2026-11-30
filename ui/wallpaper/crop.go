package wallpaper

import (
	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// drawStill paints one still Wallpaper into box, a surface box in window
// coordinates, anchored to win, the window content rect. Allocation happens
// only at geometry time; the bitmap is never resampled or copied.
func drawStill(p *ui.Painter, box, win ui.Rect, bitmap *ui.Bitmap, block domainpreferences.Wallpaper) {
	if bitmap == nil || box.W <= 0 || box.H <= 0 || win.W <= 0 || win.H <= 0 || block.Opacity <= 0 {
		return
	}
	imageW, imageH := bitmap.Size()
	src, dst, opts, ok := crop(win, box, imageW, imageH, block.Fill, block.Anchor, block.FlipH, block.FlipV)
	if !ok {
		return
	}
	opts.Tint = ui.RGBA(255, 255, 255, clampOpacity(block.Opacity))
	p.Clip(box, 0, func() {
		p.ImageRegion(bitmap, src, dst, opts)
	})
}

// crop maps box, part of the window, to the part of a still image it shows.
// The mapping is a pure function of window coordinates, which is what keeps
// the image fixed while content scrolls and moves over it.
//
// Scale covers the window and crops the overflow; Plain draws one source pixel
// per DIP at the anchor. This slice renders Tile as Scale: the precomposed
// tile is a later slice's draw path, and no control offers Tile yet.
func crop(win, box ui.Rect, imageW, imageH int, fill string, anchor int, flipH, flipV bool) (src, dst ui.Rect, opts ui.ImageOptions, ok bool) {
	if imageW <= 0 || imageH <= 0 || win.W <= 0 || win.H <= 0 {
		return src, dst, opts, false
	}
	ax, ay := anchorFractions(anchor)
	scale := float32(1)
	width, height := float32(imageW), float32(imageH)
	if fill != domainpreferences.WallpaperFillPlain {
		scale = max(win.W/float32(imageW), win.H/float32(imageH))
		width, height = float32(imageW)*scale, float32(imageH)*scale
	}
	offsetX := win.X + (win.W-width)*ax
	offsetY := win.Y + (win.H-height)*ay
	dst = intersect(box, ui.Rect{X: offsetX, Y: offsetY, W: width, H: height})
	if dst.W <= 0 || dst.H <= 0 {
		return src, dst, opts, false
	}
	src = ui.Rect{
		X: (dst.X - offsetX) / scale,
		Y: (dst.Y - offsetY) / scale,
		W: dst.W / scale,
		H: dst.H / scale,
	}
	// Flip is applied at draw time: mirror the sampled part about the image's
	// center and let the draw mirror it. Neither copies nor re-uploads.
	if flipH {
		src.X = float32(imageW) - (src.X + src.W)
		opts.FlipX = true
	}
	if flipV {
		src.Y = float32(imageH) - (src.Y + src.H)
		opts.FlipY = true
	}
	return src, dst, opts, true
}

// anchorFractions returns where an anchor sits along each axis, 0, 0.5, or 1.
func anchorFractions(anchor int) (x, y float32) {
	if anchor < domainpreferences.WallpaperAnchorTopLeft || anchor > domainpreferences.WallpaperAnchorBottomRight {
		anchor = domainpreferences.WallpaperAnchorCenter
	}
	return float32(anchor%3) / 2, float32(anchor/3) / 2
}

// intersect returns the overlap of a and b, or the zero rectangle.
func intersect(a, b ui.Rect) ui.Rect {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return ui.Rect{}
	}
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// clampOpacity bounds a normalized block opacity for the draw tint.
func clampOpacity(value float64) float32 {
	return max(0, min(1, float32(value)))
}
