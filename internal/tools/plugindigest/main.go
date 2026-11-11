// Command plugindigest maintains and verifies the digest file of unpacked
// app-directory packages. Release staging writes package.sha256 before MyGo
// copies resources into an artifact, and the release pipeline re-checks the
// packaged tree without executing guest code. The digest is computed from the
// files in place; there is no compiled-in pin.
//
// A check is fail-closed against a declared expected-package file: every
// package present must be declared with its version and digest, every
// declared package must be present, and a missing or malformed declaration
// fails the run.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mslxl/natcatty/adapters/pluginpackage"
	adapterwasm "github.com/mslxl/natcatty/adapters/wasm"
)

// expectedFile declares the complete app-directory package set a release
// ships. An empty packages array declares that the release ships none.
type expectedFile struct {
	Comment  string             `json:"$comment,omitempty"`
	Packages *[]expectedPackage `json:"packages"`
}

type expectedPackage struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "plugindigest:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("plugindigest", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "one unpacked package directory")
	root := flags.String("root", "", "directory whose immediate children are packages")
	write := flags.Bool("write", false, "write package.sha256 from the package tree")
	check := flags.Bool("check", false,
		"validate the manifest, module structure, catalogs, and digest file")
	expectedPath := flags.String("expected", "",
		"declared expected-package JSON file; required with -check")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if (*dir == "") == (*root == "") {
		return errors.New("exactly one of -dir or -root is required")
	}
	if !*write && !*check {
		return errors.New("at least one of -write or -check is required")
	}
	if *check && *expectedPath == "" {
		return errors.New("a fail-closed -check requires -expected")
	}
	if !*check && *expectedPath != "" {
		return errors.New("-expected is only valid with -check")
	}
	var expected map[string]expectedPackage
	if *check {
		var err error
		expected, err = loadExpected(*expectedPath)
		if err != nil {
			return err
		}
	}
	directories, err := packageDirectories(*dir, *root, *check)
	if err != nil {
		return err
	}
	if len(directories) == 0 {
		fmt.Fprintln(stdout, "no app-directory packages found")
	}
	verified := make(map[string]string, len(directories))
	for _, directory := range directories {
		if *write {
			digest, err := pluginpackage.DirectoryDigest(directory)
			if err != nil {
				return fmt.Errorf("%s: %w", directory, err)
			}
			path := filepath.Join(directory, pluginpackage.DigestFile)
			if err := os.WriteFile(path, []byte(digest+"\n"), 0o644); err != nil {
				return fmt.Errorf("%s: write %s: %w", directory,
					pluginpackage.DigestFile, err)
			}
			fmt.Fprintf(stdout, "wrote %s %s\n", path, digest)
		}
		if !*check {
			continue
		}
		result, err := pluginpackage.ValidateDirectory(context.Background(),
			directory, adapterwasm.Validator{})
		if err != nil {
			return fmt.Errorf("%s: %w", directory, err)
		}
		// Two packages with one id make the runtime conflict; a release must
		// reject the tree instead of shipping an ambiguous package set.
		if previous, ok := verified[result.Manifest.ID]; ok {
			return fmt.Errorf("%s: duplicate package id %q already provided by %s",
				directory, result.Manifest.ID, previous)
		}
		verified[result.Manifest.ID] = directory
		declared, ok := expected[result.Manifest.ID]
		if !ok {
			return fmt.Errorf("%s: package %q is present but not declared in %s",
				directory, result.Manifest.ID, *expectedPath)
		}
		if result.Manifest.Version != declared.Version {
			return fmt.Errorf("%s: package %q version is %s, declared %s",
				directory, result.Manifest.ID, result.Manifest.Version,
				declared.Version)
		}
		if result.Digest != declared.SHA256 {
			return fmt.Errorf("%s: package %q digest is %s, declared %s",
				directory, result.Manifest.ID, result.Digest, declared.SHA256)
		}
		fmt.Fprintf(stdout, "verified %s %s %s %s\n", directory,
			result.Manifest.ID, result.Manifest.Version, result.Digest)
	}
	if !*check {
		return nil
	}
	missing := make([]string, 0, len(expected))
	for id := range expected {
		if _, ok := verified[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("declared packages are missing: %s",
			strings.Join(missing, ", "))
	}
	return nil
}

// loadExpected reads and validates the fail-closed package declaration. The
// packages key is required; an empty array is the only way to declare that no
// package ships.
func loadExpected(path string) (map[string]expectedPackage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read expected packages: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var file expectedFile
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: trailing data after the package declaration", path)
	}
	if file.Packages == nil {
		return nil, fmt.Errorf("%s: packages is required", path)
	}
	out := make(map[string]expectedPackage, len(*file.Packages))
	for i, pkg := range *file.Packages {
		if strings.TrimSpace(pkg.ID) == "" {
			return nil, fmt.Errorf("%s: packages[%d] has no id", path, i)
		}
		if strings.TrimSpace(pkg.Version) == "" {
			return nil, fmt.Errorf("%s: packages[%d] %q has no version", path, i, pkg.ID)
		}
		digest := strings.ToLower(strings.TrimSpace(pkg.SHA256))
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("%s: packages[%d] %q has no valid sha256 digest",
				path, i, pkg.ID)
		}
		if _, duplicate := out[pkg.ID]; duplicate {
			return nil, fmt.Errorf("%s: package id %q is declared more than once",
				path, pkg.ID)
		}
		pkg.SHA256 = digest
		out[pkg.ID] = pkg
	}
	return out, nil
}

// packageDirectories expands the flag selection. A root lists its immediate
// directories in name order and ignores hidden entries and stray files, which
// the in-place scanner also ignores. A missing root is an empty set for a
// fail-closed check, so the declared list still decides whether the release is
// complete; a write against a missing root remains an error.
func packageDirectories(dir, root string, allowMissing bool) ([]string, error) {
	if dir != "" {
		return []string{dir}, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if allowMissing && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %w", root, err)
	}
	var directories []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || !entry.IsDir() {
			continue
		}
		directories = append(directories, filepath.Join(root, entry.Name()))
	}
	return directories, nil
}
