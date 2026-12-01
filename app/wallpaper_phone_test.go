package app

// Phone Wallpaper composition tests: the picker's temporary copy is staged
// durably before the import starts, the picker offers stills only (phones drop
// MIME types, so the filter is concrete extensions), and the phone media
// service enforces the static caps and rejects video. These tests run
// headlessly on every platform; the phone composition root only chooses the
// same service and pick seams.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appwallpaper "github.com/mslxl/natcatty/application/wallpaper"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// TestPhonePickStagesTheTemporaryCopy removes the picker's source copy right
// after staging, before the import runs, and still finds the Wallpaper stored:
// the staged bytes are what the import reads.
func TestPhonePickStagesTheTemporaryCopy(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	data := wallpaperPNG(t, 3, 2)
	source := writtenWallpaperSource(t, "picked.png", data)

	staged, problem := h.rt.stagePhonePick(source)
	if problem != wallpaper.ProblemNone {
		t.Fatalf("stagePhonePick problem = %q", problem)
	}
	if !strings.HasPrefix(filepath.Base(staged), wallpaperStagingPrefix) {
		t.Fatalf("staged file = %q, want the %q prefix", staged, wallpaperStagingPrefix)
	}
	if filepath.Dir(staged) != h.mediaDir {
		t.Fatalf("staged file dir = %q, want the media directory %q", filepath.Dir(staged), h.mediaDir)
	}

	// The picker's temporary copy can be reclaimed once the picker returns.
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(staged); err != nil || string(got) != string(data) {
		t.Fatalf("the staged copy did not survive the source: %v", err)
	}

	result, importProblem, err := h.rt.importStagedPhone(staged)
	if err != nil || importProblem != appwallpaper.ProblemNone {
		t.Fatalf("importStagedPhone = %q, %v", importProblem, err)
	}
	if _, err := os.Stat(h.svc.Path(result.Name)); err != nil {
		t.Fatalf("the stored Wallpaper is missing: %v", err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("the staged copy was not removed after the import: %v", err)
	}
}

// TestPhonePickRejectsAnOverLimitFileBeforeStaging keeps an oversized picker
// copy out of the media directory: the phone reports the static size cap
// inline and stages nothing.
func TestPhonePickRejectsAnOverLimitFileBeforeStaging(t *testing.T) {
	h := newWallpaperHarness(t, domainpreferences.Wallpaper{})
	source := writtenWallpaperSource(t, "large.png", wallpaperPNGHeader(2, 2))
	if err := os.Truncate(source, appwallpaper.MaxStaticFileBytes+1); err != nil {
		t.Fatal(err)
	}

	staged, problem := h.rt.stagePhonePick(source)
	if problem != wallpaper.ProblemTooLarge {
		t.Fatalf("stagePhonePick problem = %q, want %q", problem, wallpaper.ProblemTooLarge)
	}
	if staged != "" {
		t.Fatalf("stagePhonePick staged %q for an over-limit file", staged)
	}
	entries, err := os.ReadDir(h.mediaDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("media directory gained %v for a rejected pick", entries)
	}
}

// TestPhonePickerOffersWallpaperExtensions pins the picker filters: phones
// forward extensions and drop MIME types, so every offered format is concrete;
// the phone picker has no All-files filter, so video is never offered. The
// desktop keeps its All-files filter for choosing a file to be rejected.
func TestPhonePickerOffersWallpaperExtensions(t *testing.T) {
	m := locales.In("en")
	phone := wallpaperPickerFilters(m, false)
	if len(phone) != 1 || phone[0].Name != m.SettingsWallpaperTitle() {
		t.Fatalf("the phone picker filters = %+v, want the Wallpaper filter only", phone)
	}
	for _, ext := range []string{"png", "jpg", "jpeg", "webp", "gif", "apng"} {
		if !slices.Contains(phone[0].Extensions, ext) {
			t.Fatalf("the phone picker does not offer %q: %v", ext, phone[0].Extensions)
		}
	}
	for _, ext := range []string{"mp4", "mov", "*"} {
		if slices.Contains(phone[0].Extensions, ext) {
			t.Fatalf("the phone picker offers %q: %v", ext, phone[0].Extensions)
		}
	}

	desktop := wallpaperPickerFilters(m, true)
	if len(desktop) != 2 || !slices.Contains(desktop[1].Extensions, "*") {
		t.Fatalf("the desktop picker filters = %+v, want All files kept", desktop)
	}
	for _, ext := range []string{"mp4", "mov"} {
		if !slices.Contains(desktop[0].Extensions, ext) {
			t.Fatalf("the desktop picker does not offer %q: %v", ext, desktop[0].Extensions)
		}
	}
}

// TestPhoneVideoProblemNamesThePhone separates the two inline failures behind
// application-level video-unsupported: a phone import is refused before the
// copy, while a desktop whose system has no player fails at render. The phone
// controls say video is not supported there; the desktop names its media
// framework.
func TestPhoneVideoProblemNamesThePhone(t *testing.T) {
	phone := &wallpaperRuntime{svc: appwallpaper.NewService(t.TempDir(), appwallpaper.Limits{Phone: true})}
	if got := phone.uiProblem(appwallpaper.ProblemVideoUnsupported); got != wallpaper.ProblemVideoOnPhone {
		t.Fatalf("phone uiProblem(video unsupported) = %q, want %q", got, wallpaper.ProblemVideoOnPhone)
	}
	desktop := &wallpaperRuntime{svc: appwallpaper.NewService(t.TempDir(), appwallpaper.Limits{})}
	if got := desktop.uiProblem(appwallpaper.ProblemVideoUnsupported); got != wallpaper.ProblemVideoUnsupported {
		t.Fatalf("desktop uiProblem(video unsupported) = %q, want %q", got, wallpaper.ProblemVideoUnsupported)
	}
}

// TestPhoneWallpaperImportsAnimatedWebP runs an encoded animated WebP through
// the phone's Limits{Phone: true}: the import pre-scan describes it as
// animated media with the phone caps in force, feeding the same shared manager
// the desktop uses.
func TestPhoneWallpaperImportsAnimatedWebP(t *testing.T) {
	svc := appwallpaper.NewService(t.TempDir(), appwallpaper.Limits{Phone: true})
	data := wallpaperAnimatedWebP(t, 6, 4)
	result, problem, err := svc.Import(writtenWallpaperSource(t, "animated.webp", data))
	if err != nil || problem != appwallpaper.ProblemNone {
		t.Fatalf("Import = %+v, %q, %v", result, problem, err)
	}
	want := appwallpaper.MediaInfo{
		Kind: appwallpaper.MediaAnimated, Width: 6, Height: 4, Frames: 2,
		Duration: 110 * time.Millisecond, Pixels: 2 * 6 * 4,
	}
	if result.Info != want {
		t.Fatalf("info = %+v, want %+v", result.Info, want)
	}
}

// TestPhoneWallpaperServiceEnforcesStaticLimitsAndRejectsVideo runs the caps
// the phone composition passes through Limits{Phone: true}. Stills share the
// desktop caps; video is rejected as unsupported media rather than imported.
func TestPhoneWallpaperServiceEnforcesStaticLimitsAndRejectsVideo(t *testing.T) {
	svc := appwallpaper.NewService(t.TempDir(), appwallpaper.Limits{Phone: true})

	large := writtenWallpaperSource(t, "large.png", wallpaperPNGHeader(2, 2))
	if err := os.Truncate(large, appwallpaper.MaxStaticFileBytes+1); err != nil {
		t.Fatal(err)
	}
	mp4 := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom")

	cases := []struct {
		name    string
		source  string
		problem appwallpaper.Problem
	}{
		{"file size", large, appwallpaper.ProblemTooLarge},
		{"side", writtenWallpaperSource(t, "wide.png", wallpaperPNGHeader(8193, 2)), appwallpaper.ProblemDimension},
		{"pixels", writtenWallpaperSource(t, "dense.png", wallpaperPNGHeader(8000, 5000)), appwallpaper.ProblemTooManyPixels},
		{"video", writtenWallpaperSource(t, "clip.mp4", mp4), appwallpaper.ProblemVideoUnsupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, problem, err := svc.Import(c.source); err != nil || problem != c.problem {
				t.Fatalf("Import = %q, %v; want %q", problem, err, c.problem)
			}
		})
	}
}
