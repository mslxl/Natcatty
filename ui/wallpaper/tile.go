package wallpaper

import (
	"image"
	"image/draw"
	"math"
	"sync"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// tileKey identifies one precomposed tile. The device size and the display
// scale are both part of it: the same device size at another scale tiles
// differently, so the scale cannot be folded into the size. The file name is
// content-addressed, so it also identifies the source pixels. The anchor and
// opacity are absent on purpose: they are draw-time and never rebuild a tile.
type tileKey struct {
	deviceW, deviceH int
	scale            float32
	file             string
	flipH, flipV     bool
}

// tileKeyFor is the tile identity of block drawn on win at the display's
// scale. The pattern starts at the window origin and is one source pixel per
// DIP.
func tileKeyFor(win ui.Rect, scale float32, block domainpreferences.Wallpaper) tileKey {
	return tileKey{
		deviceW: max(0, int(math.Round(float64(win.W*scale)))),
		deviceH: max(0, int(math.Round(float64(win.H*scale)))),
		scale:   scale,
		file:    block.File,
		flipH:   block.FlipH,
		flipV:   block.FlipV,
	}
}

// composeTile repeats source across a device-sized tile. One source pixel is
// one DIP, so at scale 2 it becomes a 2x2 block of device pixels and the
// pattern keeps its on-screen size; flips are baked into the pixels. It runs
// off the UI thread for a window and synchronously for a thumbnail.
func composeTile(source image.Image, key tileKey) *image.RGBA {
	tile := image.NewRGBA(image.Rect(0, 0, max(0, key.deviceW), max(0, key.deviceH)))
	scale := key.scale
	if source == nil || key.deviceW <= 0 || key.deviceH <= 0 || scale <= 0 {
		return tile
	}
	src := tileSourceRGBA(source)
	width, height := src.Rect.Dx(), src.Rect.Dy()
	if width <= 0 || height <= 0 {
		return tile
	}
	row := make([]byte, key.deviceW*4)
	for y := 0; y < key.deviceH; y++ {
		sy := int(float32(y)/scale) % height
		if key.flipV {
			sy = height - 1 - sy
		}
		for x := 0; x < key.deviceW; x++ {
			sx := int(float32(x)/scale) % width
			if key.flipH {
				sx = width - 1 - sx
			}
			offset := src.PixOffset(sx, sy)
			copy(row[x*4:x*4+4], src.Pix[offset:offset+4])
		}
		copy(tile.Pix[y*tile.Stride:y*tile.Stride+key.deviceW*4], row)
	}
	return tile
}

// tileSourceRGBA returns source as an RGBA image with a zero origin, without
// copying the common already-RGBA case.
func tileSourceRGBA(source image.Image) *image.RGBA {
	if rgba, ok := source.(*image.RGBA); ok &&
		rgba.Rect.Min == (image.Point{}) && rgba.Stride == 4*rgba.Rect.Dx() {
		return rgba
	}
	bounds := source.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(rgba, rgba.Bounds(), source, bounds.Min, draw.Src)
	return rgba
}

// tileState is one window's tile: the adopted bitmap and its key, the key the
// latest paint asked for, and the single in-flight or finished build awaiting
// adoption. Adoption happens in begin, on the UI thread; mu guards the build
// handoff from the compose goroutine.
type tileState struct {
	key    tileKey
	bitmap *ui.Bitmap

	requested    tileKey
	requestedSet bool

	building   bool
	pending    *image.RGBA
	pendingKey tileKey

	mu sync.Mutex
}

// drawTile paints the precomposed window tile into box. The first paint for a
// key requests the build and draws the base only; the next build adopts it.
// The anchor is ignored: the pattern starts at the window origin.
func (w *Window) drawTile(p *ui.Painter, box, win ui.Rect, block domainpreferences.Wallpaper) {
	if box.W <= 0 || box.H <= 0 || win.W <= 0 || win.H <= 0 || block.Opacity <= 0 {
		return
	}
	scale := p.Scale()
	key := tileKeyFor(win, scale, block)
	w.tile.requested, w.tile.requestedSet = key, true
	if w.tile.bitmap != nil && w.tile.key == key {
		opts := ui.ImageOptions{Tint: ui.RGBA(255, 255, 255, clampOpacity(block.Opacity))}
		p.Clip(box, 0, func() {
			p.ImageRegion(w.tile.bitmap, ui.Rect{}, win, opts)
		})
		return
	}
	w.requestTile(key)
}

// requestTile starts one off-thread build for key unless one is running or a
// finished build is already waiting. A result is adopted by begin, so a stale
// build for a size or file the window left is discarded without a draw.
func (w *Window) requestTile(key tileKey) {
	if key.deviceW <= 0 || key.deviceH <= 0 || key.scale <= 0 {
		return
	}
	w.tile.mu.Lock()
	if w.tile.building || (w.tile.pending != nil && w.tile.pendingKey == key) {
		w.tile.mu.Unlock()
		return
	}
	source := w.manager.tileSource(key.file)
	if source == nil {
		w.tile.mu.Unlock()
		return
	}
	w.tile.building = true
	w.tile.mu.Unlock()

	w.manager.noteTileBuild()
	go func() {
		tile := composeTile(source, key)
		w.tile.mu.Lock()
		w.tile.building = false
		w.tile.pending = tile
		w.tile.pendingKey = key
		w.tile.mu.Unlock()
		if w.manager.opts.Notify != nil {
			w.manager.opts.Notify()
		}
	}()
}

// adoptTile uploads a finished build when it still matches the key the last
// paint asked for. It runs in begin, on the UI thread, so the raster state is
// touched there only; a build for a key the window left is dropped.
func (w *Window) adoptTile() {
	w.tile.mu.Lock()
	pending, key := w.tile.pending, w.tile.pendingKey
	w.tile.pending, w.tile.pendingKey = nil, tileKey{}
	w.tile.mu.Unlock()
	if pending == nil {
		return
	}
	if !w.tile.requestedSet || key != w.tile.requested || key.file != w.block.File {
		return
	}
	if w.tile.bitmap != nil && w.tile.key == key {
		return
	}
	w.tile.key = key
	w.tile.bitmap = ui.NewBitmap(pending)
	w.manager.noteUpload()
}

// dropTileForOtherFile forgets an adopted tile when the window shows another
// file; the next Tile frame builds for the new one.
func (w *Window) dropTileForOtherFile() {
	if w.tile.bitmap != nil && w.tile.key.file != w.block.File {
		w.tile.key = tileKey{}
		w.tile.bitmap = nil
	}
}

// PreviewTile composes the controls' thumbnail tile synchronously from the
// same decoded still Surface draws, and caches it by device size, file, and
// flips. The thumbnail is tiny, so the build runs on the UI thread in the
// paint callback; later frames reuse the bitmap.
func (m *Manager) PreviewTile(name string, deviceW, deviceH int, scale float32, flipH, flipV bool) *ui.Bitmap {
	if name == "" || deviceW <= 0 || deviceH <= 0 || scale <= 0 {
		return nil
	}
	key := tileKey{deviceW: deviceW, deviceH: deviceH, scale: scale, file: name, flipH: flipH, flipV: flipV}
	m.mu.Lock()
	if m.previewTile != nil && m.previewTileKey == key {
		bitmap := m.previewTile
		m.mu.Unlock()
		return bitmap
	}
	var source image.Image
	if entry := m.materials[name]; entry != nil {
		source = entry.source
	}
	m.mu.Unlock()
	if source == nil {
		return nil
	}
	bitmap := ui.NewBitmap(composeTile(source, key))
	m.noteTileBuild()
	m.noteUpload()
	m.mu.Lock()
	m.previewTile, m.previewTileKey = bitmap, key
	m.mu.Unlock()
	return bitmap
}
