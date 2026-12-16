// Package pluginstage stages an unpacked plugin package's runtime file closure
// into an install-relative resources root. The closure is derived from the
// package's own manifest: the manifest, the declared module, the i18n
// catalogs, package assets, worker assets, and the conventional ui/ runtime
// subtree for any webview View (including its effective entry) or embedded
// webview node. Source-only files (src/, csrc/, vendor/, testdata/, Cargo
// metadata, build scripts, documentation) never enter the closure.
//
// A package's committed working tree is a build input; the staged tree is what
// the host loads. Staging writes package.sha256 over the staged bytes.
// Nothing here is specific to one package: it operates on the manifest
// contract and conventional runtime directories.
package pluginstage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
)

// runtimeDirectories are the conventional package-data directories. Any other
// top-level entry is source-only unless the manifest names it (the module and a
// web-view entry) or the package declares a webview surface, which adds the
// conventional ui/ runtime subtree.
var runtimeDirectories = []string{"i18n", "assets", "remote-worker"}

// Options select one source package and the resources root to stage into.
type Options struct {
	Source string
	Root   string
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
// Root/plugins/<id>, and regenerates package.sha256.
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
		// link would make the staged tree self-consistent while shipping an
		// incomplete package.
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
