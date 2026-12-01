package wallpaper

// Video-mode tests: one window-root ui.Video element over transparent
// participating surfaces, driven through an injected decoder-backed player.
// No system media framework is opened.

import (
	"errors"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
	vid "github.com/egoist/mygo/ui/video"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// videoTestSource is a renderer Source with a mutable block and a media table.
type videoTestSource struct {
	mu        sync.Mutex
	block     domainpreferences.Wallpaper
	overrides map[model.HostID]domainpreferences.Wallpaper
	media     map[string]videoTestMedia
	allowed   bool
	epoch     uint64
}

type videoTestMedia struct {
	info MediaInfo
	path string
}

func newVideoTestSource(t *testing.T, allowed bool) *videoTestSource {
	t.Helper()
	return &videoTestSource{
		overrides: make(map[model.HostID]domainpreferences.Wallpaper),
		media:     make(map[string]videoTestMedia),
		allowed:   allowed,
	}
}

func (s *videoTestSource) Global() domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.block
}

func (s *videoTestSource) Effective(host model.HostID) domainpreferences.Wallpaper {
	s.mu.Lock()
	defer s.mu.Unlock()
	if block, ok := s.overrides[host]; ok {
		return block
	}
	return s.block
}

func (s *videoTestSource) Info(name string) (MediaInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	media, ok := s.media[name]
	return media.info, ok
}

func (s *videoTestSource) Path(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.media[name].path
}

func (s *videoTestSource) Epoch() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

func (s *videoTestSource) VideoAllowed() bool { return s.allowed }

func (s *videoTestSource) set(block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.block = block
}

func (s *videoTestSource) setOverride(host model.HostID, block domainpreferences.Wallpaper) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overrides[host] = block
}

// addVideo registers one stored video name and a file path for the opener.
func (s *videoTestSource) addVideo(t *testing.T, name string, width, height int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("stored video"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.media[name] = videoTestMedia{
		info: MediaInfo{Kind: MediaVideo, Width: width, Height: height,
			Frames: 30, Duration: 2e9, FPS: 30, Pixels: int64(width) * int64(height)},
		path: path,
	}
	s.mu.Unlock()
}

// fakeVideoPlayer wraps a decoder-backed ui.VideoPlayer, which a test can hold
// unready, and counts the playback calls the window makes.
type fakeVideoPlayer struct {
	player *ui.VideoPlayer
	// ready forces readiness independently of the element build, for tests
	// that are not about MyGo's advance. afterBuild models MyGo instead: the
	// player has no picture (Ready false, Size 0×0) until Element has built
	// its ui.Video readyAfter times, which is what lets the engine advance.
	// errAfterBuild is set by that same first build, modeling an asynchronous
	// decode failure.
	ready         bool
	afterBuild    bool
	readyAfter    int
	built         bool
	errAfterBuild error
	err           error

	mu            sync.Mutex
	plays         int
	pauses        int
	closes        int
	elementBuilds int
	muted         bool
	loop          bool
}

func newFakeVideoPlayer(t *testing.T, width, height int, fill color.RGBA) *fakeVideoPlayer {
	t.Helper()
	frames := []color.RGBA{fill, fill}
	data := encodeTestGIF(t, width, height, frames, []int{10, 10})
	decoder, err := ui.NewGIFDecoder(data)
	if err != nil {
		t.Fatal(err)
	}
	player, err := ui.NewVideoPlayer(decoder)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(player.Close)
	return &fakeVideoPlayer{player: player, ready: true}
}

func (p *fakeVideoPlayer) Ready() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.afterBuild {
		need := p.readyAfter
		if need < 1 {
			need = 1
		}
		return p.built && p.elementBuilds >= need
	}
	return p.ready
}

// allowReady makes an afterBuild player ready after one more evaluation,
// without bypassing the element build that models MyGo.
func (p *fakeVideoPlayer) allowReady() {
	p.mu.Lock()
	p.readyAfter = 1
	p.mu.Unlock()
}

func (p *fakeVideoPlayer) Size() (int, int) {
	if !p.Ready() {
		return 0, 0
	}
	return p.player.Size()
}

func (p *fakeVideoPlayer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *fakeVideoPlayer) Play() {
	p.mu.Lock()
	p.plays++
	p.mu.Unlock()
	p.player.Play()
}

func (p *fakeVideoPlayer) Pause() {
	p.mu.Lock()
	p.pauses++
	p.mu.Unlock()
	p.player.Pause()
}

func (p *fakeVideoPlayer) SetMuted(muted bool) {
	p.mu.Lock()
	p.muted = muted
	p.mu.Unlock()
	p.player.SetMuted(muted)
}

func (p *fakeVideoPlayer) SetLoop(loop bool) {
	p.mu.Lock()
	p.loop = loop
	p.mu.Unlock()
	p.player.SetLoop(loop)
}

func (p *fakeVideoPlayer) Close() {
	p.mu.Lock()
	p.closes++
	p.mu.Unlock()
	p.player.Close()
}

func (p *fakeVideoPlayer) Element() *ui.VideoPlayer {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.built = true
	p.elementBuilds++
	if p.errAfterBuild != nil {
		p.err = p.errAfterBuild
		p.errAfterBuild = nil
	}
	return p.player
}

func (p *fakeVideoPlayer) counts() (plays, pauses, closes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.plays, p.pauses, p.closes
}

func (p *fakeVideoPlayer) builds() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.elementBuilds
}

// videoOpener is the injected player seam: it answers by path and records the
// paths the window asked for.
type videoOpener struct {
	mu      sync.Mutex
	players map[string]VideoPlayer
	err     error
	opened  []string
}

func (o *videoOpener) open(path string) (VideoPlayer, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.opened = append(o.opened, path)
	if o.err != nil {
		return nil, o.err
	}
	if player, ok := o.players[path]; ok {
		return player, nil
	}
	return nil, errors.New("no fixture player for " + path)
}

func (o *videoOpener) openCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.opened)
}

// videoSurfaceRecord is what the harness view saw: the colors Surface and
// Mask returned, whether they carried a draw callback, and the theme base.
type videoSurfaceRecord struct {
	surfaceBG   ui.Color
	surfaceDraw bool
	maskBG      ui.Color
	maskDraw    bool
	themeBG     ui.Color
	active      bool
}

// newVideoHarness renders one window over source. The view is one
// participating surface filling the window, so a transparent surface reveals
// the root theme background.
func newVideoHarness(t *testing.T, source *videoTestSource, opts Options,
	windowOptions WindowOptions) (*ui.Tester, *Manager, *Window, *videoSurfaceRecord) {
	t.Helper()
	manager := NewManager(source, opts)
	window := manager.Window("video-test", windowOptions)
	t.Cleanup(func() { manager.CloseWindow("video-test") })
	record := &videoSurfaceRecord{}
	tester := ui.NewTester(window.Frame(func(c *ui.Context) {
		base := ui.RGB(9, 9, 9)
		record.themeBG = c.Theme().Background
		record.active = Active()
		surfaceBG, draw := Surface(c, base)
		record.surfaceBG, record.surfaceDraw = surfaceBG, draw != nil
		maskBG, maskDraw := Mask(c, base)
		record.maskBG, record.maskDraw = maskBG, maskDraw != nil
		element := ui.Box(c).Fill().Background(record.surfaceBG)
		if draw != nil {
			element.Draw(draw)
		}
	}), 40, 30)
	return tester, manager, window, record
}

func (r *videoSurfaceRecord) themePixel() color.RGBA {
	return color.RGBA{R: r.themeBG.R, G: r.themeBG.G, B: r.themeBG.B, A: r.themeBG.A}
}

// videoBlock is the default video display block.
func videoBlock(name string) domainpreferences.Wallpaper {
	return domainpreferences.Wallpaper{
		File: name, Opacity: 1,
		Fill:   domainpreferences.WallpaperFillScale,
		Anchor: domainpreferences.WallpaperAnchorCenter,
	}
}

// TestVideoWindowUsesTransparentSurfacesAndThemeBase covers the composition
// mode: every participating surface is transparent with no draw, masks paint
// the theme background, and the root theme background shows until the player
// has a picture.
func TestVideoWindowUsesTransparentSurfacesAndThemeBase(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("1", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	player := newFakeVideoPlayer(t, 16, 8, color.RGBA{R: 200, A: 255})
	player.ready = false
	opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
	source.set(videoBlock(name))

	tester, _, window, record := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})
	tester.Frame()

	if window.mode != modeVideo {
		t.Fatalf("mode = %v, want video while the player loads", window.mode)
	}
	if record.surfaceBG != ui.Transparent || record.surfaceDraw {
		t.Fatalf("Surface = %v draw=%v, want Transparent with no draw", record.surfaceBG, record.surfaceDraw)
	}
	if record.maskBG != record.themeBG || record.maskDraw {
		t.Fatalf("Mask = %v draw=%v, want the theme background %v with no draw",
			record.maskBG, record.maskDraw, record.themeBG)
	}
	if !record.active {
		t.Fatal("Active() is false in video mode")
	}
	assertPixel(t, tester.Image(), 0, 0, record.themePixel(), "the video-loading base")
	if window.element.valid {
		t.Fatal("the element is built before the player is ready")
	}
	if opener.openCount() != 1 {
		t.Fatalf("opened %d players, want 1", opener.openCount())
	}
	if !player.muted || !player.loop {
		t.Fatalf("player muted=%v loop=%v, want both set", player.muted, player.loop)
	}
}

// TestVideoHostOverrideResolvesItsOwnVideo checks the window resolves the
// effective block before opening a player: a Host override naming a video
// plays that video, and focusing a Host without one returns to the global
// video.
func TestVideoHostOverrideResolvesItsOwnVideo(t *testing.T) {
	source := newVideoTestSource(t, true)
	globalName := strings.Repeat("g", 64) + ".mp4"
	localName := strings.Repeat("l", 64) + ".mov"
	source.addVideo(t, globalName, 16, 8)
	source.addVideo(t, localName, 8, 16)
	globalPlayer := newFakeVideoPlayer(t, 16, 8, color.RGBA{R: 200, A: 255})
	localPlayer := newFakeVideoPlayer(t, 8, 16, color.RGBA{G: 200, A: 255})
	opener := &videoOpener{players: map[string]VideoPlayer{
		source.Path(globalName): globalPlayer,
		source.Path(localName):  localPlayer,
	}}
	source.set(videoBlock(globalName))
	source.setOverride("host-1", videoBlock(localName))
	host := model.HostID("host-1")

	tester, _, window, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open},
		WindowOptions{Host: func() (model.HostID, bool) { return host, true }})
	tester.Frame()

	if window.mode != modeVideo || window.kind != MediaVideo {
		t.Fatalf("mode=%v kind=%v, want video", window.mode, window.kind)
	}
	if window.video == nil || window.video.name != localName {
		t.Fatalf("committed video = %+v, want the Host override %q", window.video, localName)
	}
	if len(opener.opened) != 1 || opener.opened[0] != source.Path(localName) {
		t.Fatalf("opened %v, want only the Host override path", opener.opened)
	}

	// Focusing a Host without an override resolves the global block, and the
	// Host's player is closed once the global one is playing.
	host = "host-2"
	tester.Frame()
	if window.video == nil || window.video.name != globalName {
		t.Fatalf("committed video = %+v, want the global %q", window.video, globalName)
	}
	if _, _, closes := localPlayer.counts(); closes != 1 {
		t.Fatalf("the Host player closed %d times, want 1", closes)
	}
}

// TestVideoWindowElementState checks the built element's fit, position,
// scale, origin, and opacity for Scale and Plain anchors and flips.
func TestVideoWindowElementState(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("2", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	player := newFakeVideoPlayer(t, 16, 8, color.RGBA{G: 180, A: 255})
	opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
	block := videoBlock(name)
	source.set(block)
	tester, _, window, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})

	if !window.element.valid {
		t.Fatal("the element is not built for a ready player")
	}
	element := window.element
	if element.fit != ui.Cover || element.posX != 0.5 || element.posY != 0.5 ||
		element.scaleX != 1 || element.scaleY != 1 ||
		element.originX != 0.5 || element.originY != 0.5 || element.opacity != 1 {
		t.Fatalf("center Scale element = %+v", element)
	}
	if element.player != player.Element() {
		t.Fatal("the element shows another player")
	}

	steps := []struct {
		name   string
		edit   func(*domainpreferences.Wallpaper)
		want   func(videoElementState) bool
		detail string
	}{
		{"top left anchor", func(b *domainpreferences.Wallpaper) {
			b.Anchor = domainpreferences.WallpaperAnchorTopLeft
		}, func(e videoElementState) bool { return e.posX == 0 && e.posY == 0 }, "anchor at 0,0"},
		{"flip horizontal mirrors the anchor", func(b *domainpreferences.Wallpaper) {
			b.Anchor = domainpreferences.WallpaperAnchorTopLeft
			b.FlipH = true
		}, func(e videoElementState) bool {
			return e.posX == 1 && e.posY == 0 && e.scaleX == -1 && e.scaleY == 1 &&
				e.originX == 0.5 && e.originY == 0.5
		}, "anchor and centre mirrored"},
		{"flip vertical mirrors the anchor", func(b *domainpreferences.Wallpaper) {
			b.Anchor = domainpreferences.WallpaperAnchorTopLeft
			b.FlipV = true
		}, func(e videoElementState) bool {
			return e.posX == 0 && e.posY == 1 && e.scaleX == 1 && e.scaleY == -1
		}, "anchor and centre mirrored vertically"},
		{"plain keeps the anchor and origin", func(b *domainpreferences.Wallpaper) {
			b.Fill = domainpreferences.WallpaperFillPlain
			b.Anchor = domainpreferences.WallpaperAnchorLeft
			b.FlipH = true
			b.FlipV = false
		}, func(e videoElementState) bool {
			// 0 + (0.5-0)*16/40 = 0.2.
			return e.fit == ui.NaturalSize && e.posX == 0 && e.posY == 0.5 &&
				e.scaleX == -1 && mathClose(float64(e.originX), 0.2)
		}, "natural size about the picture's centre"},
		{"plain vertical flip", func(b *domainpreferences.Wallpaper) {
			b.Fill = domainpreferences.WallpaperFillPlain
			b.Anchor = domainpreferences.WallpaperAnchorTop
			b.FlipH = false
			b.FlipV = true
		}, func(e videoElementState) bool {
			// 0 + (0.5-0)*8/30 ≈ 0.1333; the picture is 8 DIPs tall in a 30 DIP window.
			return e.fit == ui.NaturalSize && e.posY == 0 &&
				e.scaleY == -1 && mathClose(float64(e.originY), 4.0/30.0)
		}, "natural size about the picture's centre vertically"},
		{"tile renders as cover", func(b *domainpreferences.Wallpaper) {
			b.Fill = domainpreferences.WallpaperFillTile
			b.Anchor = domainpreferences.WallpaperAnchorBottomRight
		}, func(e videoElementState) bool {
			return e.fit == ui.Cover && e.posX == 1 && e.posY == 1
		}, "Tile is drawn as Scale"},
		{"opacity", func(b *domainpreferences.Wallpaper) { b.Opacity = 0.4 }, func(e videoElementState) bool {
			return mathClose(float64(e.opacity), 0.4)
		}, "element opacity"},
	}
	for _, step := range steps {
		block = videoBlock(name)
		step.edit(&block)
		source.set(block)
		tester.Frame()
		if !window.element.valid {
			t.Fatalf("%s: the element disappeared", step.name)
		}
		if !step.want(window.element) {
			t.Fatalf("%s: %s in %+v", step.name, step.detail, window.element)
		}
	}
}

func mathClose(got, want float64) bool {
	return got > want-1e-6 && got < want+1e-6
}

// TestVideoWindowWaitsForReady builds the element only once the player is
// ready with a non-zero picture.
func TestVideoWindowWaitsForReady(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("3", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	player := newFakeVideoPlayer(t, 16, 8, color.RGBA{B: 220, A: 255})
	player.ready = false
	opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
	source.set(videoBlock(name))
	tester, _, window, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})

	tester.Frame()
	if window.element.valid {
		t.Fatal("an unready player produced an element")
	}
	player.ready = true
	tester.Frame()
	if !window.element.valid || window.element.player != player.Element() {
		t.Fatal("the ready player did not produce its element")
	}
	assertPixel(t, tester.Image(), 20, 15, color.RGBA{B: 220, A: 255}, "the video covers the window")
	if opener.openCount() != 1 {
		t.Fatalf("the loading player was reopened %d times", opener.openCount())
	}
}

// TestVideoWindowBuildsThePendingPlayerInvisibly models MyGo's system player:
// it has no picture until its ui.Video has built and advanced the engine. The
// loading player's element must be in the slot from the first frame, invisible,
// so Ready can flip; the visible element appears only after adoption on the
// next frame.
func TestVideoWindowBuildsThePendingPlayerInvisibly(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("7", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	player := newFakeVideoPlayer(t, 16, 8, color.RGBA{B: 220, A: 255})
	player.afterBuild = true
	player.readyAfter = 1000 // hold it loading while the test inspects the slot
	opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
	source.set(videoBlock(name))

	tester, _, window, record := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})
	tester.Frame()
	if window.pending == nil || window.pending.player != player {
		t.Fatal("the loading player is not pending")
	}
	if player.builds() == 0 {
		t.Fatal("the loading player's ui.Video was not built, so MyGo can never advance it to Ready")
	}
	if window.video != nil || window.element.valid {
		t.Fatal("an unready player produced a visible element")
	}
	assertPixel(t, tester.Image(), 20, 15, record.themePixel(), "the transparent loading element")

	player.allowReady()
	tester.Frame()
	if window.video == nil || window.video.player != player || window.pending != nil {
		t.Fatal("the player that became ready was not adopted")
	}
	if !window.element.valid {
		t.Fatal("the adopted player has no visible element")
	}
	assertPixel(t, tester.Image(), 20, 15, color.RGBA{B: 220, A: 255}, "the adopted video")
}

// TestVideoWindowObservesAnAsyncPlayerError lets the built loading element set
// the player's error, as MyGo's advance does. The next frame sees it and falls
// back to the base with the inline reason instead of waiting for Ready forever.
func TestVideoWindowObservesAnAsyncPlayerError(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("8", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	player := newFakeVideoPlayer(t, 16, 8, color.RGBA{R: 200, A: 255})
	player.afterBuild = true
	player.errAfterBuild = errors.New("decode failed")
	opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
	source.set(videoBlock(name))

	tester, manager, window, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})
	tester.Frame()
	if player.builds() == 0 {
		t.Fatal("the loading player's ui.Video was not built, so its error is never observed")
	}
	tester.Frame()
	if window.pending != nil || window.video != nil || window.mode != modeOff {
		t.Fatal("the failed player did not fall back to the base")
	}
	if got := manager.Problem(name); got != ProblemCorrupt {
		t.Fatalf("Problem = %q, want corrupt", got)
	}
	assertPixel(t, tester.Image(), 20, 15, color.RGBA{R: 9, G: 9, B: 9, A: 255}, "the base after the async failure")
}

// TestVideoWindowSwapKeepsTheOldPlayerUntilReady changes the block to a second
// video: the first keeps painting until the replacement is ready, then the
// window adopts it and closes the old one.
func TestVideoWindowSwapKeepsTheOldPlayerUntilReady(t *testing.T) {
	source := newVideoTestSource(t, true)
	firstName := strings.Repeat("4", 64) + ".mp4"
	secondName := strings.Repeat("5", 64) + ".mp4"
	source.addVideo(t, firstName, 16, 8)
	source.addVideo(t, secondName, 16, 8)
	first := newFakeVideoPlayer(t, 16, 8, color.RGBA{R: 220, A: 255})
	second := newFakeVideoPlayer(t, 16, 8, color.RGBA{G: 180, A: 255})
	second.afterBuild = true
	second.readyAfter = 1000 // keep the swap loading until the old element is checked
	opener := &videoOpener{players: map[string]VideoPlayer{
		source.Path(firstName):  first,
		source.Path(secondName): second,
	}}
	source.set(videoBlock(firstName))
	tester, _, window, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})

	tester.Frame()
	if window.video == nil || window.video.player != first {
		t.Fatal("the first video did not commit")
	}

	source.set(videoBlock(secondName))
	tester.Frame()
	if window.video == nil || window.video.player != first {
		t.Fatal("the old video was dropped while the new player loaded")
	}
	if window.pending == nil || window.pending.player != second {
		t.Fatal("the replacement player was not opened")
	}
	if window.element.player != first.Element() {
		t.Fatal("the element no longer shows the old video")
	}
	assertPixel(t, tester.Image(), 20, 15, color.RGBA{R: 220, A: 255}, "the old video while the replacement loads")
	if second.builds() == 0 {
		t.Fatal("the replacement's ui.Video was not built, so MyGo can never advance it to Ready")
	}
	if _, _, closes := first.counts(); closes != 0 {
		t.Fatal("the old player was closed before the new one was ready")
	}

	second.allowReady()
	tester.Frame()
	if window.video == nil || window.video.player != second {
		t.Fatal("the ready replacement was not adopted")
	}
	if window.pending != nil {
		t.Fatal("the adopted replacement is still pending")
	}
	if _, _, closes := first.counts(); closes != 1 {
		t.Fatalf("the old player was closed %d times, want 1", closes)
	}
	if window.element.player != second.player {
		t.Fatal("the element does not show the adopted player")
	}
}

// TestVideoWindowPlaysAndPausesOnChanges covers the playback policy: play on
// commit and pause only when the shared pause state flips, never once per
// frame.
func TestVideoWindowPlaysAndPausesOnChanges(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("6", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	player := newFakeVideoPlayer(t, 16, 8, color.RGBA{R: 180, G: 40, A: 255})
	opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
	source.set(videoBlock(name))
	tester, manager, _, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})

	tester.Frame()
	if plays, pauses, _ := player.counts(); plays != 1 || pauses != 0 {
		t.Fatalf("initial playback = %d plays, %d pauses, want 1 and 0", plays, pauses)
	}
	tester.Frame()
	if plays, pauses, _ := player.counts(); plays != 1 || pauses != 0 {
		t.Fatalf("a steady frame changed playback: %d plays, %d pauses", plays, pauses)
	}

	tester.SetWindowActive(false)
	tester.Frame()
	if plays, pauses, _ := player.counts(); pauses != 1 || plays != 1 {
		t.Fatalf("inactive window = %d plays, %d pauses", plays, pauses)
	}
	tester.Frame()
	if _, pauses, _ := player.counts(); pauses != 1 {
		t.Fatalf("a steady inactive frame paused again: %d pauses", pauses)
	}
	tester.SetWindowActive(true)
	tester.Frame()
	if plays, pauses, _ := player.counts(); plays != 2 || pauses != 1 {
		t.Fatalf("reactivated window = %d plays, %d pauses", plays, pauses)
	}

	tester.SetWindowHidden(true)
	tester.Frame()
	if _, pauses, _ := player.counts(); pauses != 2 {
		t.Fatalf("hidden window did not pause: %d pauses", pauses)
	}
	tester.SetWindowHidden(false)
	tester.Frame()
	if plays, _, _ := player.counts(); plays != 3 {
		t.Fatalf("shown window did not resume: %d plays", plays)
	}

	manager.SetSuspended(true)
	tester.Frame()
	if _, pauses, _ := player.counts(); pauses != 3 {
		t.Fatalf("suspended system did not pause: %d pauses", pauses)
	}
	manager.SetSuspended(false)
	tester.Frame()
	if plays, _, _ := player.counts(); plays != 4 {
		t.Fatalf("resumed system did not play: %d plays", plays)
	}

	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	tester.Frame()
	if _, pauses, _ := player.counts(); pauses != 4 {
		t.Fatalf("Reduce Motion did not hold the video: %d pauses", pauses)
	}
	tester.SetPreferences(ui.Preferences{})
	tester.Frame()
	if plays, _, _ := player.counts(); plays != 5 {
		t.Fatalf("clearing Reduce Motion did not resume: %d plays", plays)
	}
}

// TestVideoWindowHoldsForLowPowerAndPhoneBackground covers the two external
// pause providers.
func TestVideoWindowHoldsForLowPowerAndPhoneBackground(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{{
		name: "low power",
		opts: Options{LowPower: func() bool { return true }},
	}, {
		name: "phone background",
		opts: Options{},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			source := newVideoTestSource(t, true)
			name := strings.Repeat("7", 64) + ".mp4"
			source.addVideo(t, name, 16, 8)
			player := newFakeVideoPlayer(t, 16, 8, color.RGBA{R: 100, A: 255})
			opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
			source.set(videoBlock(name))
			opts := tc.opts
			opts.OpenVideo = opener.open
			windowOptions := WindowOptions{}
			if tc.name == "phone background" {
				windowOptions.Paused = func() bool { return true }
			}
			tester, _, _, _ := newVideoHarness(t, source, opts, windowOptions)
			tester.Frame()
			if plays, pauses, _ := player.counts(); pauses != 1 || plays != 0 {
				t.Fatalf("%s: %d plays, %d pauses, want a hold", tc.name, plays, pauses)
			}
		})
	}
}

// TestVideoWindowFallsBackOnErrors covers an unsupported system, any other
// open error, and a player that fails before its first picture.
func TestVideoWindowFallsBackOnErrors(t *testing.T) {
	tests := []struct {
		name    string
		opener  *videoOpener
		problem Problem
	}{
		{name: "unsupported system", opener: &videoOpener{err: vid.ErrUnsupported}, problem: ProblemVideoUnsupported},
		{name: "open failure", opener: &videoOpener{err: errors.New("cannot open")}, problem: ProblemRead},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := newVideoTestSource(t, true)
			name := strings.Repeat("8", 64) + ".mp4"
			source.addVideo(t, name, 16, 8)
			source.set(videoBlock(name))
			tester, manager, window, record := newVideoHarness(t, source, Options{OpenVideo: tc.opener.open}, WindowOptions{})
			tester.Frame()
			if window.mode != modeOff || window.element.valid {
				t.Fatalf("mode = %v element=%v, want base only", window.mode, window.element.valid)
			}
			if record.surfaceBG != ui.RGB(9, 9, 9) || record.surfaceDraw {
				t.Fatalf("a failed video did not fall back to the plain base: %v draw=%v",
					record.surfaceBG, record.surfaceDraw)
			}
			if got := manager.Problem(name); got != tc.problem {
				t.Fatalf("Problem = %q, want %q", got, tc.problem)
			}
		})
	}

	t.Run("player error before the first picture", func(t *testing.T) {
		source := newVideoTestSource(t, true)
		name := strings.Repeat("9", 64) + ".mp4"
		source.addVideo(t, name, 16, 8)
		player := newFakeVideoPlayer(t, 16, 8, color.RGBA{A: 255})
		player.ready = false
		player.err = errors.New("bad sample table")
		opener := &videoOpener{players: map[string]VideoPlayer{source.Path(name): player}}
		source.set(videoBlock(name))
		tester, manager, window, _ := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})
		tester.Frame()
		if window.mode != modeOff {
			t.Fatalf("mode = %v, want base only", window.mode)
		}
		if got := manager.Problem(name); got != ProblemCorrupt {
			t.Fatalf("Problem = %q, want corrupt", got)
		}
	})
}

// TestPhoneVideoNeverOpensAPlayer proves a build without video support renders
// the plain base, records the unsupported reason, and never opens a player.
func TestPhoneVideoNeverOpensAPlayer(t *testing.T) {
	source := newVideoTestSource(t, false)
	name := strings.Repeat("a", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	source.set(videoBlock(name))
	opener := &videoOpener{players: map[string]VideoPlayer{}}
	tester, manager, window, record := newVideoHarness(t, source, Options{OpenVideo: opener.open}, WindowOptions{})
	tester.Frame()
	if opener.openCount() != 0 {
		t.Fatalf("phone opened %d video players", opener.openCount())
	}
	if window.mode != modeOff || window.element.valid {
		t.Fatalf("phone mode = %v element=%v, want base only", window.mode, window.element.valid)
	}
	if record.surfaceBG != ui.RGB(9, 9, 9) || record.surfaceDraw {
		t.Fatalf("phone surface = %v draw=%v, want the plain base", record.surfaceBG, record.surfaceDraw)
	}
	if got := manager.Problem(name); got != ProblemVideoUnsupported {
		t.Fatalf("Problem = %q, want video unsupported", got)
	}
}

// TestVideoPreviewIsNilAndDoesNotDecode covers the thumbnail's video badge
// data: the manager exposes no bitmap and starts no decode for a video.
func TestVideoPreviewIsNilAndDoesNotDecode(t *testing.T) {
	source := newVideoTestSource(t, true)
	name := strings.Repeat("b", 64) + ".mp4"
	source.addVideo(t, name, 16, 8)
	manager := NewManager(source, Options{})
	if preview := manager.Preview(name); preview != nil {
		t.Fatal("a video produced a preview bitmap")
	}
	if decodes := manager.Decodes(); decodes != 0 {
		t.Fatalf("video preview started %d decodes", decodes)
	}
}
