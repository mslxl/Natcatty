package plugindirectory_test

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/mslxl/natcatty/adapters/plugindirectory"
	"github.com/mslxl/natcatty/adapters/pluginpackage"
	appplugin "github.com/mslxl/natcatty/application/plugin"
)

var archiveTime = time.Date(2024, 5, 6, 7, 8, 10, 0, time.UTC)

// writeTestArchive builds a deterministic .natplug archive with sorted entries
// and one fixed timestamp, matching the release tool's layout.
func writeTestArchive(t *testing.T, files map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin.natplug")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetModTime(archiveTime)
		header.SetMode(0o644)
		part, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(files[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func selectedDirectory(t *testing.T, version string) string {
	return selectedPackage(t, "acme.alpha", version)
}

func selectedPackage(t *testing.T, id, version string) string {
	t.Helper()
	root := t.TempDir()
	return writePackage(t, root, "selected", manifestTOML(id, version))
}

func requireNonRoot(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce POSIX directory permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permission bits")
	}
}

func TestStageUpdateCopiesADirectoryIntoHiddenStaging(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	selected := selectedDirectory(t, "2.0.0")
	source := plugindirectory.New(root, nil)

	before, err := pluginpackage.DirectoryDigest(selected)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := source.StageUpdate(ctx, selected)
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	if staged.Manifest.ID != "acme.alpha" || staged.Manifest.Version != "2.0.0" {
		t.Fatalf("staged manifest = %+v", staged.Manifest)
	}
	if staged.Digest != before {
		t.Fatalf("staged digest = %q, want %q", staged.Digest, before)
	}
	if filepath.Dir(staged.Directory) != filepath.Join(root, ".staging") {
		t.Fatalf("staged directory = %q", staged.Directory)
	}
	if _, err := os.Stat(filepath.Join(staged.Directory,
		pluginpackage.DigestFile)); err != nil {
		t.Fatalf("staged digest file: %v", err)
	}
	if after, err := pluginpackage.DirectoryDigest(selected); err != nil || after != before {
		t.Fatalf("source changed during staging: %q, %v", after, err)
	}
	// Discovery never sees the hidden staging directory.
	entries, err := source.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(entries) != 1 || entries[0].Manifest.Version != "1.0.0" {
		t.Fatalf("Scan after staging = %+v", entries)
	}
}

func TestStageUpdateExtractsAnArchive(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	archive := writeTestArchive(t, map[string][]byte{
		"plugin.toml":  manifestTOML("acme.alpha", "2.0.0"),
		"plugin.wasm":  []byte(testModule),
		"i18n/en.toml": []byte("hello = \"Hello\"\n"),
	})
	staged, err := plugindirectory.New(root, nil).StageUpdate(ctx, archive)
	if err != nil {
		t.Fatalf("StageUpdate archive: %v", err)
	}
	if staged.Manifest.ID != "acme.alpha" || staged.Manifest.Version != "2.0.0" ||
		staged.Digest == "" {
		t.Fatalf("staged = %+v", staged)
	}
	if _, err := pluginpackage.ValidateDirectory(ctx, staged.Directory, nil); err != nil {
		t.Fatalf("staged archive tree is invalid: %v", err)
	}
}

func TestStageUpdateRefusesAReadOnlyRoot(t *testing.T) {
	requireNonRoot(t)
	root := t.TempDir()
	selected := selectedDirectory(t, "2.0.0")
	if err := os.Chmod(root, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })

	_, err := plugindirectory.New(root, nil).StageUpdate(context.Background(), selected)
	var readOnly *appplugin.ReadOnlyAppDirectoryError
	if !errors.As(err, &readOnly) ||
		!errors.Is(err, appplugin.ErrReadOnlyAppDirectory) {
		t.Fatalf("StageUpdate on read-only root = %v", err)
	}
}

func TestStageUpdateRejectsAnInvalidSelectedPackage(t *testing.T) {
	root := t.TempDir()
	selected := selectedDirectory(t, "2.0.0")
	if err := os.WriteFile(filepath.Join(selected, "plugin.wasm"),
		[]byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := plugindirectory.New(root, nil).StageUpdate(context.Background(), selected)
	if err == nil {
		t.Fatal("StageUpdate accepted an invalid package")
	}
	if _, statErr := os.Stat(filepath.Join(root, ".staging")); !os.IsNotExist(statErr) {
		t.Fatalf("invalid package left staging behind: %v", statErr)
	}
}

func TestReplacePackageSwapsAtomicallyAndKeepsTheOldUntilApproved(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	selected := selectedDirectory(t, "2.0.0")
	source := plugindirectory.New(root, nil)
	staged, err := source.StageUpdate(ctx, selected)
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}

	// The staged bytes stay hidden and the installed package keeps running
	// until publication is approved.
	entries, err := source.Scan(ctx)
	if err != nil || len(entries) != 1 || entries[0].Manifest.Version != "1.0.0" {
		t.Fatalf("Scan while staged = %+v, %v", entries, err)
	}

	if err := source.ReplacePackage(ctx, staged.Directory, target,
		staged.Digest); err != nil {
		t.Fatalf("ReplacePackage: %v", err)
	}
	if _, err := os.Stat(staged.Directory); !os.IsNotExist(err) {
		t.Fatalf("staged directory survived publication: %v", err)
	}
	digest, err := pluginpackage.DirectoryDigest(target)
	if err != nil {
		t.Fatal(err)
	}
	if digest != staged.Digest {
		t.Fatalf("published digest = %q, want %q", digest, staged.Digest)
	}
	entries, err = source.Scan(ctx)
	if err != nil || len(entries) != 1 || entries[0].Manifest.Version != "2.0.0" {
		t.Fatalf("Scan after publication = %+v, %v", entries, err)
	}
}

func TestReplacePackageRefusesAChangedStagedDigest(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	source := plugindirectory.New(root, nil)
	staged, err := source.StageUpdate(ctx, selectedDirectory(t, "2.0.0"))
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	err = source.ReplacePackage(ctx, staged.Directory, target, "not-the-approved-digest")
	if err == nil {
		t.Fatal("ReplacePackage published a digest that was not approved")
	}
	entries, scanErr := source.Scan(ctx)
	if scanErr != nil || len(entries) != 1 || entries[0].Manifest.Version != "1.0.0" {
		t.Fatalf("old package changed after refusal: %+v, %v", entries, scanErr)
	}
	if _, statErr := os.Stat(staged.Directory); statErr != nil {
		t.Fatalf("staged copy was removed before approval: %v", statErr)
	}
}

func TestReplacePackageRefusesPathsOutsideTheRoot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	source := plugindirectory.New(root, nil)
	staged, err := source.StageUpdate(ctx, selectedDirectory(t, "2.0.0"))
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "package"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := source.ReplacePackage(ctx, filepath.Join(outside, "package"),
		target, staged.Digest); err == nil {
		t.Fatal("ReplacePackage accepted a staged path outside the root")
	}
	if err := source.ReplacePackage(ctx, staged.Directory,
		filepath.Join(outside, "target"), staged.Digest); err == nil {
		t.Fatal("ReplacePackage accepted a target outside the root")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target changed after refusal: %v", err)
	}
}

// TestReconcilePackagesRestoresABackupFromAnInterruptedSwap simulates a crash
// after the current package was moved aside but before the staged tree was
// renamed into place. The next reconciliation must put the old package back.
func TestReconcilePackagesRestoresABackupFromAnInterruptedSwap(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	stageRoot := filepath.Join(root, ".staging")
	if err := os.MkdirAll(stageRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := writePackage(t, stageRoot, "package-stale",
		manifestTOML("acme.alpha", "2.0.0"))
	backup := filepath.Join(stageRoot, "acme.alpha.backup")
	if err := os.Rename(target, backup); err != nil {
		t.Fatal(err)
	}
	source := plugindirectory.New(root, nil)

	if err := source.ReconcilePackages(ctx, nil); err != nil {
		t.Fatalf("ReconcilePackages: %v", err)
	}
	entries, err := source.Scan(ctx)
	if err != nil || len(entries) != 1 || entries[0].Manifest.Version != "1.0.0" {
		t.Fatalf("Scan after recovery = %+v, %v", entries, err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup survived recovery: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale staged package survived recovery: %v", err)
	}
}

// TestReconcilePackagesRemovesABackupAfterPublishedSwap simulates a crash after
// the staged tree was published but before the backup was cleaned up.
func TestReconcilePackagesRemovesABackupAfterPublishedSwap(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "2.0.0"))
	stageRoot := filepath.Join(root, ".staging")
	if err := os.MkdirAll(stageRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := writePackage(t, stageRoot, "acme.alpha.backup",
		manifestTOML("acme.alpha", "1.0.0"))
	source := plugindirectory.New(root, nil)

	if err := source.ReconcilePackages(ctx, nil); err != nil {
		t.Fatalf("ReconcilePackages: %v", err)
	}
	entries, err := source.Scan(ctx)
	if err != nil || len(entries) != 1 || entries[0].Manifest.Version != "2.0.0" {
		t.Fatalf("Scan after cleanup = %+v, %v", entries, err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("completed backup survived recovery: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("published target changed: %v", err)
	}
}

// TestReplacePackageRestoresItsOwnLeftoverBackup proves an interrupted swap
// for this target is repaired by publication itself, without a global
// reconciliation pass.
func TestReplacePackageRestoresItsOwnLeftoverBackup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	stageRoot := filepath.Join(root, ".staging")
	if err := os.MkdirAll(stageRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(stageRoot, "acme.alpha.backup")
	if err := os.Rename(target, backup); err != nil {
		t.Fatal(err)
	}
	source := plugindirectory.New(root, nil)
	staged, err := source.StageUpdate(ctx, selectedDirectory(t, "2.0.0"))
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}

	if err := source.ReplacePackage(ctx, staged.Directory, target,
		staged.Digest); err != nil {
		t.Fatalf("ReplacePackage over a leftover backup: %v", err)
	}
	entries, err := source.Scan(ctx)
	if err != nil || len(entries) != 1 || entries[0].Manifest.Version != "2.0.0" {
		t.Fatalf("Scan after recovery = %+v, %v", entries, err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup survived publication: %v", err)
	}
}

// TestReplacePackageLeavesAnotherOpenReviewsStagedTree proves publication of
// one package does not run global staging cleanup: another plugin's review
// bytes must survive so its own Apply can still publish them.
func TestReplacePackageLeavesAnotherOpenReviewsStagedTree(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	targetA := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	targetB := writePackage(t, root, "acme.beta", manifestTOML("acme.beta", "1.0.0"))
	source := plugindirectory.New(root, nil)
	stagedA, err := source.StageUpdate(ctx, selectedPackage(t, "acme.alpha", "2.0.0"))
	if err != nil {
		t.Fatalf("StageUpdate alpha: %v", err)
	}
	stagedB, err := source.StageUpdate(ctx, selectedPackage(t, "acme.beta", "2.0.0"))
	if err != nil {
		t.Fatalf("StageUpdate beta: %v", err)
	}

	if err := source.ReplacePackage(ctx, stagedA.Directory, targetA,
		stagedA.Digest); err != nil {
		t.Fatalf("ReplacePackage alpha: %v", err)
	}
	if _, err := os.Stat(stagedB.Directory); err != nil {
		t.Fatalf("another open review's staged tree was deleted: %v", err)
	}
	if digest, err := pluginpackage.DirectoryDigest(stagedB.Directory); err != nil ||
		digest != stagedB.Digest {
		t.Fatalf("staged beta tree = %q, %v; want %q", digest, err, stagedB.Digest)
	}
	if err := source.ReplacePackage(ctx, stagedB.Directory, targetB,
		stagedB.Digest); err != nil {
		t.Fatalf("ReplacePackage beta after alpha: %v", err)
	}
	entries, err := source.Scan(ctx)
	if err != nil || len(entries) != 2 {
		t.Fatalf("Scan after both publications = %+v, %v", entries, err)
	}
	for _, entry := range entries {
		if entry.Manifest.Version != "2.0.0" {
			t.Fatalf("published package = %+v", entry)
		}
	}
}

func TestDiscardStagedOnlyRemovesStaging(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	target := writePackage(t, root, "acme.alpha", manifestTOML("acme.alpha", "1.0.0"))
	source := plugindirectory.New(root, nil)
	staged, err := source.StageUpdate(ctx, selectedDirectory(t, "2.0.0"))
	if err != nil {
		t.Fatalf("StageUpdate: %v", err)
	}
	if err := source.DiscardStaged(ctx, target); err == nil {
		t.Fatal("DiscardStaged accepted the installed package path")
	}
	if err := source.DiscardStaged(ctx, staged.Directory); err != nil {
		t.Fatalf("DiscardStaged: %v", err)
	}
	if _, err := os.Stat(staged.Directory); !os.IsNotExist(err) {
		t.Fatalf("staged directory survived discard: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("discard touched the installed package: %v", err)
	}
}
