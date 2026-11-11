package plugindirectory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mslxl/natcatty/adapters/pluginpackage"
	appplugin "github.com/mslxl/natcatty/application/plugin"
)

// stagingDirectory is the hidden directory under the plugins root where a
// replacement is assembled. Scan ignores hidden entries, so a staged package
// is never discovered or loaded before the user approves it.
const stagingDirectory = ".staging"

var (
	_ appplugin.AppDirectoryUpdateSource = (*Source)(nil)
	_ appplugin.AppDirectoryRecovery     = (*Source)(nil)
)

// backupPath is the deterministic place ReplacePackage holds the current
// package while the staged tree is renamed into place. A fixed name lets the
// next startup find and restore it after a crash between the two renames.
func backupPath(stageRoot, target string) string {
	return filepath.Join(stageRoot, filepath.Base(target)+".backup")
}

// restoreBackup puts a package left under its backup name back in place. When
// the target is already published the leftover backup is removed instead. A
// missing backup is not an error.
func (s *Source) restoreBackup(stageRoot, target string) error {
	backup := backupPath(stageRoot, target)
	if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := os.Stat(target); err == nil {
		return os.RemoveAll(backup)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(backup, target)
}

// ReconcilePackages repairs a publication interrupted between the target and
// staged renames. A backup with no target is renamed back, a backup beside a
// published target is removed, and staged copies no open review owns are
// discarded. Discovery ignores the staging directory, so without this the only
// copy of a package could stay hidden forever. keepStaged must cover every
// open review: reconciliation is global and would otherwise delete a staged
// tree another plugin's review still needs.
func (s *Source) ReconcilePackages(ctx context.Context, keepStaged []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.root == "" {
		return nil
	}
	stageRoot := filepath.Join(s.root, stagingDirectory)
	entries, err := os.ReadDir(stageRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("plugin directory: read staging: %w", err)
	}
	keep := make(map[string]bool, len(keepStaged))
	for _, staged := range keepStaged {
		keep[filepath.Clean(staged)] = true
	}
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(stageRoot, name)
		switch {
		case strings.HasSuffix(name, ".backup"):
			targetName := strings.TrimSuffix(name, ".backup")
			if targetName == "" || strings.HasPrefix(targetName, ".") {
				errs = append(errs, fmt.Errorf(
					"plugin directory: invalid backup name %q", name))
				continue
			}
			target := filepath.Join(s.root, targetName)
			if err := s.restoreBackup(stageRoot, target); err != nil {
				errs = append(errs, fmt.Errorf(
					"plugin directory: recover interrupted package %q: %w",
					targetName, err))
			}
		case entry.IsDir() && strings.HasPrefix(name, "package-") &&
			!keep[filepath.Clean(path)]:
			if err := os.RemoveAll(path); err != nil {
				errs = append(errs, fmt.Errorf(
					"plugin directory: discard stale staged package %q: %w", name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// StageUpdate validates a directory or .natplug archive without executing
// guest code, writes a private staged copy, and validates the staged tree
// again. The source package is never modified.
func (s *Source) StageUpdate(ctx context.Context,
	source string) (appplugin.AppDirectoryStagedPackage, error) {
	if err := ctx.Err(); err != nil {
		return appplugin.AppDirectoryStagedPackage{}, err
	}
	if s == nil || s.root == "" {
		return appplugin.AppDirectoryStagedPackage{}, errors.New(
			"plugin directory: root is not configured")
	}
	if !directoryWritable(s.root) {
		return appplugin.AppDirectoryStagedPackage{}, &appplugin.ReadOnlyAppDirectoryError{
			ID: filepath.Base(filepath.Clean(source)), Path: source,
		}
	}
	info, err := os.Stat(source)
	if err != nil {
		return appplugin.AppDirectoryStagedPackage{}, fmt.Errorf(
			"plugin directory: read selected package: %w", err)
	}
	var files map[string][]byte
	var digest string
	if info.IsDir() {
		result, validateErr := pluginpackage.ValidateDirectory(ctx, source, s.module)
		if validateErr != nil {
			return appplugin.AppDirectoryStagedPackage{}, validateErr
		}
		files, digest, err = pluginpackage.ReadFiles(source)
		if err != nil {
			return appplugin.AppDirectoryStagedPackage{}, err
		}
		if digest != result.Digest {
			return appplugin.AppDirectoryStagedPackage{}, fmt.Errorf(
				"plugin directory: source tree changed during validation")
		}
	} else {
		pkg, validateErr := pluginpackage.New(s.module).Validate(ctx, source)
		if validateErr != nil {
			return appplugin.AppDirectoryStagedPackage{}, validateErr
		}
		files = pkg.Files
		digest = pluginpackage.FilesDigest(files)
	}
	stageRoot := filepath.Join(s.root, stagingDirectory)
	if err := os.MkdirAll(stageRoot, 0o700); err != nil {
		return appplugin.AppDirectoryStagedPackage{}, fmt.Errorf(
			"plugin directory: create staging: %w", err)
	}
	stage, err := os.MkdirTemp(stageRoot, "package-")
	if err != nil {
		return appplugin.AppDirectoryStagedPackage{}, fmt.Errorf(
			"plugin directory: create staging package: %w", err)
	}
	cleanup := func(err error) (appplugin.AppDirectoryStagedPackage, error) {
		_ = os.RemoveAll(stage)
		return appplugin.AppDirectoryStagedPackage{}, err
	}
	written, err := pluginpackage.WriteDirectory(stage, files)
	if err != nil {
		return cleanup(err)
	}
	if written != digest {
		return cleanup(fmt.Errorf(
			"plugin directory: staged tree digest %s does not match source %s",
			written, digest))
	}
	if err := os.WriteFile(filepath.Join(stage, pluginpackage.DigestFile),
		[]byte(written+"\n"), 0o644); err != nil {
		return cleanup(fmt.Errorf("plugin directory: write %s: %w",
			pluginpackage.DigestFile, err))
	}
	result, err := pluginpackage.ValidateDirectory(ctx, stage, s.module)
	if err != nil {
		return cleanup(err)
	}
	if result.Digest != written {
		return cleanup(fmt.Errorf(
			"plugin directory: staged tree digest changed after validation"))
	}
	return appplugin.AppDirectoryStagedPackage{
		Directory: stage,
		Manifest:  result.Manifest,
		Digest:    result.Digest,
	}, nil
}

// ReplacePackage validates the staged tree, proves it still matches
// expectDigest, and publishes it over target. The old package is moved aside
// first and restored if the staged rename fails, so a failed publication never
// leaves the plugin without a package. Only this target's own leftover backup
// is recovered here; orphan staging cleanup belongs to ReconcilePackages,
// whose keep list spans every open review.
func (s *Source) ReplacePackage(ctx context.Context, staged, target,
	expectDigest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.root == "" {
		return errors.New("plugin directory: root is not configured")
	}
	if !directoryWritable(s.root) {
		return &appplugin.ReadOnlyAppDirectoryError{
			ID: filepath.Base(filepath.Clean(target)), Path: target,
		}
	}
	stageRoot := filepath.Join(s.root, stagingDirectory)
	cleanStaged := filepath.Clean(staged)
	if filepath.Dir(cleanStaged) != filepath.Clean(stageRoot) {
		return fmt.Errorf("plugin directory: refuse to publish %q outside %q",
			staged, stageRoot)
	}
	cleanTarget := filepath.Clean(target)
	if filepath.Dir(cleanTarget) != filepath.Clean(s.root) ||
		strings.HasPrefix(filepath.Base(cleanTarget), ".") {
		return fmt.Errorf("plugin directory: refuse to replace %q outside %q",
			target, s.root)
	}
	result, err := pluginpackage.ValidateDirectory(ctx, cleanStaged, s.module)
	if err != nil {
		return err
	}
	if result.Digest != expectDigest {
		return fmt.Errorf("plugin directory: staged digest is %s, approved %s",
			result.Digest, expectDigest)
	}
	// A crash may have left this target hidden under its backup name. Restore
	// it before replacing; other plugins' staged trees are left untouched.
	if err := s.restoreBackup(stageRoot, cleanTarget); err != nil {
		return fmt.Errorf("plugin directory: recover current package: %w", err)
	}
	backup := backupPath(stageRoot, cleanTarget)
	if err := os.Rename(cleanTarget, backup); err != nil {
		return fmt.Errorf("plugin directory: move current package aside: %w", err)
	}
	if err := os.Rename(cleanStaged, cleanTarget); err != nil {
		restoreErr := os.Rename(backup, cleanTarget)
		return errors.Join(fmt.Errorf(
			"plugin directory: publish staged package: %w", err), restoreErr)
	}
	if err := os.RemoveAll(backup); err != nil {
		return fmt.Errorf("plugin directory: remove previous package: %w", err)
	}
	return nil
}

// DiscardStaged removes one staged package. A path outside the staging
// directory is refused.
func (s *Source) DiscardStaged(ctx context.Context, staged string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.root == "" {
		return nil
	}
	stageRoot := filepath.Join(s.root, stagingDirectory)
	clean := filepath.Clean(staged)
	if filepath.Dir(clean) != filepath.Clean(stageRoot) {
		return fmt.Errorf("plugin directory: refuse to discard %q outside %q",
			staged, stageRoot)
	}
	if err := os.RemoveAll(clean); err != nil {
		return fmt.Errorf("plugin directory: discard %q: %w", staged, err)
	}
	return nil
}
