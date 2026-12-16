// Command plugindigest maintains and verifies the digest file of unpacked
// app-directory packages. Release staging writes package.sha256 before MyGo
// copies resources into an artifact.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mslxl/natcatty/adapters/pluginpackage"
	adapterwasm "github.com/mslxl/natcatty/adapters/wasm"
)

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
	if err := flags.Parse(args); err != nil {
		return err
	}
	if (*dir == "") == (*root == "") {
		return errors.New("exactly one of -dir or -root is required")
	}
	if !*write && !*check {
		return errors.New("at least one of -write or -check is required")
	}
	directories, err := packageDirectories(*dir, *root)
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
		if previous, ok := verified[result.Manifest.ID]; ok {
			return fmt.Errorf("%s: duplicate package id %q already provided by %s",
				directory, result.Manifest.ID, previous)
		}
		verified[result.Manifest.ID] = directory
		fmt.Fprintf(stdout, "verified %s %s %s %s\n", directory,
			result.Manifest.ID, result.Manifest.Version, result.Digest)
	}
	return nil
}

// packageDirectories expands the flag selection. A root lists its immediate
// directories in name order and ignores hidden entries and stray files, which
// the in-place scanner also ignores.
func packageDirectories(dir, root string) ([]string, error) {
	if dir != "" {
		return []string{dir}, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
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
