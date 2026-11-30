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
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apppreferences "github.com/mslxl/natcatty/application/preferences"
	appwallpaper "github.com/mslxl/natcatty/application/wallpaper"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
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
	prefs := apppreferences.NewService(store,
		apppreferences.WithChangeHook(func(current domainpreferences.Settings) {
			if h.rt != nil {
				h.rt.SyncGlobal(current.Appearance.Wallpaper)
			}
		}))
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

// choose runs Choose and waits for its inline state to settle.
func (h *wallpaperHarness) choose() wallpaper.ViewModel {
	h.t.Helper()
	target := wallpaper.Target{}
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
		{"unsupported", writtenWallpaperSource(t, "source.gif", []byte("GIF89a unsupported")), wallpaper.ProblemUnsupported},
		{"corrupt", writtenWallpaperSource(t, "source.png", []byte("\x89PNG\r\n\x1a\nshort")), wallpaper.ProblemCorrupt},
		{"dimension", writtenWallpaperSource(t, "wide.png", wallpaperPNGHeader(8193, 2)), wallpaper.ProblemDimension},
		{"pixels", writtenWallpaperSource(t, "dense.png", wallpaperPNGHeader(8000, 5000)), wallpaper.ProblemTooManyPixels},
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

	// The global slice ignores Host targets and nil edits; the override block
	// arrives with ticket 17.
	h.rt.Set(wallpaper.Target{Host: "host-1"}, func(block *domainpreferences.Wallpaper) {
		block.Opacity = 1
	})
	h.rt.Set(target, nil)
	if got := h.prefs.Settings().Appearance.Wallpaper; got != want {
		t.Fatalf("an ignored edit changed the block: %+v", got)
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
