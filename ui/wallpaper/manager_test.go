package wallpaper

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// managerLogBuffer collects a decode goroutine's log lines safely.
type managerLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *managerLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *managerLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// managerTestSource is the renderer's read side for one stored file.
type managerTestSource struct {
	name  string
	path  string
	epoch uint64
}

func (s *managerTestSource) Global() domainpreferences.Wallpaper {
	return domainpreferences.Wallpaper{File: s.name, Opacity: 0.5}
}

func (s *managerTestSource) Effective(model.HostID) domainpreferences.Wallpaper {
	return s.Global()
}

func (s *managerTestSource) Info(string) (MediaInfo, bool) {
	return MediaInfo{Kind: MediaStill, Width: 3, Height: 3, Frames: 1, Pixels: 9}, true
}

func (s *managerTestSource) Path(string) string { return s.path }

func (s *managerTestSource) Epoch() uint64 { return s.epoch }

func (s *managerTestSource) VideoAllowed() bool { return true }

// A decode failure is a terminal result for the media epoch: repeated frames
// log once and stay base-only, and the file is decoded again only after the
// epoch changes.
func TestManagerRetriesADecodeFailureOnlyAfterTheEpochChanges(t *testing.T) {
	dir := t.TempDir()
	name := strings.Repeat("a", 64) + ".png"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := &managerTestSource{name: name, path: path, epoch: 1}
	finished := make(chan struct{}, 1)
	manager := NewManager(src, Options{Notify: func() { finished <- struct{}{} }})

	var logs managerLogBuffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	if bitmap, ok := manager.bitmap(name); ok || bitmap != nil {
		t.Fatal("a corrupt file produced a bitmap")
	}
	waitForManagerProblem(t, manager, name, ProblemCorrupt)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the failed decode did not notify its observers")
	}

	// Every later frame in the same epoch replays the failure without touching
	// the file again.
	for i := 0; i < 3; i++ {
		if bitmap, ok := manager.bitmap(name); ok || bitmap != nil {
			t.Fatal("a cached failure produced a bitmap")
		}
	}
	if got := strings.Count(logs.String(), name+" unavailable"); got != 1 {
		t.Fatalf("logged %d failures for one epoch:\n%s", got, logs.String())
	}

	// Repairing the bytes is not a media change: the failed result stands.
	if err := os.WriteFile(path, managerTestPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if bitmap, ok := manager.bitmap(name); ok || bitmap != nil {
		t.Fatal("a corrupt file was retried without a media change")
	}

	// A new epoch retries the decode and adopts the bitmap.
	src.epoch++
	if bitmap, ok := manager.bitmap(name); ok || bitmap != nil {
		t.Fatal("the retry decoded synchronously")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if bitmap, ok := manager.bitmap(name); ok {
			if bitmap == nil {
				t.Fatal("the adopted bitmap is nil")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the epoch change did not retry the decode")
		}
	}
	if problem := manager.Problem(name); problem != ProblemNone {
		t.Fatalf("after the retry problem = %q", problem)
	}
	if got := strings.Count(logs.String(), name+" unavailable"); got != 1 {
		t.Fatalf("the retry logged another failure:\n%s", logs.String())
	}
}

func waitForManagerProblem(t *testing.T, manager *Manager, name string, want Problem) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if problem := manager.Problem(name); problem == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("problem never became %q", want)
		}
		time.Sleep(time.Millisecond)
	}
}

func managerTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 3, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 3; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 90, B: 200, A: 255})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
