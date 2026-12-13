package pluginpackage_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/adapters/pluginpackage"
)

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

// writePackageTree materializes files under a fresh directory. Every file is
// 0644 so the tree only fails the executable-bit rule when a test asks for it.
func writePackageTree(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// writeDigest computes the tree digest over the files the validator will hash
// and writes package.sha256, mirroring how a release stages a package.
func writeDigest(t *testing.T, dir string) string {
	t.Helper()
	digest, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, pluginpackage.DigestFile),
		[]byte(digest+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return digest
}

func TestValidateDirectoryAcceptsAWellFormedPackage(t *testing.T) {
	dir := writePackageTree(t, baseFiles(t))
	digest := writeDigest(t, dir)
	module := &moduleCheck{}

	result, err := pluginpackage.ValidateDirectory(context.Background(), dir, module)
	if err != nil {
		t.Fatalf("ValidateDirectory: %v", err)
	}
	if result.Manifest.ID != "acme.notes" || result.Manifest.Version != "1.0.0" {
		t.Fatalf("manifest = %+v", result.Manifest)
	}
	if result.Digest != digest {
		t.Fatalf("digest = %q, want %q", result.Digest, digest)
	}
	if module.calls != 1 || string(module.lastWASM) != "wasm-module" {
		t.Fatalf("module validator = %+v", module)
	}
	if module.lastMax != 64<<20 {
		t.Fatalf("memory max = %d, want 64 MiB", module.lastMax)
	}
}

func TestValidateDirectoryRequiresTheDigestFile(t *testing.T) {
	dir := writePackageTree(t, baseFiles(t))
	result, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	if err == nil {
		t.Fatal("a package without a digest file was accepted")
	}
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || invalid.Path != pluginpackage.DigestFile {
		t.Fatalf("error = %v, want a digest-file InvalidPackageError", err)
	}
	if result.Digest == "" {
		t.Fatal("the tree digest was not returned for the changed package comparison")
	}
}

func TestValidateDirectoryRejectsAContentDigestMismatch(t *testing.T) {
	dir := writePackageTree(t, baseFiles(t))
	writeDigest(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "assets", "readme.txt"),
		[]byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || invalid.Path != pluginpackage.DigestFile {
		t.Fatalf("error = %v, want a digest mismatch", err)
	}
	if !strings.Contains(err.Error(), "digest is") {
		t.Fatalf("error does not explain the digest mismatch: %v", err)
	}
}

func TestDirectoryDigestIgnoresHiddenEntriesAndTheDigestFile(t *testing.T) {
	dir := writePackageTree(t, baseFiles(t))
	first, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("metadata"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".cache", "entry"), []byte("entry"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest after hidden files: %v", err)
	}
	if first != second {
		t.Fatalf("hidden entries changed the digest: %q != %q", first, second)
	}
	writeDigest(t, dir)
	third, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest with the digest file: %v", err)
	}
	if first != third {
		t.Fatalf("the digest file changed its own digest: %q != %q", first, third)
	}
}

func TestValidateDirectoryRejectsExecutableFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file modes have no POSIX executable bit")
	}
	dir := writePackageTree(t, baseFiles(t))
	writeDigest(t, dir)
	if err := os.Chmod(filepath.Join(dir, "plugin.wasm"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "executable") {
		t.Fatalf("error = %v, want an executable-bit rejection", err)
	}
}

func TestValidateDirectoryRejectsSymlinks(t *testing.T) {
	dir := writePackageTree(t, baseFiles(t))
	writeDigest(t, dir)
	target := filepath.Join(dir, "plugin.wasm")
	link := filepath.Join(dir, "linked.wasm")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("error = %v, want a symlink rejection", err)
	}
}

func TestValidateDirectoryRejectsAMalformedManifest(t *testing.T) {
	files := baseFiles(t)
	files["plugin.toml"] = []byte("manifest_version = 1\nid = \"\"\n")
	dir := writePackageTree(t, files)
	writeDigest(t, dir)
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || invalid.Path != "plugin.toml" {
		t.Fatalf("error = %v, want a manifest rejection", err)
	}
}

func TestValidateDirectoryRejectsAModuleHashMismatch(t *testing.T) {
	files := baseFiles(t)
	other := sha256.Sum256([]byte("different-module"))
	files["plugin.toml"] = []byte(manifestText(hex.EncodeToString(other[:]),
		`required = ["commands"]`, ""))
	dir := writePackageTree(t, files)
	writeDigest(t, dir)
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "sha256 is") {
		t.Fatalf("error = %v, want a module hash mismatch", err)
	}
}

func TestValidateDirectoryRejectsAMissingDeclaredModule(t *testing.T) {
	files := baseFiles(t)
	delete(files, "plugin.wasm")
	dir := writePackageTree(t, files)
	writeDigest(t, dir)
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || invalid.Path != "plugin.wasm" {
		t.Fatalf("error = %v, want a missing module rejection", err)
	}
}

func TestValidateDirectoryPropagatesTheModuleValidationError(t *testing.T) {
	dir := writePackageTree(t, baseFiles(t))
	writeDigest(t, dir)
	module := &moduleCheck{err: errors.New("module exports a forbidden import")}
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, module)
	if err == nil || !strings.Contains(err.Error(), "forbidden import") {
		t.Fatalf("error = %v, want the validator's problem", err)
	}
	if module.calls != 1 {
		t.Fatalf("module validator calls = %d, want 1", module.calls)
	}
}

func TestValidateDirectoryRejectsAFilePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugin.natplug")
	if err := os.WriteFile(path, []byte("archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := pluginpackage.ValidateDirectory(context.Background(), path, nil)
	var invalid *pluginpackage.InvalidPackageError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("error = %v, want a not-a-directory rejection", err)
	}
}

func TestValidateDirectoryRejectsAnAlteredWorkerAsset(t *testing.T) {
	worker := []byte("worker-bytes")
	sum := sha256.Sum256(worker)
	files := baseFiles(t)
	files["remote-worker/worker-linux-amd64"] = worker
	files["remote-worker/digests.txt"] = []byte("amd64=" + hex.EncodeToString(sum[:]) + "\n")
	dir := writePackageTree(t, files)
	writeDigest(t, dir)
	if _, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil); err != nil {
		t.Fatalf("a well-formed worker asset was rejected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "remote-worker", "worker-linux-amd64"),
		[]byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Refresh the tree digest so only the worker record disagrees. Runtime
	// discovery validates worker assets too, so an altered worker fails here,
	// not only in the release check.
	writeDigest(t, dir)
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256 is") {
		t.Fatalf("altered worker asset = %v", err)
	}
}

func TestValidateDirectoryRejectsAWorkerWithoutARecord(t *testing.T) {
	files := baseFiles(t)
	files["remote-worker/worker-linux-amd64"] = []byte("worker-bytes")
	dir := writePackageTree(t, files)
	writeDigest(t, dir)
	_, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	if err == nil || !strings.Contains(err.Error(), "digest record is missing") {
		t.Fatalf("unrecorded worker asset = %v", err)
	}
}

// TestValidateDirectoryAcceptsTheCounterViewFixture proves the discovery path
// works with the shipped non-database sample package. The staging copies only
// the files the manifest licenses: the build script and C source are not part
// of the package and must not be hashed or shipped.
func TestValidateDirectoryAcceptsTheCounterViewFixture(t *testing.T) {
	source := filepath.Join(moduleRoot(t), "sdk", "samples", "counter-view")
	files := make(map[string][]byte)
	for _, name := range []string{"plugin.toml", "plugin.wasm", "i18n/en.toml"} {
		data, err := os.ReadFile(filepath.Join(source, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("read fixture %s: %v", name, err)
		}
		files[name] = data
	}
	dir := writePackageTree(t, files)
	writeDigest(t, dir)

	result, err := pluginpackage.ValidateDirectory(context.Background(), dir, nil)
	if err != nil {
		t.Fatalf("ValidateDirectory(fixture): %v", err)
	}
	if result.Manifest.ID != "acme.counter-view" ||
		result.Manifest.Version != "1.0.0" {
		t.Fatalf("fixture manifest = %+v", result.Manifest)
	}
	if len(result.Manifest.Contributions.Views) != 1 ||
		result.Manifest.Contributions.Views[0].ID != "counter" {
		t.Fatalf("fixture views = %+v", result.Manifest.Contributions.Views)
	}
}
