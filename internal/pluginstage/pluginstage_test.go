package pluginstage_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	adapterpluginpackage "github.com/mslxl/natcatty/adapters/pluginpackage"
	"github.com/mslxl/natcatty/internal/pluginstage"
	"github.com/mslxl/natcatty/internal/testutil"
)

func copyTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.WalkDir(source, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, current)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		return os.WriteFile(destination, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatalf("copy %s: %v", source, err)
	}
}

func writeFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func workerDigest(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// stageFixture builds a source package from the counter-view sample and adds
// one asset and one worker asset beside the runtime files.
func stageFixture(t *testing.T) (source, root, expected string) {
	t.Helper()
	source = filepath.Join(t.TempDir(), "source")
	copyTree(t, filepath.Join(testutil.ModuleRoot(t), "sdk", "samples", "counter-view"),
		source)
	worker := "worker-bytes"
	writeFile(t, filepath.Join(source, "assets", "note.txt"), []byte("note"), 0o644)
	writeFile(t, filepath.Join(source, "remote-worker", "worker-linux-amd64"),
		[]byte(worker), 0o644)
	writeFile(t, filepath.Join(source, "remote-worker", "digests.txt"),
		[]byte("amd64="+workerDigest(worker)+"\n"), 0o644)
	root = t.TempDir()
	expected = filepath.Join(t.TempDir(), "plugins.expected.json")
	return source, root, expected
}

func stage(t *testing.T, source, root, expected string) pluginstage.Result {
	t.Helper()
	result, err := pluginstage.Stage(pluginstage.Options{
		Source: source, Root: root, Expected: expected,
	})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	return result
}

func TestStageSelectsOnlyTheRuntimeClosure(t *testing.T) {
	source, root, expected := stageFixture(t)
	result := stage(t, source, root, expected)

	want := []string{
		"assets/note.txt",
		"i18n/en.toml",
		"plugin.toml",
		"plugin.wasm",
		"remote-worker/digests.txt",
		"remote-worker/worker-linux-amd64",
	}
	if strings.Join(result.Files, ",") != strings.Join(want, ",") {
		t.Fatalf("closure = %v, want %v", result.Files, want)
	}
	if result.ID != "acme.counter-view" || result.Version != "1.0.0" {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Workers) != 1 || result.Workers[0].Arch != "amd64" {
		t.Fatalf("workers = %+v", result.Workers)
	}

	target := filepath.Join(root, pluginstage.PluginsDir, "acme.counter-view")
	for _, name := range want {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(name))); err != nil {
			t.Fatalf("staged %s is missing: %v", name, err)
		}
	}
	for _, name := range []string{"src/main.c", "build.sh"} {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(name))); !os.IsNotExist(err) {
			t.Fatalf("source-only %s entered the staged package: %v", name, err)
		}
	}
	deployed, err := os.ReadFile(filepath.Join(target, adapterpluginpackage.DigestFile))
	if err != nil {
		t.Fatalf("read digest: %v", err)
	}
	if strings.TrimSpace(string(deployed)) != result.Digest {
		t.Fatalf("package.sha256 = %q, want %s", deployed, result.Digest)
	}
	if _, err := adapterpluginpackage.ValidateDirectory(t.Context(), target,
		nil); err != nil {
		t.Fatalf("staged package is invalid: %v", err)
	}
	workers, err := adapterpluginpackage.ValidateWorkerAssets(target)
	if err != nil || len(workers) != 1 {
		t.Fatalf("staged workers = %+v, %v", workers, err)
	}

	document, err := pluginstage.LoadExpected(expected)
	if err != nil {
		t.Fatalf("LoadExpected: %v", err)
	}
	if len(document.Packages) != 1 {
		t.Fatalf("declaration = %+v", document.Packages)
	}
	declared := document.Packages[0]
	if declared.ID != result.ID || declared.Version != result.Version ||
		declared.SHA256 != result.Digest {
		t.Fatalf("declared = %+v, result = %+v", declared, result)
	}
	if len(declared.Workers) != 1 ||
		declared.Workers[0].Path != "remote-worker/worker-linux-amd64" ||
		declared.Workers[0].SHA256 != workerDigest("worker-bytes") {
		t.Fatalf("declared workers = %+v", declared.Workers)
	}
}

func TestStageRefreshesAnExistingDeclaration(t *testing.T) {
	source, root, expected := stageFixture(t)
	writeFile(t, expected, []byte(`{
  "$comment": "keep me",
  "packages": [
    {"id": "other.package", "version": "9.9.9", "sha256": "`+strings.Repeat("a", 64)+`"}
  ]
}
`), 0o644)
	result := stage(t, source, root, expected)
	document, err := pluginstage.LoadExpected(expected)
	if err != nil {
		t.Fatalf("LoadExpected: %v", err)
	}
	if document.Comment != "keep me" {
		t.Fatalf("comment = %q", document.Comment)
	}
	if len(document.Packages) != 2 || document.Packages[0].ID != "acme.counter-view" ||
		document.Packages[1].ID != "other.package" {
		t.Fatalf("packages = %+v", document.Packages)
	}
	if document.Packages[0].SHA256 != result.Digest {
		t.Fatalf("staged package was not refreshed: %+v", document.Packages[0])
	}
}

func TestCheckStaleDetectsSourceDrift(t *testing.T) {
	source, root, expected := stageFixture(t)
	stage(t, source, root, expected)
	options := pluginstage.Options{Source: source, Root: root, Expected: expected}
	if _, err := pluginstage.CheckStale(options); err != nil {
		t.Fatalf("fresh staging is stale: %v", err)
	}
	writeFile(t, filepath.Join(source, "assets", "note.txt"), []byte("changed"), 0o644)
	if _, err := pluginstage.CheckStale(options); err == nil ||
		!strings.Contains(err.Error(), "stale") {
		t.Fatalf("source drift = %v", err)
	}
	refreshed := stage(t, source, root, expected)
	if _, err := pluginstage.CheckStale(options); err != nil {
		t.Fatalf("re-staged package is stale: %v", err)
	}
	if refreshed.Digest == "" {
		t.Fatal("re-staging produced no digest")
	}
}

func TestCheckStaleDetectsADeclarationDrift(t *testing.T) {
	source, root, expected := stageFixture(t)
	stage(t, source, root, expected)
	document, err := pluginstage.LoadExpected(expected)
	if err != nil {
		t.Fatalf("LoadExpected: %v", err)
	}
	document.Packages[0].SHA256 = strings.Repeat("0", 64)
	if err := pluginstage.WriteExpected(expected, document); err != nil {
		t.Fatalf("WriteExpected: %v", err)
	}
	if _, err := pluginstage.CheckStale(pluginstage.Options{
		Source: source, Root: root, Expected: expected,
	}); err == nil || !strings.Contains(err.Error(), "declared") {
		t.Fatalf("declaration drift = %v", err)
	}
}

func TestStageFailsClosed(t *testing.T) {
	t.Run("missing module", func(t *testing.T) {
		source, root, expected := stageFixture(t)
		if err := os.Remove(filepath.Join(source, "plugin.wasm")); err != nil {
			t.Fatal(err)
		}
		if _, err := pluginstage.Stage(pluginstage.Options{
			Source: source, Root: root, Expected: expected,
		}); err == nil || !strings.Contains(err.Error(), "module") {
			t.Fatalf("missing module = %v", err)
		}
	})
	t.Run("altered module", func(t *testing.T) {
		source, root, expected := stageFixture(t)
		writeFile(t, filepath.Join(source, "plugin.wasm"), []byte("tampered"), 0o644)
		if _, err := pluginstage.Stage(pluginstage.Options{
			Source: source, Root: root, Expected: expected,
		}); err == nil || !strings.Contains(err.Error(), "sha256") {
			t.Fatalf("altered module = %v", err)
		}
	})
	t.Run("altered worker", func(t *testing.T) {
		source, root, expected := stageFixture(t)
		writeFile(t, filepath.Join(source, "remote-worker", "worker-linux-amd64"),
			[]byte("tampered"), 0o644)
		if _, err := pluginstage.Stage(pluginstage.Options{
			Source: source, Root: root, Expected: expected,
		}); err == nil || !strings.Contains(err.Error(), "sha256") {
			t.Fatalf("altered worker = %v", err)
		}
	})
	t.Run("missing worker record", func(t *testing.T) {
		source, root, expected := stageFixture(t)
		if err := os.Remove(filepath.Join(source, "remote-worker", "digests.txt")); err != nil {
			t.Fatal(err)
		}
		if _, err := pluginstage.Stage(pluginstage.Options{
			Source: source, Root: root, Expected: expected,
		}); err == nil || !strings.Contains(err.Error(), "digest record") {
			t.Fatalf("missing worker record = %v", err)
		}
	})
}

func TestStageIncludesAWebviewEntryDirectory(t *testing.T) {
	source := filepath.Join(t.TempDir(), "source")
	copyTree(t, filepath.Join(testutil.ModuleRoot(t), "sdk", "samples", "webview-view"),
		source)
	root := t.TempDir()
	expected := filepath.Join(t.TempDir(), "plugins.expected.json")
	result := stage(t, source, root, expected)
	for _, name := range []string{"ui/index.html", "ui/app.js", "ui/style.css"} {
		found := false
		for _, file := range result.Files {
			if file == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s is missing from %v", name, result.Files)
		}
	}
	for _, file := range result.Files {
		if strings.HasPrefix(file, "src/") || file == "build.sh" {
			t.Fatalf("source-only %s entered the closure", file)
		}
	}
}

// webviewSample copies the webview sample and rewrites its manifest, so a test
// can declare an empty entry or an embedded node without touching the sample.
func webviewSample(t *testing.T, replacements ...string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "source")
	copyTree(t, filepath.Join(testutil.ModuleRoot(t), "sdk", "samples", "webview-view"),
		source)
	path := filepath.Join(source, "plugin.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample manifest: %v", err)
	}
	text := string(data)
	for i := 0; i+1 < len(replacements); i += 2 {
		if !strings.Contains(text, replacements[i]) {
			t.Fatalf("sample manifest does not contain %q", replacements[i])
		}
		text = strings.ReplaceAll(text, replacements[i], replacements[i+1])
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatalf("rewrite sample manifest: %v", err)
	}
	return source
}

func TestStageIncludesAnEmptyWebviewEntry(t *testing.T) {
	// An empty entry is valid: the domain defaults it to ui/index.html. The
	// staging closure must use that effective entry instead of skipping ui/.
	// A bridge alone would otherwise pull in ui/, so strip the bridges to
	// isolate the surface/effective-entry path: a regression that drops the
	// effective entry leaves entries empty, and the missing page below then
	// stages successfully instead of failing closed.
	source := webviewSample(t,
		"entry = \"ui/index.html\"\n", "",
		"bridge = [\"greet\", \"report\"]\n", "")
	root := t.TempDir()
	expected := filepath.Join(t.TempDir(), "plugins.expected.json")
	result := stage(t, source, root, expected)
	for _, name := range []string{"ui/index.html", "ui/app.js", "ui/style.css"} {
		found := false
		for _, file := range result.Files {
			if file == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("empty-entry webview omitted %s from %v", name, result.Files)
		}
	}
	// The defaulted entry must still be required: without it the effective-entry
	// handling is gone and staging would silently ship an incomplete package.
	if err := os.Remove(filepath.Join(source, "ui", "index.html")); err != nil {
		t.Fatalf("remove the defaulted page: %v", err)
	}
	if _, err := pluginstage.Stage(pluginstage.Options{
		Source: source, Root: root, Expected: expected,
	}); err == nil || !strings.Contains(err.Error(), "ui/index.html") {
		t.Fatalf("missing defaulted entry = %v", err)
	}
}

func TestStageIncludesUIPagesForARequiredWebviewPermission(t *testing.T) {
	// A native View may host a static embedded webview node while declaring an
	// empty bridge. The manifest still requires ui.webview, so the conventional
	// ui/ subtree must stage even though no View is a webview surface.
	nativeWithUIPermission := func(t *testing.T) string {
		t.Helper()
		return webviewSample(t,
			"surface = \"webview\"\nentry = \"ui/index.html\"\n", "",
			"bridge = [\"greet\", \"report\"]\n", "")
	}
	t.Run("embedded page is staged", func(t *testing.T) {
		source := nativeWithUIPermission(t)
		root := t.TempDir()
		expected := filepath.Join(t.TempDir(), "plugins.expected.json")
		result := stage(t, source, root, expected)
		for _, name := range []string{"ui/embed.html", "ui/embed.js"} {
			found := false
			for _, file := range result.Files {
				if file == name {
					found = true
				}
			}
			if !found {
				t.Fatalf("required ui.webview permission omitted %s from %v",
					name, result.Files)
			}
		}
	})
	t.Run("no ui directory still stages", func(t *testing.T) {
		// The permission declares intent, not the presence of pages: a package
		// with no ui/ and no declared entry must not be rejected.
		source := nativeWithUIPermission(t)
		if err := os.RemoveAll(filepath.Join(source, "ui")); err != nil {
			t.Fatalf("remove ui/: %v", err)
		}
		root := t.TempDir()
		expected := filepath.Join(t.TempDir(), "plugins.expected.json")
		result := stage(t, source, root, expected)
		for _, file := range result.Files {
			if strings.HasPrefix(file, "ui/") {
				t.Fatalf("staged %s without a source ui/ directory", file)
			}
		}
	})
}

func TestStageIncludesAnEmbeddedWebviewNodeDirectory(t *testing.T) {
	// A native View with a bridge hosts an embedded webview node that names
	// its own page under ui/. No View declares an entry here, so selecting by
	// Entry alone would drop the whole subtree.
	source := webviewSample(t, "surface = \"webview\"\nentry = \"ui/index.html\"\n", "")
	root := t.TempDir()
	expected := filepath.Join(t.TempDir(), "plugins.expected.json")
	result := stage(t, source, root, expected)
	for _, name := range []string{"ui/embed.html", "ui/embed.js", "ui/index.html"} {
		found := false
		for _, file := range result.Files {
			if file == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("embedded-node webview omitted %s from %v", name, result.Files)
		}
	}
}

func TestStageRejectsAMissingEffectiveWebviewEntry(t *testing.T) {
	tests := []struct {
		name         string
		replacements []string
	}{
		{
			name:         "empty entry defaults to ui/index.html",
			replacements: []string{"entry = \"ui/index.html\"\n", ""},
		},
		{
			name:         "explicit entry",
			replacements: nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := webviewSample(t, test.replacements...)
			if err := os.Remove(filepath.Join(source, "ui", "index.html")); err != nil {
				t.Fatalf("remove the page: %v", err)
			}
			root := t.TempDir()
			expected := filepath.Join(t.TempDir(), "plugins.expected.json")
			_, err := pluginstage.Stage(pluginstage.Options{
				Source: source, Root: root, Expected: expected,
			})
			if err == nil || !strings.Contains(err.Error(), "ui/index.html") {
				t.Fatalf("missing effective entry = %v", err)
			}
		})
	}
}

func TestStageRejectsSymlinksInTheClosure(t *testing.T) {
	source, root, expected := stageFixture(t)
	if err := os.Symlink("note.txt", filepath.Join(source, "assets", "link.txt")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	if _, err := pluginstage.Stage(pluginstage.Options{
		Source: source, Root: root, Expected: expected,
	}); err == nil || !strings.Contains(err.Error(), "symbolic") {
		t.Fatalf("symlink in the closure = %v", err)
	}
}

func TestStageRejectsASymlinkedRuntimeDirectory(t *testing.T) {
	// A top-level runtime directory replaced by a symlink used to be skipped:
	// WalkDir reports the link without descending, and the directory-only
	// include predicate is false for it. The staged tree then looked complete
	// while the assets it should carry were absent.
	for _, name := range []string{"ui", "assets", "remote-worker"} {
		t.Run(name, func(t *testing.T) {
			source, root, expected := stageFixture(t)
			external := filepath.Join(t.TempDir(), "external")
			writeFile(t, filepath.Join(external, "index.html"), []byte("page"), 0o644)
			target := filepath.Join(source, name)
			if err := os.RemoveAll(target); err != nil {
				t.Fatalf("clear %s: %v", name, err)
			}
			if err := os.Symlink(external, target); err != nil {
				t.Skipf("symlinks are unavailable: %v", err)
			}
			_, err := pluginstage.Stage(pluginstage.Options{
				Source: source, Root: root, Expected: expected,
			})
			if err == nil || !strings.Contains(err.Error(), "symbolic") ||
				!strings.Contains(err.Error(), name) {
				t.Fatalf("symlinked %s directory = %v", name, err)
			}
		})
	}
}

func TestDeclarationRoundTripsJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plugins.expected.json")
	document := pluginstage.ExpectedDocument{Packages: []pluginstage.ExpectedPackage{
		{ID: "z.pkg", Version: "1.0.0", SHA256: strings.Repeat("b", 64)},
		{ID: "a.pkg", Version: "2.0.0", SHA256: strings.Repeat("c", 64)},
	}}
	if err := pluginstage.WriteExpected(path, document); err != nil {
		t.Fatalf("WriteExpected: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("declaration is not JSON: %v", err)
	}
	loaded, err := pluginstage.LoadExpected(path)
	if err != nil {
		t.Fatalf("LoadExpected: %v", err)
	}
	if len(loaded.Packages) != 2 || loaded.Packages[0].ID != "a.pkg" ||
		loaded.Packages[1].ID != "z.pkg" {
		t.Fatalf("packages are not sorted: %+v", loaded.Packages)
	}
}
