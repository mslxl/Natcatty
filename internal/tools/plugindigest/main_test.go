package main

import (
	"bytes"
	"encoding/json"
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

func writeExpected(t *testing.T, packages ...expectedPackage) string {
	t.Helper()
	if packages == nil {
		packages = []expectedPackage{}
	}
	data, err := json.Marshal(map[string]any{"packages": packages})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plugins.expected.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func counterPackage(digest string) expectedPackage {
	return expectedPackage{
		ID: "acme.counter-view", Version: "1.0.0", SHA256: digest,
	}
}

func TestWriteAndCheckTheCounterViewFixture(t *testing.T) {
	root := t.TempDir()
	dir, digest := stageWithDigest(t, root)
	expected := writeExpected(t, counterPackage(digest))
	output, err := runTool(t, "-root", root, "-check", "-expected", expected)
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
	if _, err := runTool(t, "-dir", dir, "-check", "-expected", expected); err == nil {
		t.Fatal("a tampered package passed the release check")
	}
}

func TestRootSkipsHiddenEntriesAndStrayFiles(t *testing.T) {
	root := t.TempDir()
	_, digest := stageWithDigest(t, root)
	if err := os.MkdirAll(filepath.Join(root, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := runTool(t, "-root", root, "-check", "-expected",
		writeExpected(t, counterPackage(digest)))
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(output, "verified") {
		t.Fatalf("output = %q", output)
	}

	empty := t.TempDir()
	output, err = runTool(t, "-root", empty, "-check", "-expected",
		writeExpected(t))
	if err != nil {
		t.Fatalf("empty root: %v", err)
	}
	if !strings.Contains(output, "no app-directory packages") {
		t.Fatalf("empty root output = %q", output)
	}
}

func TestRootRejectsTwoPackagesWithTheSameID(t *testing.T) {
	root := t.TempDir()
	dir, digest := stageWithDigest(t, root)
	duplicate := filepath.Join(root, "duplicate")
	if err := os.CopyFS(duplicate, os.DirFS(dir)); err != nil {
		t.Fatalf("copy package: %v", err)
	}
	_, err := runTool(t, "-root", root, "-check", "-expected",
		writeExpected(t, counterPackage(digest)))
	if err == nil || !strings.Contains(err.Error(), "duplicate package id") {
		t.Fatalf("duplicate ids = %v, want a packaging error", err)
	}
}

func TestCheckFailsClosedWhenAPackageIsMissing(t *testing.T) {
	root := t.TempDir()
	_, digest := stageWithDigest(t, root)
	// The declaration names a package the tree does not contain.
	_, err := runTool(t, "-root", t.TempDir(), "-check", "-expected",
		writeExpected(t, counterPackage(digest)))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing declared package = %v", err)
	}

	// A missing root is an empty set, so a non-empty declaration still fails.
	_, err = runTool(t, "-root", filepath.Join(t.TempDir(), "missing"),
		"-check", "-expected", writeExpected(t, counterPackage(digest)))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing root with declared package = %v", err)
	}
	// A missing root with an empty declaration is complete.
	if _, err := runTool(t, "-root", filepath.Join(t.TempDir(), "missing"),
		"-check", "-expected", writeExpected(t)); err != nil {
		t.Fatalf("missing root with no declared packages: %v", err)
	}
}

func TestCheckFailsClosedOnAnUndeclaredPackage(t *testing.T) {
	root := t.TempDir()
	stageWithDigest(t, root)
	_, err := runTool(t, "-root", root, "-check", "-expected", writeExpected(t))
	if err == nil || !strings.Contains(err.Error(), "not declared") {
		t.Fatalf("undeclared package = %v", err)
	}
}

func TestCheckFailsClosedOnAVersionMismatch(t *testing.T) {
	root := t.TempDir()
	_, digest := stageWithDigest(t, root)
	declared := counterPackage(digest)
	declared.Version = "1.1.0"
	_, err := runTool(t, "-root", root, "-check", "-expected",
		writeExpected(t, declared))
	if err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("version mismatch = %v", err)
	}
}

func TestCheckFailsClosedOnADigestMismatch(t *testing.T) {
	root := t.TempDir()
	stageWithDigest(t, root)
	declared := counterPackage(strings.Repeat("0", 64))
	_, err := runTool(t, "-root", root, "-check", "-expected",
		writeExpected(t, declared))
	if err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("digest mismatch = %v", err)
	}
}

func TestCheckRequiresAMalformedDeclarationToFail(t *testing.T) {
	root := t.TempDir()
	_, digest := stageWithDigest(t, root)
	cases := map[string]string{
		"missing packages key": `{"$comment":"empty"}`,
		"invalid json":         `{"packages":[`,
		"unknown field":        `{"packages":[],"unexpected":true}`,
		"duplicate id":         `{"packages":[{"id":"acme.counter-view","version":"1.0.0","sha256":"` + digest + `"},{"id":"acme.counter-view","version":"1.0.0","sha256":"` + digest + `"}]}`,
		"missing id":           `{"packages":[{"version":"1.0.0","sha256":"` + digest + `"}]}`,
		"missing version":      `{"packages":[{"id":"acme.counter-view","sha256":"` + digest + `"}]}`,
		"invalid digest":       `{"packages":[{"id":"acme.counter-view","version":"1.0.0","sha256":"not-hex"}]}`,
		"trailing data":        `{"packages":[]} {}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "plugins.expected.json")
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := runTool(t, "-root", root, "-check", "-expected", path); err == nil {
				t.Fatalf("%s passed the release check", name)
			}
		})
	}
}

func TestCheckRequiresTheDeclaredPackageList(t *testing.T) {
	root := t.TempDir()
	if _, err := runTool(t, "-root", root, "-check"); err == nil {
		t.Fatal("a check without the declared package list was accepted")
	}
	if _, err := runTool(t, "-root", root, "-write", "-expected",
		writeExpected(t)); err == nil {
		t.Fatal("-expected was accepted without -check")
	}
	if _, err := runTool(t, "-root", filepath.Join(t.TempDir(), "missing"),
		"-write"); err == nil {
		t.Fatal("a write against a missing root was accepted")
	}
}

func TestFlagsRequireOneSelectionAndOneAction(t *testing.T) {
	if _, err := runTool(t); err == nil {
		t.Fatal("no flags were accepted")
	}
	if _, err := runTool(t, "-dir", t.TempDir(), "-root", t.TempDir(),
		"-check", "-expected", writeExpected(t)); err == nil {
		t.Fatal("both -dir and -root were accepted")
	}
	if _, err := runTool(t, "-dir", t.TempDir()); err == nil {
		t.Fatal("a missing action was accepted")
	}
	if _, err := runTool(t, "-root", filepath.Join(t.TempDir(), "missing"),
		"-check", "-expected", writeExpected(t)); err != nil {
		t.Fatalf("a missing root with an empty declaration: %v", err)
	}
}
