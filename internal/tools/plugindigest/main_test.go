package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/adapters/pluginpackage"
	"github.com/mslxl/natcatty/internal/testutil"
)

// stageCounterView copies the shipped non-database sample package into a
// fresh directory, matching the files a release stages.
func stageCounterView(t *testing.T, root string) string {
	t.Helper()
	source := filepath.Join(testutil.ModuleRoot(t), "sdk", "samples", "counter-view")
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
	return dir
}

func runTool(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := run(args, &stdout, &stderr)
	return stdout.String(), err
}

// stageWithDigest stages the sample package and writes its digest file.
func stageWithDigest(t *testing.T, root string) (string, string) {
	t.Helper()
	dir := stageCounterView(t, root)
	if _, err := runTool(t, "-dir", dir, "-write"); err != nil {
		t.Fatalf("write digest: %v", err)
	}
	digest, err := pluginpackage.DirectoryDigest(dir)
	if err != nil {
		t.Fatalf("DirectoryDigest: %v", err)
	}
	return dir, digest
}

func TestWriteAndCheckTheCounterViewFixture(t *testing.T) {
	root := t.TempDir()
	dir, digest := stageWithDigest(t, root)
	output, err := runTool(t, "-root", root, "-check")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(output, "acme.counter-view 1.0.0 "+digest) {
		t.Fatalf("output = %q", output)
	}
	data, err := os.ReadFile(filepath.Join(dir, pluginpackage.DigestFile))
	if err != nil {
		t.Fatalf("digest file: %v", err)
	}
	if strings.TrimSpace(string(data)) != digest {
		t.Fatalf("digest file = %q, want %q", data, digest)
	}

	if err := os.WriteFile(filepath.Join(dir, "plugin.wasm"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runTool(t, "-dir", dir, "-check"); err == nil {
		t.Fatal("a tampered package passed the check")
	}
}

func TestRootSkipsHiddenEntriesAndStrayFiles(t *testing.T) {
	root := t.TempDir()
	stageWithDigest(t, root)
	if err := os.MkdirAll(filepath.Join(root, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := runTool(t, "-root", root, "-check")
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(output, "verified") {
		t.Fatalf("output = %q", output)
	}

	empty := t.TempDir()
	output, err = runTool(t, "-root", empty, "-check")
	if err != nil {
		t.Fatalf("empty root: %v", err)
	}
	if !strings.Contains(output, "no app-directory packages") {
		t.Fatalf("empty root output = %q", output)
	}
}

func TestRootRejectsTwoPackagesWithTheSameID(t *testing.T) {
	root := t.TempDir()
	dir, _ := stageWithDigest(t, root)
	duplicate := filepath.Join(root, "duplicate")
	if err := os.CopyFS(duplicate, os.DirFS(dir)); err != nil {
		t.Fatalf("copy package: %v", err)
	}
	_, err := runTool(t, "-root", root, "-check")
	if err == nil || !strings.Contains(err.Error(), "duplicate package id") {
		t.Fatalf("duplicate ids = %v, want a packaging error", err)
	}
}

func TestFlagsRequireOneSelectionAndOneAction(t *testing.T) {
	if _, err := runTool(t); err == nil {
		t.Fatal("no flags were accepted")
	}
	if _, err := runTool(t, "-dir", t.TempDir(), "-root", t.TempDir(),
		"-check"); err == nil {
		t.Fatal("both -dir and -root were accepted")
	}
	if _, err := runTool(t, "-dir", t.TempDir()); err == nil {
		t.Fatal("a missing action was accepted")
	}
	if _, err := runTool(t, "-root", filepath.Join(t.TempDir(), "missing"),
		"-check"); err == nil {
		t.Fatal("a missing root was accepted")
	}
	if _, err := runTool(t, "-root", filepath.Join(t.TempDir(), "missing"),
		"-write"); err == nil {
		t.Fatal("a write against a missing root was accepted")
	}
}
