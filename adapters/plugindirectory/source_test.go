package plugindirectory_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/adapters/plugindirectory"
	"github.com/mslxl/natcatty/adapters/pluginpackage"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

const testModule = "module"

// moduleRoot returns the directory holding go.mod. Adapters may not import
// internal/testutil, so the fixture lookup keeps its own copy.
func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func moduleHash() string {
	sum := sha256.Sum256([]byte(testModule))
	return hex.EncodeToString(sum[:])
}

func manifestTOML(id, version string) []byte {
	return []byte(fmt.Sprintf(`manifest_version = 1
id = %q
name = "Test %s"
version = %q
plugin_api = "^0.1"
abi = 1
default_locale = "en"

[wasm]
path = "plugin.wasm"
sha256 = %q
memory_max_mib = 64

[permissions]
required = ["commands"]
optional = []
`,
		id, id, version, moduleHash()))
}

// writePackage writes one unpacked package with a matching tree digest.
func writePackage(t *testing.T, root, name string, manifest []byte) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(dir, "i18n"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"plugin.toml":  manifest,
		"plugin.wasm":  []byte(testModule),
		"i18n/en.toml": []byte("hello = \"Hello\"\n"),
	}
	for file, data := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(file)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, pluginpackage.DigestFile),
		[]byte(digest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestScanDiscoversValidPackagesInNameOrder(t *testing.T) {
	root := t.TempDir()
	writePackage(t, root, "acme.beta", manifestTOML("acme.beta", "2.0.0"))
	writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	if err := os.MkdirAll(filepath.Join(root, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := plugindirectory.New(root, nil).Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("Scan = %+v", entries)
	}
	if entries[0].ID != "acme.alpha" || entries[1].ID != "acme.beta" {
		t.Fatalf("entry order = %q, %q", entries[0].ID, entries[1].ID)
	}
	for _, entry := range entries {
		if entry.Problem != "" {
			t.Fatalf("entry %s problem = %q", entry.ID, entry.Problem)
		}
		if entry.Digest == "" || entry.Manifest.Version == "" {
			t.Fatalf("entry %s = %+v", entry.ID, entry)
		}
		if !strings.HasSuffix(filepath.ToSlash(entry.Directory), "/plugins/"+entry.ID) &&
			filepath.Base(entry.Directory) != entry.ID {
			t.Fatalf("entry directory = %q", entry.Directory)
		}
	}
}

func TestScanReportsMalformedPackagesWithoutDroppingThem(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "acme.broken", manifestTOML("acme.broken", "1.0.0"))
	if err := os.WriteFile(filepath.Join(dir, "plugin.wasm"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := plugindirectory.New(root, nil).Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("Scan = %+v", entries)
	}
	entry := entries[0]
	if entry.Problem == "" || !strings.Contains(entry.Problem, "sha256") {
		t.Fatalf("problem = %q, want the module hash mismatch", entry.Problem)
	}
	if entry.ID != "acme.broken" || entry.Manifest.ID != "acme.broken" {
		t.Fatalf("malformed entry lost its best-effort identity: %+v", entry)
	}
	if entry.Digest == "" {
		t.Fatal("malformed entry lost the tree digest")
	}
}

func TestScanReportsADirectoryNameMismatch(t *testing.T) {
	root := t.TempDir()
	writePackage(t, root, "directory-name", manifestTOML("acme.identity", "1.0.0"))

	entries, err := plugindirectory.New(root, nil).Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != "acme.identity" {
		t.Fatalf("Scan = %+v", entries)
	}
	if !strings.Contains(entries[0].Problem, "does not match manifest id") {
		t.Fatalf("problem = %q, want the directory-name mismatch", entries[0].Problem)
	}
}

func TestScanOfAMissingRootIsEmpty(t *testing.T) {
	entries, err := plugindirectory.New(filepath.Join(t.TempDir(), "missing"), nil).
		Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("Scan = %+v", entries)
	}
}

func TestScanHonorsContextCancellation(t *testing.T) {
	root := t.TempDir()
	writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := plugindirectory.New(root, nil).Scan(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan error = %v, want context.Canceled", err)
	}
}

func TestRemovePackageRefusesPathsOutsideTheRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := plugindirectory.New(root, nil).RemovePackage(context.Background(), outside); err == nil {
		t.Fatal("RemovePackage accepted a directory outside its root")
	}
}

func TestRemovePackageRefusesAReadOnlyRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce POSIX directory permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permission bits")
	}
	root := t.TempDir()
	dir := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	source := plugindirectory.New(root, nil)
	if source.Writable() != true {
		t.Fatal("a fresh temporary directory is not writable")
	}
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
	if source.Writable() {
		t.Fatal("a 0555 directory reports writable")
	}
	err := source.RemovePackage(context.Background(), dir)
	var readOnly *appplugin.ReadOnlyAppDirectoryError
	if !errors.As(err, &readOnly) {
		t.Fatalf("RemovePackage error = %v, want ReadOnlyAppDirectoryError", err)
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Fatalf("the read-only package was removed: %v", statErr)
	}
}

func TestRemovePackageDeletesOneChild(t *testing.T) {
	root := t.TempDir()
	dir := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	source := plugindirectory.New(root, nil)
	if !source.Writable() {
		t.Skip("the temporary directory is not writable on this host")
	}
	if err := source.RemovePackage(context.Background(), dir); err != nil {
		t.Fatalf("RemovePackage: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("package still exists: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("RemovePackage removed the root: %v", err)
	}
}

// TestScanDiscoversTheCounterViewFixture proves discovery uses the shipped
// non-database sample package and validates it in place.
func TestScanDiscoversTheCounterViewFixture(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(moduleRoot(t), "sdk", "samples", "counter-view")
	dir := filepath.Join(root, "acme.counter-view")
	for _, name := range []string{"plugin.toml", "plugin.wasm", "i18n/en.toml"} {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, pluginpackage.DigestFile),
		[]byte(digest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := plugindirectory.New(root, nil).Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("Scan = %+v", entries)
	}
	entry := entries[0]
	if entry.Problem != "" {
		t.Fatalf("fixture problem = %q", entry.Problem)
	}
	if entry.ID != "acme.counter-view" || entry.Digest != digest {
		t.Fatalf("fixture entry = %+v", entry)
	}
	views := entry.Manifest.Contributions.Views
	if len(views) != 1 || views[0].ID != "counter" ||
		len(views[0].Placements) != len(domainplugin.Placements()) {
		t.Fatalf("fixture views = %+v", views)
	}
}
