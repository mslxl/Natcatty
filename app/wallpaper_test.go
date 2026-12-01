package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/gen2brain/webp"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appwallpaper "github.com/mslxl/natcatty/application/wallpaper"
	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// wallpaperPreferencesStore is the runtime tests' preferences document: an
// in-memory document whose load and save can be made to fail.
type wallpaperPreferencesStore struct {
	settings domainpreferences.Settings
	loadErr  error
	saveErr  error
}

func (s *wallpaperPreferencesStore) Load(context.Context) (domainpreferences.Settings, error) {
	return s.settings, s.loadErr
}

func (s *wallpaperPreferencesStore) Save(_ context.Context, settings domainpreferences.Settings) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.settings = settings
	return nil
}

// wallpaperHarness is the app runtime over a temporary media directory and an
// in-memory preferences document. The change hook and the import callback are
// wired exactly as the composition root wires them.
type wallpaperHarness struct {
	t        *testing.T
	userData string
	mediaDir string
	store    *wallpaperPreferencesStore
	prefs    *apppreferences.Service
	svc      *appwallpaper.Service
	rt       *wallpaperRuntime
	notify   chan struct{}
	applied  chan struct{}
}

func newWallpaperHarness(t *testing.T, initial domainpreferences.Wallpaper) *wallpaperHarness {
	t.Helper()
	userData := t.TempDir()
	settings := domainpreferences.Defaults()
	settings.Appearance.Wallpaper = initial
	store := &wallpaperPreferencesStore{settings: settings}
	h := &wallpaperHarness{
		t:        t,
		userData: userData,
		mediaDir: filepath.Join(userData, "wallpapers"),
		store:    store,
		notify:   make(chan struct{}, 32),
		applied:  make(chan struct{}, 32),
	}
	prefs := apppreferences.NewService(store)
	if err := prefs.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.prefs = prefs
	h.svc = appwallpaper.NewService(h.mediaDir, appwallpaper.Limits{})
	h.rt = newWallpaperRuntime(h.svc, prefs,
		func(fn func()) {
			fn()
			h.applied <- struct{}{}
		},
		func() {
			select {
			case h.notify <- struct{}{}:
			default:
			}
		})
	// The composition root installs its one hook with SetChangeHook after the
	// runtime exists, so the harness does the same instead of a constructor
	// hook the real app would replace.
	prefs.SetChangeHook(desktopPreferenceHook(h.rt, nil))
	return h
}

// pick installs a fixed picker result.
func (h *wallpaperHarness) pick(path string) {
	h.rt.pick = func() (string, wallpaper.Problem) { return path, wallpaper.ProblemNone }
}

// writeStored places bytes at a canonical stored name.
func (h *wallpaperHarness) writeStored(name string, data []byte) {
	h.t.Helper()
	if err := os.MkdirAll(h.mediaDir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.svc.Path(name), data, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// choose runs Choose for the app-wide block and waits for its inline state to
// settle.
func (h *wallpaperHarness) choose() wallpaper.ViewModel {
	h.t.Helper()
	return h.chooseTarget(wallpaper.Target{})
}

// chooseTarget runs Choose for target and waits for its inline state to
// settle.
func (h *wallpaperHarness) chooseTarget(target wallpaper.Target) wallpaper.ViewModel {
	h.t.Helper()
	h.rt.Choose(target)
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		view := h.rt.View(target)
		if view.State != wallpaper.StateImporting {
			return view
		}
		select {
		case <-h.notify:
		case <-timeout.C:
			h.t.Fatal("the wallpaper import did not settle")
		}
	}
}

// refCount reads a stored media name's reference count.
func (h *wallpaperHarness) refCount(name string) int {
	h.rt.mu.Lock()
	defer h.rt.mu.Unlock()
	return h.rt.refs[name]
}

// requireMedia checks whether a stored name is still on disk.
func (h *wallpaperHarness) requireMedia(name string, want bool) {
	h.t.Helper()
	_, err := os.Stat(h.svc.Path(name))
	if want && err != nil {
		h.t.Fatalf("stored media %q is missing: %v", name, err)
	}
	if !want && err == nil {
		h.t.Fatalf("stored media %q should have been deleted", name)
	}
}

// saveGlobal writes an app-wide block through the preferences service, as the
// Settings window does, and waits for the change hook.
func (h *wallpaperHarness) saveGlobal(edit func(*domainpreferences.Wallpaper)) {
	h.t.Helper()
	err := h.prefs.Update(func(settings *domainpreferences.Settings) {
		edit(&settings.Appearance.Wallpaper)
	})
	if err != nil {
		h.t.Fatalf("save the app-wide Wallpaper: %v", err)
	}
}

// waitApplied waits for a finished import to land on the main thread.
func (h *wallpaperHarness) waitApplied() {
	h.t.Helper()
	select {
	case <-h.applied:
	case <-time.After(5 * time.Second):
		h.t.Fatal("the wallpaper import result was not applied")
	}
}

func wallpaperPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 12, G: 140, B: 220, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func wallpaperStoredName(data []byte, ext string) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "." + ext
}

// wallpaperPNGHeader is the PNG signature and IHDR chunk carrying w and h.
func wallpaperPNGHeader(w, h int) []byte {
	data := make([]byte, 8+12+13)
	copy(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	binary.BigEndian.PutUint32(data[8:], 13)
	copy(data[12:], "IHDR")
	binary.BigEndian.PutUint32(data[16:], uint32(w))
	binary.BigEndian.PutUint32(data[20:], uint32(h))
	return data
}

// wallpaperAPNGHeader is a PNG signature, an IHDR, and an acTL carrying the
// frame count, enough for the import's frame-budget pre-check.
func wallpaperAPNGHeader(w, h, frames int) []byte {
	data := wallpaperPNGHeader(w, h)
	actl := make([]byte, 12+8)
	binary.BigEndian.PutUint32(actl, 8)
	copy(actl[4:], "acTL")
	binary.BigEndian.PutUint32(actl[8:], uint32(frames))
	return append(data, actl...)
}

func writtenWallpaperSource(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func captureWallpaperLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &buffer
}

// TestDesktopPreferenceHookPublishesWallpaperChanges guards the desktop
// wiring that once left open windows on the old media until a restart: the
// composition root installs its full preferences hook with SetChangeHook,
// which replaces the service's constructor hook, so the Wallpaper block must
// be published from desktopPreferenceHook.
func TestDesktopPreferenceHookPublishesWallpaperChanges(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	h.writeStored(firstName, first)
	second := wallpaperPNG(t, 3, 2)
	secondName := wallpaperStoredName(second, "png")
	h.writeStored(secondName, second)

	next := 0
	hook := desktopPreferenceHook(h.rt, func(domainpreferences.Settings) { next++ })
	settings := h.prefs.Settings()
	settings.Appearance.Wallpaper.File = firstName
	hook(settings)
	if next != 1 {
		t.Fatalf("the desktop hook ran its next step %d times, want 1", next)
	}
	if got := h.rt.Global().File; got != firstName {
		t.Fatalf("the runtime drew %q, want the chosen %q", got, firstName)
	}

	// A replacement or a clear reaches the runtime the same way, bumping the
	// epoch so windows describe and load the new media.
	before := h.rt.Epoch()
	h.saveGlobal(func(block *domainpreferences.Wallpaper) { block.File = secondName })
	if got := h.rt.Global().File; got != secondName {
		t.Fatalf("the runtime drew %q, want the replaced %q", got, secondName)
	}
	if h.rt.Epoch() == before {
		t.Fatal("replacing the media did not bump the media epoch")
	}
	h.saveGlobal(func(block *domainpreferences.Wallpaper) { block.File = "" })
	if got := h.rt.Global().File; got != "" {
		t.Fatalf("the runtime still draws %q after a clear", got)
	}
}

// TestWallpaperChangeReachesAnOpenWindow renders one participating surface
// over a live window and drives the preferences path the Settings controls
// use. A choice must repaint the open window on the new media and a clear must
// restore the plain base, both without a restart.
func TestWallpaperChangeReachesAnOpenWindow(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	manager := wallpaper.NewManager(h.rt, wallpaper.Options{})
	window := manager.Window("main", wallpaper.WindowOptions{})
	tester := ui.NewTester(window.Frame(func(c *ui.Context) {
		background, draw := wallpaper.Surface(c, c.Theme().Background)
		box := ui.Column(c).Fill().Background(background)
		if draw != nil {
			box.Draw(draw)
		}
	}), 200, 200)
	tester.SetDark(true)
	tester.Frame()
	tester.Frame()
	base := tester.Image().RGBAAt(100, 100)

	source := color.RGBA{R: 12, G: 140, B: 220, A: 255}
	image := wallpaperPNG(t, 4, 4)
	name := wallpaperStoredName(image, "png")
	h.writeStored(name, image)
	h.saveGlobal(func(block *domainpreferences.Wallpaper) {
		block.File = name
		block.Opacity = 1
		block.Fill = domainpreferences.WallpaperFillPlain
		block.Anchor = domainpreferences.WallpaperAnchorCenter
	})
	settle := func(want func(color.RGBA) bool) color.RGBA {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tester.Frame()
			if got := tester.Image().RGBAAt(100, 100); want(got) {
				return got
			}
			time.Sleep(time.Millisecond)
		}
		return tester.Image().RGBAAt(100, 100)
	}
	if got := settle(func(got color.RGBA) bool { return got != base }); got != source {
		t.Fatalf("the chosen Wallpaper painted %v, want %v", got, source)
	}

	h.saveGlobal(func(block *domainpreferences.Wallpaper) { block.File = "" })
	if got := settle(func(got color.RGBA) bool { return got == base }); got != base {
		t.Fatalf("clearing left the window at %v, want the plain base %v", got, base)
	}
}

func TestWallpaperChooseStoresAndDeduplicates(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	data := wallpaperPNG(t, 3, 2)
	name := wallpaperStoredName(data, "png")
	h.pick(writtenWallpaperSource(t, "chosen.png", data))

	view := h.choose()
	if view.State != wallpaper.StateOK {
		t.Fatalf("after import state = %v, problem %q", view.State, view.Problem)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper.File; got != name {
		t.Fatalf("saved file = %q, want %q", got, name)
	}
	if _, err := os.Stat(h.svc.Path(name)); err != nil {
		t.Fatalf("the imported file is not stored: %v", err)
	}

	// The same content again reuses the stored file instead of growing the
	// media directory.
	if view := h.choose(); view.State != wallpaper.StateOK {
		t.Fatalf("after dedupe state = %v, problem %q", view.State, view.Problem)
	}
	entries, err := os.ReadDir(h.mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("media directory = %v, want only %q", entries, name)
	}
}

func TestWallpaperRejectedImportKeepsThePreviousWallpaper(t *testing.T) {
	previous := wallpaperPNG(t, 4, 3)
	previousName := wallpaperStoredName(previous, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = previousName
	h := newWallpaperHarness(t, initial)
	h.writeStored(previousName, previous)

	// A file over the 32 MiB cap is rejected after its header is accepted.
	largePath := writtenWallpaperSource(t, "large.png", wallpaperPNGHeader(2, 2))
	if err := os.Truncate(largePath, appwallpaper.MaxStaticFileBytes+1); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		source  string
		problem wallpaper.Problem
	}{
		{"unsupported", writtenWallpaperSource(t, "source.bmp", []byte("BM not a wallpaper")), wallpaper.ProblemUnsupported},
		{"corrupt", writtenWallpaperSource(t, "source.png", []byte("\x89PNG\r\n\x1a\nshort")), wallpaper.ProblemCorrupt},
		{"dimension", writtenWallpaperSource(t, "wide.png", wallpaperPNGHeader(8193, 2)), wallpaper.ProblemDimension},
		{"pixels", writtenWallpaperSource(t, "dense.png", wallpaperPNGHeader(8000, 5000)), wallpaper.ProblemTooManyPixels},
		{"animation budget", writtenWallpaperSource(t, "frames.apng", wallpaperAPNGHeader(2048, 1024, 129)), wallpaper.ProblemAnimationBudget},
		{"large", largePath, wallpaper.ProblemTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h.pick(c.source)
			view := h.choose()
			if view.State != wallpaper.StateFailed || view.Problem != c.problem {
				t.Fatalf("state = %v, problem = %q; want Failed with %q", view.State, view.Problem, c.problem)
			}
			if got := h.prefs.Settings().Appearance.Wallpaper.File; got != previousName {
				t.Fatalf("setting = %q, want the previous wallpaper %q", got, previousName)
			}
			if _, err := os.Stat(h.svc.Path(previousName)); err != nil {
				t.Fatalf("the previous file was lost: %v", err)
			}
			entries, err := os.ReadDir(h.mediaDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != previousName {
				t.Fatalf("media directory = %v, want only the previous file", entries)
			}
		})
	}
}

func TestWallpaperFailedSaveDiscardsTheNewFile(t *testing.T) {
	t.Run("new content", func(t *testing.T) {
		h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
		h.store.saveErr = errors.New("preferences write failed")
		h.pick(writtenWallpaperSource(t, "chosen.png", wallpaperPNG(t, 3, 3)))

		view := h.choose()
		if view.State != wallpaper.StateFailed || view.Problem != wallpaper.ProblemSave {
			t.Fatalf("state = %v, problem = %q; want Failed save", view.State, view.Problem)
		}
		if got := h.prefs.Settings().Appearance.Wallpaper.File; got != "" {
			t.Fatalf("setting = %q, want empty", got)
		}
		entries, err := os.ReadDir(h.mediaDir)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("a failed save left media behind: %v", entries)
		}
	})

	t.Run("deduped content", func(t *testing.T) {
		data := wallpaperPNG(t, 2, 2)
		name := wallpaperStoredName(data, "png")
		initial := domainpreferences.DefaultWallpaper()
		initial.File = name
		h := newWallpaperHarness(t, initial)
		h.writeStored(name, data)
		h.store.saveErr = errors.New("preferences write failed")
		h.pick(writtenWallpaperSource(t, "chosen.png", data))

		view := h.choose()
		if view.State != wallpaper.StateFailed || view.Problem != wallpaper.ProblemSave {
			t.Fatalf("state = %v, problem = %q; want Failed save", view.State, view.Problem)
		}
		if got := h.prefs.Settings().Appearance.Wallpaper.File; got != name {
			t.Fatalf("setting = %q, want the previous wallpaper %q", got, name)
		}
		if _, err := os.Stat(h.svc.Path(name)); err != nil {
			t.Fatalf("a file the previous wallpaper references was deleted: %v", err)
		}
	})
}

func TestWallpaperClearDuringImportIsNotUndone(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	data := wallpaperPNG(t, 3, 3)
	source := writtenWallpaperSource(t, "chosen.png", data)
	started := make(chan struct{})
	release := make(chan struct{})
	h.rt.importMedia = func(path string) (appwallpaper.ImportResult, appwallpaper.Problem, error) {
		close(started)
		<-release
		return h.svc.Import(path)
	}
	h.pick(source)
	target := wallpaper.Target{}
	h.rt.Choose(target)
	<-started

	// Clear while the import is still copying.
	h.rt.ClearImage(target)
	if got := h.prefs.Settings().Appearance.Wallpaper.File; got != "" {
		t.Fatalf("clear saved %q", got)
	}
	close(release)
	h.waitApplied()

	if got := h.prefs.Settings().Appearance.Wallpaper.File; got != "" {
		t.Fatalf("the stale import restored %q after the clear", got)
	}
	if view := h.rt.View(target); view.State != wallpaper.StateOK {
		t.Fatalf("after the stale result state = %v, problem %q", view.State, view.Problem)
	}

	// The stale import's file has no reference; the startup sweep removes it.
	h.rt.sweep()
	entries, err := os.ReadDir(h.mediaDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the stale import left referenced media: %v", entries)
	}
}

func TestWallpaperMissingFileKeepsTheSettingUntilTheMediaChanges(t *testing.T) {
	previous := wallpaperPNG(t, 3, 3)
	name := wallpaperStoredName(previous, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	target := wallpaper.Target{}

	// The setting names a file that is not on disk.
	if view := h.rt.View(target); view.State != wallpaper.StateMissing {
		t.Fatalf("state = %v, want Missing", view.State)
	}
	if _, ok := h.rt.Info(name); ok {
		t.Fatal("a missing file described successfully")
	}

	// Restoring the file does not retry within the same media epoch.
	h.writeStored(name, previous)
	if view := h.rt.View(target); view.State != wallpaper.StateMissing {
		t.Fatalf("a restored file retried without a media change: state = %v", view.State)
	}
	if _, ok := h.rt.Info(name); ok {
		t.Fatal("a restored file was described without a media change")
	}

	// Re-importing the same content dedupes to the same file and bumps the
	// epoch, which retries the description.
	h.pick(writtenWallpaperSource(t, "again.png", previous))
	if view := h.choose(); view.State != wallpaper.StateOK {
		t.Fatalf("after re-import state = %v, problem %q", view.State, view.Problem)
	}
	if _, ok := h.rt.Info(name); !ok {
		t.Fatal("the re-imported file was not described")
	}
}

func TestWallpaperMissingFileLogsOncePerEpoch(t *testing.T) {
	name := wallpaperStoredName([]byte("gone"), "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	logs := captureWallpaperLogs(t)

	for i := 0; i < 3; i++ {
		if view := h.rt.View(wallpaper.Target{}); view.State != wallpaper.StateMissing {
			t.Fatalf("state = %v, want Missing", view.State)
		}
		h.rt.Info(name)
	}
	if got := strings.Count(logs.String(), name+" unavailable"); got != 1 {
		t.Fatalf("logged %d unavailable lines for one epoch:\n%s", got, logs.String())
	}
}

func TestWallpaperCorruptStoredFileShowsTheFailureInline(t *testing.T) {
	valid := wallpaperPNG(t, 3, 3)
	name := wallpaperStoredName(valid, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	h.writeStored(name, []byte("\x89PNG\r\n\x1a\nshort"))
	logs := captureWallpaperLogs(t)

	view := h.rt.View(wallpaper.Target{})
	if view.State != wallpaper.StateFailed || view.Problem != wallpaper.ProblemCorrupt {
		t.Fatalf("state = %v, problem = %q; want Failed corrupt", view.State, view.Problem)
	}
	if _, ok := h.rt.Info(name); ok {
		t.Fatal("a corrupt file described successfully")
	}

	// Replacing the bytes on disk is not a media change: the failed result is
	// kept for the epoch.
	h.writeStored(name, valid)
	if view := h.rt.View(wallpaper.Target{}); view.State != wallpaper.StateFailed {
		t.Fatalf("a corrupt file retried without a media change: state = %v", view.State)
	}
	if got := strings.Count(logs.String(), name+" unavailable"); got != 1 {
		t.Fatalf("logged %d corrupt lines for one epoch:\n%s", got, logs.String())
	}

	// A re-import bumps the epoch and retries the name.
	h.rt.acceptImport(appwallpaper.ImportResult{
		Name: name,
		Info: appwallpaper.MediaInfo{
			Kind: appwallpaper.MediaStill, Width: 3, Height: 3, Frames: 1, Pixels: 9,
		},
	})
	if view := h.rt.View(wallpaper.Target{}); view.State != wallpaper.StateOK {
		t.Fatalf("after the epoch change state = %v, problem %q", view.State, view.Problem)
	}
	if _, ok := h.rt.Info(name); !ok {
		t.Fatal("the retried file was not described")
	}
}

func TestWallpaperReplaceAndClearDeleteAtZero(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	second := wallpaperPNG(t, 3, 2)
	secondName := wallpaperStoredName(second, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)
	h.writeStored(secondName, second)

	// A saved replacement acquires the new reference before the old one is
	// released, so the old file is deleted only because nothing else uses it.
	if err := h.prefs.Update(func(settings *domainpreferences.Settings) {
		settings.Appearance.Wallpaper.File = secondName
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.svc.Path(firstName)); !os.IsNotExist(err) {
		t.Fatalf("the replaced file was not deleted: %v", err)
	}
	if _, err := os.Stat(h.svc.Path(secondName)); err != nil {
		t.Fatalf("the new file was deleted: %v", err)
	}

	// Clearing releases the last reference and deletes the file.
	h.rt.ClearImage(wallpaper.Target{})
	if got := h.prefs.Settings().Appearance.Wallpaper.File; got != "" {
		t.Fatalf("after clear the setting = %q", got)
	}
	if _, err := os.Stat(h.svc.Path(secondName)); !os.IsNotExist(err) {
		t.Fatalf("clear did not delete the file: %v", err)
	}
}

func TestWallpaperDisplayEditsSaveWithoutReimporting(t *testing.T) {
	data := wallpaperPNG(t, 3, 2)
	name := wallpaperStoredName(data, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	h.writeStored(name, data)
	target := wallpaper.Target{}

	h.rt.Set(target, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.4
		block.Fill = domainpreferences.WallpaperFillPlain
		block.Anchor = domainpreferences.WallpaperAnchorTopRight
		block.FlipH = true
		block.FlipV = true
	})
	want := initial
	want.Opacity = 0.4
	want.Fill = domainpreferences.WallpaperFillPlain
	want.Anchor = domainpreferences.WallpaperAnchorTopRight
	want.FlipH = true
	want.FlipV = true
	if got := h.prefs.Settings().Appearance.Wallpaper; got != want {
		t.Fatalf("saved block = %+v, want %+v", got, want)
	}
	if got := h.rt.Global(); got != want {
		t.Fatalf("committed block = %+v, want %+v", got, want)
	}
	if _, err := os.Stat(h.svc.Path(name)); err != nil {
		t.Fatalf("a display edit removed the media: %v", err)
	}
	select {
	case <-h.notify:
	default:
		t.Fatal("a display edit did not ask for a repaint")
	}
	view := h.rt.View(target)
	if view.State != wallpaper.StateOK || view.Block != want {
		t.Fatalf("view = %+v", view)
	}

	// A Host edit creates a memory-only snapshot and never touches the saved
	// app-wide block; a nil edit does nothing.
	host := wallpaper.Target{Host: "host-1"}
	h.rt.Set(host, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 1
	})
	if got := h.prefs.Settings().Appearance.Wallpaper; got != want {
		t.Fatalf("an override edit changed the saved block: %+v", got)
	}
	if effective := h.rt.Effective("host-1"); effective.File != name || effective.Opacity != 1 {
		t.Fatalf("override block = %+v, want the snapshot with opacity 1", effective)
	}
	h.rt.Set(target, nil)
	if got := h.prefs.Settings().Appearance.Wallpaper; got != want {
		t.Fatalf("a nil edit changed the block: %+v", got)
	}
}

func TestWallpaperDisplayEditSaveFailureIsInlineAndRecovers(t *testing.T) {
	initial := domainpreferences.DefaultWallpaper()
	h := newWallpaperHarness(t, initial)
	target := wallpaper.Target{}

	h.store.saveErr = errors.New("preferences write failed")
	h.rt.Set(target, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.4
	})
	if view := h.rt.View(target); view.State != wallpaper.StateFailed || view.Problem != wallpaper.ProblemSave {
		t.Fatalf("after a failed save: state = %v, problem = %q", view.State, view.Problem)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper.Opacity; got != initial.Opacity {
		t.Fatalf("a failed save changed opacity to %v", got)
	}

	// The next successful edit saves and clears the inline problem.
	h.store.saveErr = nil
	h.rt.Set(target, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.6
	})
	if view := h.rt.View(target); view.State != wallpaper.StateOK {
		t.Fatalf("after a successful save: state = %v, problem = %q", view.State, view.Problem)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper.Opacity; got != 0.6 {
		t.Fatalf("saved opacity = %v", got)
	}
}

func TestWallpaperDisplayEditKeepsAnImportInFlight(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	data := wallpaperPNG(t, 3, 3)
	name := wallpaperStoredName(data, "png")
	started := make(chan struct{})
	release := make(chan struct{})
	h.rt.importMedia = func(path string) (appwallpaper.ImportResult, appwallpaper.Problem, error) {
		close(started)
		<-release
		return h.svc.Import(path)
	}
	h.pick(writtenWallpaperSource(t, "chosen.png", data))
	target := wallpaper.Target{}
	h.rt.Choose(target)
	<-started

	h.rt.Set(target, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.4
	})
	if got := h.prefs.Settings().Appearance.Wallpaper.Opacity; got != 0.4 {
		t.Fatalf("opacity during the import = %v", got)
	}
	if view := h.rt.View(target); view.State != wallpaper.StateImporting {
		t.Fatalf("a display edit stopped the import: state = %v, problem = %q", view.State, view.Problem)
	}

	close(release)
	h.waitApplied()
	got := h.prefs.Settings().Appearance.Wallpaper
	if got.File != name || got.Opacity != 0.4 {
		t.Fatalf("after the import: %+v", got)
	}
	if view := h.rt.View(target); view.State != wallpaper.StateOK {
		t.Fatalf("after the import: state = %v, problem = %q", view.State, view.Problem)
	}
}

func TestWallpaperViewServesTheStillPreview(t *testing.T) {
	data := wallpaperPNG(t, 2, 2)
	name := wallpaperStoredName(data, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	h.writeStored(name, data)

	// The thumbnail reads the same decoded still the windows draw; it loads
	// off the UI thread, so refresh until it is adopted.
	manager := wallpaper.NewManager(h.rt, wallpaper.Options{})
	h.rt.setManager(manager)
	target := wallpaper.Target{}
	deadline := time.Now().Add(5 * time.Second)
	for {
		view := h.rt.View(target)
		if view.State != wallpaper.StateOK {
			t.Fatalf("state = %v, problem = %q", view.State, view.Problem)
		}
		if view.Preview != nil {
			if view.PreviewTile == nil {
				t.Fatal("a still has no tile preview")
			}
			if tile := view.PreviewTile(4, 4, 1); tile == nil {
				t.Fatal("the thumbnail tile did not compose")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the still preview never loaded")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestWallpaperViewServesTheAnimatedPoster checks the controls' view of an
// animated block: it reports the animated kind and serves the first frame as a
// still poster, with no Tile function (Tile renders as Scale for clips).
func TestWallpaperViewServesTheAnimatedPoster(t *testing.T) {
	data := wallpaperGIF(t, 4, 3)
	name := wallpaperStoredName(data, "gif")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	h.writeStored(name, data)

	manager := wallpaper.NewManager(h.rt, wallpaper.Options{})
	h.rt.setManager(manager)
	target := wallpaper.Target{}
	deadline := time.Now().Add(5 * time.Second)
	for {
		view := h.rt.View(target)
		if view.State != wallpaper.StateOK {
			t.Fatalf("state = %v, problem = %q", view.State, view.Problem)
		}
		if view.Kind != wallpaper.MediaAnimated {
			t.Fatalf("kind = %v, want animated", view.Kind)
		}
		if view.Preview != nil {
			if view.PreviewTile != nil {
				t.Fatal("animated media offers a Tile preview")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the animated poster never loaded")
		}
		time.Sleep(time.Millisecond)
	}
	if got := manager.Decodes(); got != 1 {
		t.Fatalf("decodes = %d, want the poster's one shared decode", got)
	}
}

// TestWallpaperViewServesTheAnimatedWebPPoster checks the controls' view of a
// stored animated WebP: the importer's pre-scan classifies it as animated (so
// the controls show the badge and refuse Tile), and the first frame loads as a
// still poster through the shared decode.
func TestWallpaperViewServesTheAnimatedWebPPoster(t *testing.T) {
	data := wallpaperAnimatedWebP(t, 4, 3)
	name := wallpaperStoredName(data, "webp")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = name
	h := newWallpaperHarness(t, initial)
	h.writeStored(name, data)

	manager := wallpaper.NewManager(h.rt, wallpaper.Options{})
	h.rt.setManager(manager)
	target := wallpaper.Target{}
	deadline := time.Now().Add(5 * time.Second)
	for {
		view := h.rt.View(target)
		if view.State != wallpaper.StateOK {
			t.Fatalf("state = %v, problem = %q", view.State, view.Problem)
		}
		if view.Kind != wallpaper.MediaAnimated {
			t.Fatalf("kind = %v, want animated", view.Kind)
		}
		if view.Preview != nil {
			if view.PreviewTile != nil {
				t.Fatal("animated WebP media offers a Tile preview")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the animated WebP poster never loaded")
		}
		time.Sleep(time.Millisecond)
	}
	if got := manager.Decodes(); got != 1 {
		t.Fatalf("decodes = %d, want the poster's one shared decode", got)
	}
}

// TestWallpaperImportDescribesEncodedWebP runs WebP files encoded in the test
// through the import pre-scan: a still stays still, and an animated file is
// detected from its VP8X animation flag with its canvas and frame count
// charged before any decode. The test also pins the pure-Go codec, which is
// what every Natcatty build selects with -tags nodynamic.
func TestWallpaperImportDescribesEncodedWebP(t *testing.T) {
	if err := webp.Dynamic(); err == nil {
		t.Fatal("the dynamic libwebp codec is active; run the wallpaper tests with -tags nodynamic")
	}
	svc := appwallpaper.NewService(filepath.Join(t.TempDir(), "wallpapers"), appwallpaper.Limits{})
	write := func(name string, data []byte) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	still := wallpaperStillWebP(t, 7, 5)
	result, problem, err := svc.Import(write("still.webp", still))
	if err != nil || problem != appwallpaper.ProblemNone {
		t.Fatalf("still Import = %+v, %q, %v", result, problem, err)
	}
	wantStill := appwallpaper.MediaInfo{
		Kind: appwallpaper.MediaStill, Width: 7, Height: 5, Frames: 1, Pixels: 35,
	}
	if result.Info != wantStill || result.Name != wallpaperStoredName(still, "webp") {
		t.Fatalf("still Import = %+v, want %+v", result, wantStill)
	}

	animation := wallpaperAnimatedWebP(t, 6, 4)
	result, problem, err = svc.Import(write("animated.webp", animation))
	if err != nil || problem != appwallpaper.ProblemNone {
		t.Fatalf("animated Import = %+v, %q, %v", result, problem, err)
	}
	wantAnimated := appwallpaper.MediaInfo{
		Kind: appwallpaper.MediaAnimated, Width: 6, Height: 4, Frames: 2,
		Duration: 110 * time.Millisecond, Pixels: 2 * 6 * 4,
	}
	if result.Info != wantAnimated || result.Name != wallpaperStoredName(animation, "webp") {
		t.Fatalf("animated Import = %+v, want %+v", result, wantAnimated)
	}
	described, problem, err := svc.Describe(result.Name)
	if err != nil || problem != appwallpaper.ProblemNone || described != wantAnimated {
		t.Fatalf("Describe = %+v, %q, %v; want %+v", described, problem, err, wantAnimated)
	}
}

// wallpaperStillWebP is a solid still WebP encoded in the test.
func wallpaperStillWebP(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0x33, G: 0x88, B: 0xcc, A: 0xff})
		}
	}
	var buffer bytes.Buffer
	if err := webp.Encode(&buffer, img, webp.Options{Lossless: true, Exact: true}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// wallpaperAnimatedWebP is an animated WebP of two solid frames.
func wallpaperAnimatedWebP(t *testing.T, w, h int) []byte {
	t.Helper()
	frames := make([]image.Image, 2)
	for i := range frames {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.SetNRGBA(x, y, color.NRGBA{R: uint8(80 * (i + 1)), A: 255})
			}
		}
		frames[i] = img
	}
	var buffer bytes.Buffer
	anim := &webp.WEBP{Image: frames, Delay: []int{40, 70}}
	if err := webp.EncodeAll(&buffer, anim, webp.Options{Lossless: true, Exact: true}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

// wallpaperGIF is an animated GIF of two solid frames.
func wallpaperGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	palette := color.Palette{
		color.RGBA{R: 220, A: 255},
		color.RGBA{G: 180, A: 255},
	}
	frames := make([]*image.Paletted, 2)
	for i := range frames {
		img := image.NewPaletted(image.Rect(0, 0, w, h), palette)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.SetColorIndex(x, y, uint8(i))
			}
		}
		frames[i] = img
	}
	var buffer bytes.Buffer
	if err := gif.EncodeAll(&buffer, &gif.GIF{Image: frames, Delay: []int{4, 7}}); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestWallpaperStartupSweepsOnlyAfterALoadedPreferences(t *testing.T) {
	userData := t.TempDir()
	mediaDir := filepath.Join(userData, "wallpapers")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	referenced := wallpaperStoredName([]byte("referenced"), "png")
	orphan := wallpaperStoredName([]byte("orphan"), "png")
	unknown := "notes.txt"
	for _, name := range []string{referenced, orphan, unknown} {
		if err := os.WriteFile(filepath.Join(mediaDir, name), []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	staleTemp := filepath.Join(mediaDir, ".tmp-stale")
	freshTemp := filepath.Join(mediaDir, ".tmp-fresh")
	for _, path := range []string{staleTemp, freshTemp} {
		if err := os.WriteFile(path, []byte("temp"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(staleTemp, old, old); err != nil {
		t.Fatal(err)
	}

	settings := domainpreferences.Defaults()
	settings.Appearance.Wallpaper.File = referenced
	store := &wallpaperPreferencesStore{
		settings: settings,
		loadErr:  errors.New("preferences unreadable"),
	}
	prefs := apppreferences.NewService(store)
	loadErr := prefs.Load(context.Background())
	if loadErr == nil {
		t.Fatal("the failing store loaded without an error")
	}

	// A failed load must not sweep: the defaults name no file, so the user's
	// media would look unreferenced.
	if runtime, manager := startWallpaper(loadErr, userData, prefs, nil, nil); runtime != nil || manager != nil {
		t.Fatal("startWallpaper built a runtime after a failed load")
	}
	if _, err := os.Stat(filepath.Join(mediaDir, orphan)); err != nil {
		t.Fatalf("a failed preferences load swept the media directory: %v", err)
	}

	// A successful load acquires the global reference and sweeps the rest.
	store.loadErr = nil
	if err := prefs.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	runtime, manager := startWallpaper(nil, userData, prefs, nil, nil)
	if runtime == nil || manager == nil {
		t.Fatal("startWallpaper did not build the runtime after a successful load")
	}
	if _, err := os.Stat(filepath.Join(mediaDir, referenced)); err != nil {
		t.Fatalf("the referenced file was swept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, unknown)); err != nil {
		t.Fatalf("an unknown file was swept: %v", err)
	}
	if _, err := os.Stat(freshTemp); err != nil {
		t.Fatalf("a fresh temporary file was swept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, orphan)); !os.IsNotExist(err) {
		t.Fatalf("the orphan was not swept: %v", err)
	}
	if _, err := os.Stat(staleTemp); !os.IsNotExist(err) {
		t.Fatalf("the stale temporary file was not swept: %v", err)
	}
}

func TestWallpaperHostOverrideSnapshotsTheEffectiveBlock(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	initial.Opacity = 0.5
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)

	host := model.HostID("host-1")
	target := wallpaper.Target{Host: host}
	if h.rt.HasOverride(host) {
		t.Fatal("a fresh Host started with an override")
	}
	if got := h.rt.Effective(host); got != initial {
		t.Fatalf("effective block without an override = %+v, want the global block", got)
	}

	// The first edit snapshots the effective block; it is not an edit of the
	// app-wide block.
	h.rt.Set(target, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.8
		block.Fill = domainpreferences.WallpaperFillTile
	})
	if !h.rt.HasOverride(host) {
		t.Fatal("the first Host edit did not create an override")
	}
	if got := h.rt.Effective(host); got.File != firstName || got.Opacity != 0.8 ||
		got.Fill != domainpreferences.WallpaperFillTile {
		t.Fatalf("override block = %+v, want the snapshot with the edit", got)
	}
	if got := h.rt.Global(); got != initial {
		t.Fatalf("a Host edit changed the global block: %+v", got)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper; got != initial {
		t.Fatalf("a Host edit reached preferences: %+v", got)
	}
	if got := h.refCount(firstName); got != 2 {
		t.Fatalf("the override and global share one file: refs = %d, want 2", got)
	}
	if view := h.rt.View(target); view.Block != h.rt.Effective(host) || view.State != wallpaper.StateOK {
		t.Fatalf("Host view = %+v, want the override block in OK", view)
	}

	// A later global change never reaches the snapshot.
	second := wallpaperPNG(t, 3, 2)
	secondName := wallpaperStoredName(second, "png")
	h.writeStored(secondName, second)
	h.saveGlobal(func(block *domainpreferences.Wallpaper) {
		block.File = secondName
		block.Opacity = 0.2
	})
	if got := h.rt.Effective(host); got.File != firstName || got.Opacity != 0.8 ||
		got.Fill != domainpreferences.WallpaperFillTile {
		t.Fatalf("a global change reached the override: %+v", got)
	}
	if got := h.rt.Effective("host-2"); got.File != secondName || got.Opacity != 0.2 {
		t.Fatalf("a Host without an override = %+v, want the new global block", got)
	}
	if got := h.refCount(firstName); got != 1 {
		t.Fatalf("the global file count = %d, want the override's remaining reference", got)
	}
	if got := h.refCount(secondName); got != 1 {
		t.Fatalf("the new global file count = %d, want 1", got)
	}

	// Another Host's first edit snapshots the block in effect then, not the
	// block of any other Host.
	h.rt.Set(wallpaper.Target{Host: "host-2"}, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.3
	})
	if got := h.rt.Effective("host-2"); got.File != secondName || got.Opacity != 0.3 {
		t.Fatalf("second Host override = %+v", got)
	}
	if got := h.rt.Effective(host); got.Opacity != 0.8 {
		t.Fatalf("the second Host edit changed the first override: %+v", got)
	}

	// A nil edit creates nothing.
	h.rt.Set(wallpaper.Target{Host: "host-nil"}, nil)
	if h.rt.HasOverride("host-nil") {
		t.Fatal("a nil edit created an override")
	}
}

func TestWallpaperTwoHostsRenderIndependently(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	initial.Opacity = 0.5
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)

	one := wallpaper.Target{Host: "host-1"}
	two := wallpaper.Target{Host: "host-2"}
	h.rt.Set(one, func(block *domainpreferences.Wallpaper) { block.Opacity = 0.25 })
	h.rt.Set(two, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 0.9
		block.Fill = domainpreferences.WallpaperFillPlain
	})

	oneView := h.rt.View(one)
	twoView := h.rt.View(two)
	if oneView.State != wallpaper.StateOK || twoView.State != wallpaper.StateOK {
		t.Fatalf("state = %v and %v, want OK", oneView.State, twoView.State)
	}
	if oneView.Block.Opacity != 0.25 ||
		oneView.Block.Fill != domainpreferences.WallpaperFillScale {
		t.Fatalf("first Host block = %+v", oneView.Block)
	}
	if twoView.Block.Opacity != 0.9 ||
		twoView.Block.Fill != domainpreferences.WallpaperFillPlain {
		t.Fatalf("second Host block = %+v", twoView.Block)
	}
	if got := h.rt.Global().Opacity; got != 0.5 {
		t.Fatalf("two Host edits changed the global opacity to %v", got)
	}

	h.rt.Set(one, func(block *domainpreferences.Wallpaper) { block.Opacity = 0.35 })
	if got := h.rt.Effective(two.Host).Opacity; got != 0.9 {
		t.Fatalf("the first Host's second edit changed the second Host: opacity %v", got)
	}
	if got := h.rt.Effective("host-3"); got != h.rt.Global() {
		t.Fatalf("an unedited Host = %+v, want the global block", got)
	}
}

func TestWallpaperUseGlobalDefaultDeletesTheOverrideAndReleasesMedia(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	data := wallpaperPNG(t, 2, 2)
	name := wallpaperStoredName(data, "png")
	h.writeStored(name, data)

	host := model.HostID("host-1")
	target := wallpaper.Target{Host: host}
	h.pick(writtenWallpaperSource(t, "chosen.png", data))
	view := h.chooseTarget(target)
	if view.State != wallpaper.StateOK || view.Block.File != name {
		t.Fatalf("after choosing for the Host: %+v", view)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper.File; got != "" {
		t.Fatalf("a Host import was saved to preferences: %q", got)
	}
	if got := h.refCount(name); got != 1 {
		t.Fatalf("refs after the Host import = %d, want 1", got)
	}

	epoch := h.rt.Epoch()
	h.rt.UseGlobalDefault(target)
	if h.rt.HasOverride(host) {
		t.Fatal("Use Global Default kept the override")
	}
	if got := h.rt.Effective(host); got != h.rt.Global() || got.File != "" {
		t.Fatalf("after Use Global Default effective = %+v, want the global block", got)
	}
	if got := h.refCount(name); got != 0 {
		t.Fatalf("refs after Use Global Default = %d, want 0", got)
	}
	h.requireMedia(name, false)
	if got := h.rt.Epoch(); got <= epoch {
		t.Fatalf("Use Global Default did not bump the media epoch: %d then %d", epoch, got)
	}
	if view := h.rt.View(target); view.State != wallpaper.StateOK || view.Block.File != "" {
		t.Fatalf("Host view after Use Global Default = %+v", view)
	}

	// A Host with no override and the global target are no-ops.
	h.rt.UseGlobalDefault(target)
	h.rt.UseGlobalDefault(wallpaper.Target{})
}

func TestWallpaperRemoveHostDropsTheOverrideAndReleasesMedia(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)

	host := model.HostID("host-1")
	target := wallpaper.Target{Host: host}
	data := wallpaperPNG(t, 3, 2)
	name := wallpaperStoredName(data, "png")
	h.pick(writtenWallpaperSource(t, "chosen.png", data))
	if view := h.chooseTarget(target); view.State != wallpaper.StateOK || view.Block.File != name {
		t.Fatalf("after choosing for the Host: %+v", view)
	}
	if got := h.refCount(name); got != 1 {
		t.Fatalf("override refs = %d, want 1", got)
	}

	epoch := h.rt.Epoch()
	h.rt.RemoveHost(host)
	if h.rt.HasOverride(host) {
		t.Fatal("RemoveHost kept the override")
	}
	if got := h.rt.Effective(host); got != initial {
		t.Fatalf("after RemoveHost effective = %+v, want the global block", got)
	}
	if got := h.refCount(name); got != 0 {
		t.Fatalf("refs after RemoveHost = %d, want 0", got)
	}
	h.requireMedia(name, false)
	h.requireMedia(firstName, true)
	if got := h.rt.Epoch(); got <= epoch {
		t.Fatalf("RemoveHost did not bump the media epoch: %d then %d", epoch, got)
	}

	// Removing an unknown Host changes nothing.
	epoch = h.rt.Epoch()
	h.rt.RemoveHost("host-unknown")
	h.rt.RemoveHost("")
	if got := h.rt.Epoch(); got != epoch {
		t.Fatalf("removing an unknown Host bumped the epoch: %d then %d", epoch, got)
	}
}

func TestWallpaperRefCountsSpanTheGlobalBlockAndOverrides(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)

	one := wallpaper.Target{Host: "host-1"}
	two := wallpaper.Target{Host: "host-2"}
	h.rt.Set(one, func(block *domainpreferences.Wallpaper) { block.Opacity = 0.4 })
	h.rt.Set(two, func(block *domainpreferences.Wallpaper) { block.Opacity = 0.6 })
	if got := h.refCount(firstName); got != 3 {
		t.Fatalf("refs across the global block and two overrides = %d, want 3", got)
	}

	// Replacing one override's file releases only that override's reference.
	second := wallpaperPNG(t, 3, 2)
	secondName := wallpaperStoredName(second, "png")
	secondPath := writtenWallpaperSource(t, "second.png", second)
	h.pick(secondPath)
	if view := h.chooseTarget(one); view.State != wallpaper.StateOK || view.Block.File != secondName {
		t.Fatalf("after the first replacement: %+v", view)
	}
	if got := h.refCount(firstName); got != 2 {
		t.Fatalf("old file refs after one replacement = %d, want 2", got)
	}
	if got := h.refCount(secondName); got != 1 {
		t.Fatalf("new file refs after one replacement = %d, want 1", got)
	}

	// The same imported content shares one stored file across both overrides.
	h.pick(secondPath)
	if view := h.chooseTarget(two); view.State != wallpaper.StateOK || view.Block.File != secondName {
		t.Fatalf("after choosing the same content twice: %+v", view)
	}
	if got := h.refCount(firstName); got != 1 {
		t.Fatalf("old file refs after two replacements = %d, want the global's 1", got)
	}
	if got := h.refCount(secondName); got != 2 {
		t.Fatalf("shared file refs = %d, want 2", got)
	}

	// Switching the global block releases its last reference to the old file.
	third := wallpaperPNG(t, 4, 2)
	thirdName := wallpaperStoredName(third, "png")
	h.writeStored(thirdName, third)
	h.saveGlobal(func(block *domainpreferences.Wallpaper) { block.File = thirdName })
	if got := h.refCount(firstName); got != 0 {
		t.Fatalf("old file refs after the global switch = %d, want 0", got)
	}
	if got := h.refCount(secondName); got != 2 {
		t.Fatalf("override file refs after the global switch = %d, want 2", got)
	}
	if got := h.refCount(thirdName); got != 1 {
		t.Fatalf("new global file refs = %d, want 1", got)
	}
	h.requireMedia(firstName, false)
	h.requireMedia(secondName, true)
	h.requireMedia(thirdName, true)

	// Each Use Global Default releases that Host's share of the shared file.
	h.rt.UseGlobalDefault(one)
	if got := h.refCount(secondName); got != 1 {
		t.Fatalf("after the first Use Global Default refs = %d, want 1", got)
	}
	h.requireMedia(secondName, true)
	h.rt.UseGlobalDefault(two)
	if got := h.refCount(secondName); got != 0 {
		t.Fatalf("after the second Use Global Default refs = %d, want 0", got)
	}
	h.requireMedia(secondName, false)
	if got := h.rt.Effective(one.Host); got.File != thirdName {
		t.Fatalf("Hosts did not return to the global block: %+v", got)
	}
	if view := h.rt.View(one); view.State != wallpaper.StateOK || view.Block.File != thirdName {
		t.Fatalf("Host view after both overrides were removed: %+v", view)
	}
}

func TestWallpaperClearImageSnapshotsTheEffectiveBlockForAHost(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	initial.Opacity = 0.5
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)

	host := model.HostID("host-1")
	target := wallpaper.Target{Host: host}

	// A clear is an edit too: the first one snapshots the effective block
	// with its display settings and no file.
	h.rt.ClearImage(target)
	if !h.rt.HasOverride(host) {
		t.Fatal("clearing a Host with no override created nothing")
	}
	if got := h.rt.Effective(host); got.File != "" || got.Opacity != 0.5 ||
		got.Fill != initial.Fill || got.Anchor != initial.Anchor {
		t.Fatalf("cleared override = %+v, want the display settings without a file", got)
	}
	if got := h.rt.Global(); got != initial {
		t.Fatalf("a Host clear changed the global block: %+v", got)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper; got != initial {
		t.Fatalf("a Host clear reached preferences: %+v", got)
	}
	if got := h.refCount(firstName); got != 1 {
		t.Fatalf("global file refs after a Host clear = %d, want 1", got)
	}
	h.requireMedia(firstName, true)
	if view := h.rt.View(target); view.State != wallpaper.StateOK || view.Block.File != "" {
		t.Fatalf("cleared Host view = %+v", view)
	}

	// Choosing from the cleared override stores a file in it only.
	data := wallpaperPNG(t, 3, 2)
	name := wallpaperStoredName(data, "png")
	h.pick(writtenWallpaperSource(t, "chosen.png", data))
	if view := h.chooseTarget(target); view.State != wallpaper.StateOK || view.Block.File != name {
		t.Fatalf("after choosing from a cleared override: %+v", view)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper.File; got != firstName {
		t.Fatalf("a Host choose changed the global file to %q", got)
	}
	if got := h.refCount(name); got != 1 {
		t.Fatalf("override file refs = %d, want 1", got)
	}

	// Clearing again releases the override's own media and keeps the
	// snapshot.
	h.rt.ClearImage(target)
	if got := h.refCount(name); got != 0 {
		t.Fatalf("override file refs after clear = %d, want 0", got)
	}
	h.requireMedia(name, false)
	if !h.rt.HasOverride(host) {
		t.Fatal("the second clear removed the override")
	}

	// Use Global Default goes back to the app-wide block.
	h.rt.UseGlobalDefault(target)
	if got := h.rt.Effective(host); got != initial {
		t.Fatalf("after Use Global Default effective = %+v", got)
	}
}

// TestWallpaperClosingSessionsTabsAndWindowsKeepsTheOverrideReference pins the
// release rule: an override's file stays referenced until the override edits
// it, Use Global Default runs, or the Host is removed. Closing the Session,
// its Tab, or the window that showed it only forgets render state.
func TestWallpaperClosingSessionsTabsAndWindowsKeepsTheOverrideReference(t *testing.T) {
	data := wallpaperPNG(t, 2, 2)
	name := wallpaperStoredName(data, "png")
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	h.writeStored(name, data)

	host := model.HostID("host-1")
	target := wallpaper.Target{Host: host}
	h.pick(writtenWallpaperSource(t, "chosen.png", data))
	if view := h.chooseTarget(target); view.State != wallpaper.StateOK || view.Block.File != name {
		t.Fatalf("after choosing for the Host: %+v", view)
	}

	// One runtime feeds one window manager exactly as the composition root
	// wires them, so these are the production close paths.
	manager := wallpaper.NewManager(h.rt, wallpaper.Options{})
	graph := newWindowGraph(t, nil)
	graph.manager.SetWallpaperManager(manager)
	graph.manager.SetMainClosedHandler(func() { manager.CloseWindow("main") })
	graph.confirmer.answer = true
	graph.manager.OpenMain()

	openHost := func() {
		t.Helper()
		if err := graph.state.OpenHost(domainvault.Host{
			ID: host, Label: "web", Hostname: "example.com", Port: 22,
			Username: "root", Protocol: domainvault.ProtocolSSH,
		}); err != nil {
			t.Fatalf("OpenHost: %v", err)
		}
		waitFor(t, "the SSH Session surface", func() bool {
			graph.state.Flush()
			tab := graph.state.ActiveTab()
			pane, ok := graph.state.FocusedPaneID(tab)
			if !ok {
				return false
			}
			info, ok := graph.state.PaneInfoAt(tab, pane)
			return ok && info.Surface != nil
		})
	}

	// Closing the Session closes its Tab and ends it.
	openHost()
	if !graph.state.CloseActiveTab() {
		t.Fatal("CloseActiveTab returned false")
	}
	if got := h.refCount(name); got != 1 {
		t.Fatalf("refs after closing the Session = %d, want 1", got)
	}
	if !h.rt.HasOverride(host) {
		t.Fatal("closing the Session removed the override")
	}

	// Closing a detached Tab's window ends its Session too.
	openHost()
	if !graph.state.DetachTab(graph.state.ActiveTab()) {
		t.Fatal("DetachTab returned false")
	}
	if len(graph.host.windows) != 2 {
		t.Fatalf("windows = %d, want the main and one detached window", len(graph.host.windows))
	}
	detached := graph.host.windows[1]
	detached.Close()
	if !detached.IsDestroyed() {
		t.Fatal("the detached window did not close")
	}
	if ids := graph.state.DetachedTabIDs(); len(ids) != 0 {
		t.Fatalf("detached Tabs after the close = %v", ids)
	}
	if got := h.refCount(name); got != 1 {
		t.Fatalf("refs after closing the detached Tab = %d, want 1", got)
	}

	// Closing the main window forgets its render state and ends its Sessions.
	main := graph.manager.Main()
	if main == nil {
		t.Fatal("the main window is not open")
	}
	main.Close()
	if !main.IsDestroyed() {
		t.Fatal("the main window did not close")
	}
	if got := h.refCount(name); got != 1 {
		t.Fatalf("refs after closing the main window = %d, want 1", got)
	}
	if got := h.rt.Effective(host); got.File != name {
		t.Fatalf("effective Host block after the closes = %+v", got)
	}
	h.requireMedia(name, true)
}

func TestWallpaperHostEditsNeverWritePreferences(t *testing.T) {
	first := wallpaperPNG(t, 2, 2)
	firstName := wallpaperStoredName(first, "png")
	initial := domainpreferences.DefaultWallpaper()
	initial.File = firstName
	h := newWallpaperHarness(t, initial)
	h.writeStored(firstName, first)
	h.store.saveErr = errors.New("preferences write failed")

	host := model.HostID("host-1")
	target := wallpaper.Target{Host: host}
	h.rt.Set(target, func(block *domainpreferences.Wallpaper) { block.Opacity = 0.7 })
	if view := h.rt.View(target); view.State != wallpaper.StateOK || view.Block.Opacity != 0.7 {
		t.Fatalf("a display edit failed because preferences cannot be saved: %+v", view)
	}

	// A Host import also succeeds: it has no preferences write to fail.
	data := wallpaperPNG(t, 3, 2)
	name := wallpaperStoredName(data, "png")
	h.pick(writtenWallpaperSource(t, "chosen.png", data))
	if view := h.chooseTarget(target); view.State != wallpaper.StateOK || view.Block.File != name {
		t.Fatalf("a Host import failed because preferences cannot be saved: %+v", view)
	}
	if got := h.prefs.Settings().Appearance.Wallpaper; got != initial {
		t.Fatalf("a Host import changed preferences: %+v", got)
	}
	if !h.rt.HasOverride(host) {
		t.Fatal("a Host import with a preferences save error left no override")
	}
}
