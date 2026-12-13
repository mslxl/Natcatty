// Package pluginstage stages an unpacked plugin package's runtime file closure
// into an install-relative resources root. The closure is derived from the
// package's own manifest: the manifest, the declared module, the i18n
// catalogs, package assets, worker assets, and the conventional ui/ runtime
// subtree for any webview View (including its effective entry) or embedded
// webview node. Source-only files (src/, csrc/, vendor/, testdata/, Cargo
// metadata, build scripts, documentation) never enter the closure.
//
// A package's committed working tree is a build input; the staged tree is what
// the host loads. Staging writes package.sha256 over the staged bytes and
// refreshes the release declaration, which is the only committed artifact of
// the process. Nothing here is specific to one package: it operates on the
// manifest contract and conventional runtime directories.
package pluginstage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	adapterpluginmanifest "github.com/mslxl/natcatty/adapters/pluginmanifest"
	adapterpluginpackage "github.com/mslxl/natcatty/adapters/pluginpackage"
	adapterwasm "github.com/mslxl/natcatty/adapters/wasm"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
)

const (
	// PluginsDir is the install-relative root the host discovers packages in.
	PluginsDir = "plugins"
	// DefaultExpectedComment heads a newly created declaration. An existing
	// file keeps its own comment.
	DefaultExpectedComment = "The complete app-directory package set this release ships. " +
		"Every package staged under resources/plugins or a platform resources directory " +
		"must be declared here with its version and tree digest (the value in " +
		"package.sha256); every declared package must be present."
)

// runtimeDirectories are the conventional package-data directories. Any other
// top-level entry is source-only unless the manifest names it (the module and a
// web-view entry) or the package declares a webview surface, which adds the
// conventional ui/ runtime subtree.
var runtimeDirectories = []string{"i18n", "assets", "remote-worker"}

// Options select one source package, the resources root to stage into, and the
// release declaration to refresh.
type Options struct {
	Source   string
	Root     string
	Expected string
}

// Result describes one staged package.
type Result struct {
	ID      string
	Version string
	Digest  string
	Files   []string
	Workers []adapterpluginpackage.WorkerAsset
}

// Stage computes the source package's runtime closure, writes it under
// Root/plugins/<id>, regenerates package.sha256, and upserts the package (with
// its worker assets) in the expected declaration.
func Stage(options Options) (Result, error) {
	if err := options.validate(); err != nil {
		return Result{}, err
	}
	files, manifest, workers, err := closure(options.Source)
	if err != nil {
		return Result{}, err
	}
	target := filepath.Join(options.Root, PluginsDir, manifest.ID)
	if err := os.RemoveAll(target); err != nil {
		return Result{}, fmt.Errorf("pluginstage: clear %s: %w", target, err)
	}
	digest, err := adapterpluginpackage.WriteDirectory(target, files)
	if err != nil {
		return Result{}, err
	}
	if err := writeDigestFile(target, digest); err != nil {
		return Result{}, err
	}
	if _, err := adapterpluginpackage.ValidateDirectory(context.Background(), target,
		adapterwasm.Validator{}); err != nil {
		return Result{}, fmt.Errorf("pluginstage: validate staged package: %w", err)
	}
	if _, err := adapterpluginpackage.ValidateWorkerAssets(target); err != nil {
		return Result{}, fmt.Errorf("pluginstage: validate worker assets: %w", err)
	}
	document, err := loadExpected(options.Expected)
	if err != nil {
		return Result{}, err
	}
	document.upsert(ExpectedPackage{
		ID:      manifest.ID,
		Version: manifest.Version,
		SHA256:  digest,
		Workers: expectedWorkers(workers),
	})
	if err := writeExpected(options.Expected, document); err != nil {
		return Result{}, err
	}
	return Result{
		ID:      manifest.ID,
		Version: manifest.Version,
		Digest:  digest,
		Files:   sortedFiles(files),
		Workers: workers,
	}, nil
}

// CheckStale fails when the staged tree, its digest file, or its declaration no
// longer match the source package's runtime closure. It writes nothing.
func CheckStale(options Options) (Result, error) {
	if err := options.validate(); err != nil {
		return Result{}, err
	}
	files, manifest, workers, err := closure(options.Source)
	if err != nil {
		return Result{}, err
	}
	digest := adapterpluginpackage.FilesDigest(files)
	target := filepath.Join(options.Root, PluginsDir, manifest.ID)
	staged, err := adapterpluginpackage.DirectoryDigest(target)
	if err != nil {
		return Result{}, fmt.Errorf("pluginstage: read staged package %s: %w", target, err)
	}
	if staged != digest {
		return Result{}, fmt.Errorf(
			"pluginstage: staged package %s is stale: source closure is %s, staged tree is %s; re-run staging",
			manifest.ID, digest, staged)
	}
	deployed, err := os.ReadFile(filepath.Join(target, adapterpluginpackage.DigestFile))
	if err != nil {
		return Result{}, fmt.Errorf("pluginstage: read %s digest: %w", manifest.ID, err)
	}
	if !strings.EqualFold(strings.TrimSpace(string(deployed)), digest) {
		return Result{}, fmt.Errorf(
			"pluginstage: %s package.sha256 is %q, source closure is %s",
			manifest.ID, strings.TrimSpace(string(deployed)), digest)
	}
	if _, err := adapterpluginpackage.ValidateDirectory(context.Background(), target,
		adapterwasm.Validator{}); err != nil {
		return Result{}, fmt.Errorf("pluginstage: validate staged package: %w", err)
	}
	stagedWorkers, err := adapterpluginpackage.ValidateWorkerAssets(target)
	if err != nil {
		return Result{}, fmt.Errorf("pluginstage: validate worker assets: %w", err)
	}
	if !sameWorkers(workers, stagedWorkers) {
		return Result{}, fmt.Errorf(
			"pluginstage: %s worker assets changed; re-run staging", manifest.ID)
	}
	document, err := loadExpected(options.Expected)
	if err != nil {
		return Result{}, err
	}
	declared, ok := document.packageFor(manifest.ID)
	if !ok {
		return Result{}, fmt.Errorf(
			"pluginstage: %s is not declared in %s", manifest.ID, options.Expected)
	}
	if declared.Version != manifest.Version {
		return Result{}, fmt.Errorf(
			"pluginstage: %s version is %s, declared %s", manifest.ID,
			manifest.Version, declared.Version)
	}
	if declared.SHA256 != digest {
		return Result{}, fmt.Errorf(
			"pluginstage: %s digest is %s, declared %s", manifest.ID,
			digest, declared.SHA256)
	}
	if !sameExpectedWorkers(expectedWorkers(workers), declared.Workers) {
		return Result{}, fmt.Errorf(
			"pluginstage: %s worker declaration is stale", manifest.ID)
	}
	return Result{
		ID:      manifest.ID,
		Version: manifest.Version,
		Digest:  digest,
		Files:   sortedFiles(files),
		Workers: workers,
	}, nil
}

func (o Options) validate() error {
	if strings.TrimSpace(o.Source) == "" {
		return errors.New("pluginstage: source package directory is required")
	}
	if strings.TrimSpace(o.Root) == "" {
		return errors.New("pluginstage: resources root is required")
	}
	if strings.TrimSpace(o.Expected) == "" {
		return errors.New("pluginstage: expected declaration path is required")
	}
	return nil
}

// closure reads the source package and returns only its runtime files.
func closure(source string) (map[string][]byte, domainplugin.Manifest, []adapterpluginpackage.WorkerAsset, error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, domainplugin.Manifest{}, nil, fmt.Errorf("pluginstage: %w", err)
	}
	if !info.IsDir() {
		return nil, domainplugin.Manifest{}, nil,
			fmt.Errorf("pluginstage: %s is not a directory", source)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(source, adapterpluginmanifest.ManifestFile))
	if err != nil {
		return nil, domainplugin.Manifest{}, nil,
			fmt.Errorf("pluginstage: read manifest: %w", err)
	}
	manifest, err := adapterpluginmanifest.Decode(bytes.NewReader(manifestBytes))
	if err != nil {
		return nil, domainplugin.Manifest{}, nil, err
	}
	if err := manifest.Validate(); err != nil {
		return nil, domainplugin.Manifest{}, nil, err
	}
	if filepath.Base(manifest.ID) != manifest.ID ||
		strings.ContainsAny(manifest.ID, `/\`) {
		return nil, domainplugin.Manifest{}, nil,
			fmt.Errorf("pluginstage: package id %q is not a directory name", manifest.ID)
	}
	include, keepDirectory, entries, err := runtimeSelection(manifest)
	if err != nil {
		return nil, domainplugin.Manifest{}, nil, err
	}
	files := make(map[string][]byte)
	err = filepath.WalkDir(source, func(current string, entry fs.DirEntry,
		walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("pluginstage: read %s: %w", current, walkErr)
		}
		if current == source {
			return nil
		}
		relative, err := filepath.Rel(source, current)
		if err != nil {
			return fmt.Errorf("pluginstage: resolve %s: %w", current, err)
		}
		slash := filepath.ToSlash(relative)
		// Reject every symbolic link, including a top-level entry that the
		// closure would otherwise not include. WalkDir does not descend into a
		// symlinked directory, so checking before the include predicate is the
		// only way to notice a runtime directory replaced by a link. A skipped
		// link would make the staged tree and its refreshed declaration
		// self-consistent while shipping an incomplete package.
		if entry.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("pluginstage: %s: symbolic links are not allowed", slash)
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if slash == adapterpluginpackage.DigestFile {
			return nil
		}
		if entry.IsDir() {
			if !keepDirectory(slash) {
				return filepath.SkipDir
			}
			return nil
		}
		if !include(slash) {
			return nil
		}
		fileInfo, err := entry.Info()
		if err != nil {
			return fmt.Errorf("pluginstage: stat %s: %w", slash, err)
		}
		if !fileInfo.Mode().IsRegular() {
			return fmt.Errorf("pluginstage: %s: only regular files are allowed", slash)
		}
		if fileInfo.Size() > adapterpluginpackage.MaxFileBytes {
			return fmt.Errorf("pluginstage: %s is above the %d byte limit",
				slash, adapterpluginpackage.MaxFileBytes)
		}
		data, err := os.ReadFile(current)
		if err != nil {
			return fmt.Errorf("pluginstage: read %s: %w", slash, err)
		}
		files[slash] = data
		return nil
	})
	if err != nil {
		return nil, domainplugin.Manifest{}, nil, err
	}
	for _, entry := range entries {
		if _, ok := files[entry]; !ok {
			return nil, domainplugin.Manifest{}, nil, fmt.Errorf(
				"pluginstage: declared web-view entry %q is missing from the package", entry)
		}
	}
	modulePath := path.Clean(manifest.Wasm.Path)
	moduleBytes, ok := files[modulePath]
	if !ok {
		return nil, domainplugin.Manifest{}, nil,
			fmt.Errorf("pluginstage: declared module %q is missing", manifest.Wasm.Path)
	}
	sum := sha256.Sum256(moduleBytes)
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, manifest.Wasm.SHA256) {
		return nil, domainplugin.Manifest{}, nil,
			fmt.Errorf("pluginstage: module %q sha256 is %s, manifest declares %s",
				modulePath, got, manifest.Wasm.SHA256)
	}
	workers, err := adapterpluginpackage.ValidateWorkerFiles(files)
	if err != nil {
		return nil, domainplugin.Manifest{}, nil, err
	}
	return files, manifest, workers, nil
}

// runtimeSelection builds the include predicate from the manifest. It accepts
// the manifest, the declared module, the conventional runtime directories, and
// every webview View's effective entry (an empty entry defaults to
// ui/index.html). A package that declares any webview surface, an embedded
// webview node, or the ui.webview permission ships the whole conventional ui/
// runtime subtree: an embedded node names its own page, so selecting by the
// View entry alone would miss it. A native View hosting an embedded node may
// declare neither a surface nor a bridge, leaving the permission as the only
// signal.
// keepDirectory descends only into a directory that is included or that
// contains an exactly named runtime file. entries lists every effective entry
// the staged closure must contain, so staging fails closed when one is absent.
func runtimeSelection(manifest domainplugin.Manifest) (
	include func(string) bool, keepDirectory func(string) bool,
	entries []string, err error) {
	exact := map[string]bool{
		adapterpluginmanifest.ManifestFile: true,
		path.Clean(manifest.Wasm.Path):     true,
	}
	directories := make(map[string]bool, len(runtimeDirectories)+1)
	for _, directory := range runtimeDirectories {
		directories[directory] = true
	}
	// A native View may host a static embedded webview node while declaring no
	// surface and an empty bridge, so the manifest's ui.webview permission is
	// the only signal that its pages live under ui/. Honor it as a trigger
	// alongside the surface and bridge checks, while keeping the conventional
	// whole-ui/ subtree.
	webview := manifest.Permissions.Declares(domainplugin.PermissionUIWebview)
	for _, view := range manifest.Contributions.Views {
		if view.Surface.Webview() {
			entry := view.EffectiveEntry()
			if !domainplugin.ValidWebviewEntry(entry) {
				return nil, nil, nil, fmt.Errorf(
					"pluginstage: web-view entry %q is not an .html page under ui/", entry)
			}
			entries = append(entries, entry)
			webview = true
		}
		// A native View may host an embedded webview node. Its pages live under
		// ui/ too, so the conventional subtree is the runtime closure.
		if len(view.Bridge) > 0 {
			webview = true
		}
	}
	if webview {
		directories["ui"] = true
	}
	include = func(slash string) bool {
		if exact[slash] {
			return true
		}
		for directory := range directories {
			if strings.HasPrefix(slash, directory+"/") {
				return true
			}
		}
		return false
	}
	keepDirectory = func(directory string) bool {
		if directories[directory] || include(directory) {
			return true
		}
		prefix := directory + "/"
		for name := range exact {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
		return false
	}
	return include, keepDirectory, entries, nil
}

func sortedFiles(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func writeDigestFile(directory, digest string) error {
	target := filepath.Join(directory, adapterpluginpackage.DigestFile)
	if err := os.WriteFile(target, []byte(digest+"\n"), 0o644); err != nil {
		return fmt.Errorf("pluginstage: write %s: %w", target, err)
	}
	return nil
}

func expectedWorkers(workers []adapterpluginpackage.WorkerAsset) []ExpectedWorker {
	out := make([]ExpectedWorker, 0, len(workers))
	for _, worker := range workers {
		out = append(out, ExpectedWorker{
			Arch: worker.Arch, Path: worker.Path, SHA256: worker.SHA256,
		})
	}
	return out
}

func sameWorkers(left, right []adapterpluginpackage.WorkerAsset) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func sameExpectedWorkers(left, right []ExpectedWorker) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// ExpectedDocument is the committed release declaration. It is the one file
// staging writes in the repository; staged bytes stay untracked.
type ExpectedDocument struct {
	Comment  string            `json:"$comment,omitempty"`
	Packages []ExpectedPackage `json:"packages"`
}

// ExpectedPackage declares one shipped package.
type ExpectedPackage struct {
	ID      string           `json:"id"`
	Version string           `json:"version"`
	SHA256  string           `json:"sha256"`
	Workers []ExpectedWorker `json:"workers,omitempty"`
}

// ExpectedWorker declares one shipped worker asset.
type ExpectedWorker struct {
	Arch   string `json:"arch"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// LoadExpected reads and validates a release declaration. A missing file is an
// empty declaration with the default comment.
func LoadExpected(expectedPath string) (ExpectedDocument, error) {
	return loadExpected(expectedPath)
}

func loadExpected(expectedPath string) (ExpectedDocument, error) {
	data, err := os.ReadFile(expectedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ExpectedDocument{
				Comment: DefaultExpectedComment, Packages: []ExpectedPackage{},
			}, nil
		}
		return ExpectedDocument{}, fmt.Errorf("pluginstage: read expected packages: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var document ExpectedDocument
	if err := decoder.Decode(&document); err != nil {
		return ExpectedDocument{}, fmt.Errorf("pluginstage: %s: %w", expectedPath, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ExpectedDocument{}, fmt.Errorf(
			"pluginstage: %s: trailing data after the package declaration", expectedPath)
	}
	if document.Packages == nil {
		return ExpectedDocument{}, fmt.Errorf(
			"pluginstage: %s: packages is required", expectedPath)
	}
	seen := make(map[string]bool)
	for i := range document.Packages {
		pkg := &document.Packages[i]
		if strings.TrimSpace(pkg.ID) == "" ||
			filepath.Base(pkg.ID) != pkg.ID || strings.ContainsAny(pkg.ID, `/\`) {
			return ExpectedDocument{}, fmt.Errorf(
				"pluginstage: %s: packages[%d] has no valid id", expectedPath, i)
		}
		if strings.TrimSpace(pkg.Version) == "" {
			return ExpectedDocument{}, fmt.Errorf(
				"pluginstage: %s: packages[%d] %q has no version", expectedPath, i, pkg.ID)
		}
		if !validDigest(pkg.SHA256) {
			return ExpectedDocument{}, fmt.Errorf(
				"pluginstage: %s: packages[%d] %q has no valid sha256", expectedPath, i, pkg.ID)
		}
		if seen[pkg.ID] {
			return ExpectedDocument{}, fmt.Errorf(
				"pluginstage: %s: package id %q is declared more than once",
				expectedPath, pkg.ID)
		}
		seen[pkg.ID] = true
		workerPaths := make(map[string]bool, len(pkg.Workers))
		for j, worker := range pkg.Workers {
			if strings.TrimSpace(worker.Arch) == "" || !validDigest(worker.SHA256) {
				return ExpectedDocument{}, fmt.Errorf(
					"pluginstage: %s: packages[%d].workers[%d] is malformed",
					expectedPath, i, j)
			}
			clean := path.Clean(worker.Path)
			if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") ||
				path.IsAbs(clean) {
				return ExpectedDocument{}, fmt.Errorf(
					"pluginstage: %s: packages[%d].workers[%d] path is unsafe",
					expectedPath, i, j)
			}
			if workerPaths[clean] {
				return ExpectedDocument{}, fmt.Errorf(
					"pluginstage: %s: packages[%d] declares %q twice",
					expectedPath, i, clean)
			}
			workerPaths[clean] = true
		}
		sort.Slice(pkg.Workers, func(a, b int) bool {
			return pkg.Workers[a].Arch < pkg.Workers[b].Arch
		})
	}
	if document.Comment == "" {
		document.Comment = DefaultExpectedComment
	}
	return document, nil
}

// WriteExpected writes a declaration atomically. Staging is the only writer.
func WriteExpected(path string, document ExpectedDocument) error {
	return writeExpected(path, document)
}

func writeExpected(path string, document ExpectedDocument) error {
	if document.Packages == nil {
		document.Packages = []ExpectedPackage{}
	}
	if document.Comment == "" {
		document.Comment = DefaultExpectedComment
	}
	sort.Slice(document.Packages, func(i, j int) bool {
		return document.Packages[i].ID < document.Packages[j].ID
	})
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("pluginstage: encode expected packages: %w", err)
	}
	data = append(data, '\n')
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("pluginstage: create %s: %w", directory, err)
	}
	temp, err := os.CreateTemp(directory, ".plugins-expected-*.tmp")
	if err != nil {
		return fmt.Errorf("pluginstage: create expected file: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o644); err != nil {
		temp.Close()
		return fmt.Errorf("pluginstage: chmod expected file: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("pluginstage: write expected file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("pluginstage: sync expected file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("pluginstage: close expected file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("pluginstage: replace expected file: %w", err)
	}
	return nil
}

func (d *ExpectedDocument) upsert(pkg ExpectedPackage) {
	for i := range d.Packages {
		if d.Packages[i].ID == pkg.ID {
			d.Packages[i] = pkg
			return
		}
	}
	d.Packages = append(d.Packages, pkg)
}

func (d ExpectedDocument) packageFor(id string) (ExpectedPackage, bool) {
	for _, pkg := range d.Packages {
		if pkg.ID == id {
			return pkg, true
		}
	}
	return ExpectedPackage{}, false
}

func validDigest(value string) bool {
	decoded, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(value)))
	return err == nil && len(decoded) == sha256.Size
}
