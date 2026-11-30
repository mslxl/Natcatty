package wallpaper

import (
	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// DrawPreview paints a still Wallpaper into box as if box were the window,
// for the shared controls' thumbnail. It is the same geometry Surface uses, so
// the thumbnail shows the fill, anchor, flips, and real opacity that the
// workspace will. Tile has its own precomposed thumbnail tile.
func DrawPreview(p *ui.Painter, box ui.Rect, bitmap *ui.Bitmap, block domainpreferences.Wallpaper) {
	drawStill(p, box, box, bitmap, block)
}

// DrawPreviewTile paints a precomposed thumbnail tile, which already bakes the
// flips, across box at the block's real opacity.
func DrawPreviewTile(p *ui.Painter, box ui.Rect, tile *ui.Bitmap, opacity float64) {
	if tile == nil || box.W <= 0 || box.H <= 0 || opacity <= 0 {
		return
	}
	opts := ui.ImageOptions{Tint: ui.RGBA(255, 255, 255, clampOpacity(opacity))}
	p.Clip(box, 0, func() {
		p.ImageRegion(tile, ui.Rect{}, box, opts)
	})
}
