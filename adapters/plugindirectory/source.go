// Package plugindirectory discovers unpacked app-directory plugins under the
// install-relative resource root. Discovery validates packages in place and
// never copies them into user data or executes guest code.
package plugindirectory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mslxl/natcatty/adapters/pluginmanifest"
	"github.com/mslxl/natcatty/adapters/pluginpackage"
	appplugin "github.com/mslxl/natcatty/application/plugin"
)

// Source scans one plugins directory. Root is normally
// <resourceRoot>/plugins from mygo.App.Path(mygo.PathResources).
type Source struct {
	root   string
	module appplugin.ModuleValidator
}

var _ appplugin.AppDirectorySource = (*Source)(nil)

// New returns a scanner for root. The module validator performs the
// structural WebAssembly check; nil skips only that check for catalog-only
// tests.
func New(root string, module appplugin.ModuleValidator) *Source {
	return &Source{root: root, module: module}
}

// Root returns the plugins directory the source scans.
func (s *Source) Root() string {
	if s == nil {
		return ""
	}
	return s.root
}

// Scan returns every immediate package directory in name order. A package
// that fails structural validation is still returned with Problem set and the
// manifest decoded on a best-effort basis, so the UI can show it as malformed.
func (s *Source) Scan(ctx context.Context) ([]appplugin.AppDirectoryEntry, error) {
	if s == nil || s.root == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("plugin directory: read %q: %w", s.root, err)
	}
	var names []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	out := make([]appplugin.AppDirectoryEntry, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		directory := filepath.Join(s.root, name)
		out = append(out, s.scanPackage(ctx, directory, name))
	}
	return out, nil
}

func (s *Source) scanPackage(ctx context.Context, directory,
	directoryID string) appplugin.AppDirectoryEntry {
	result, validateErr := pluginpackage.ValidateDirectory(ctx, directory, s.module)
	entry := appplugin.AppDirectoryEntry{
		Directory: directory,
		ID:        directoryID,
		Manifest:  result.Manifest,
		Digest:    result.Digest,
	}
	if entry.Manifest.ID == "" {
		// A package that fails after decoding still gets a best-effort
		// manifest, because the directory name is not authoritative for the id.
		if manifest, err := (pluginmanifest.Source{}).Load(directory); err == nil {
			entry.Manifest = manifest
		}
	}
	if entry.Manifest.ID != "" {
		entry.ID = entry.Manifest.ID
	}
	var problems []string
	if entry.Manifest.ID != "" && entry.Manifest.ID != directoryID {
		problems = append(problems, fmt.Sprintf(
			"directory name %q does not match manifest id %q",
			directoryID, entry.Manifest.ID))
	}
	if validateErr != nil {
		problems = append(problems, validateErr.Error())
	}
	entry.Problem = strings.Join(problems, "; ")
	return entry
}

// Writable reports whether the install root allows update and uninstall.
func (s *Source) Writable() bool {
	if s == nil || s.root == "" {
		return false
	}
	return directoryWritable(s.root)
}

// RemovePackage deletes one direct child of the plugins root. A path outside
// the root is refused, and a read-only root reports the same typed error the
// manager surfaces.
func (s *Source) RemovePackage(ctx context.Context, directory string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.root == "" {
		return errors.New("plugin directory: root is not configured")
	}
	cleanRoot := filepath.Clean(s.root)
	cleanDirectory := filepath.Clean(directory)
	if filepath.Dir(cleanDirectory) != cleanRoot {
		return fmt.Errorf("plugin directory: refuse to remove %q outside %q",
			directory, s.root)
	}
	if !directoryWritable(s.root) {
		return &appplugin.ReadOnlyAppDirectoryError{
			ID: filepath.Base(cleanDirectory), Path: directory,
		}
	}
	if err := os.RemoveAll(cleanDirectory); err != nil {
		return fmt.Errorf("plugin directory: remove %q: %w", directory, err)
	}
	return nil
}
