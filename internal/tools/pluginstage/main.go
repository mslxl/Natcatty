// Command pluginstage stages one plugin package's runtime file closure into an
// install-relative resources root and refreshes the release declaration.
//
//	go run ./internal/tools/pluginstage \
//	  -src plugins/<id> -root resources \
//	  -expected resources/plugins.expected.json
//
// -check-stale fails when a staged tree, its digest file, or its declaration
// no longer matches the source package; it writes nothing.
//
// The tool is package-agnostic: it derives the closure from the package's
// manifest. A package's working tree is a build input, and the staged tree is
// what an artifact ships. Do not commit the staged bytes.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/mslxl/natcatty/internal/pluginstage"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "pluginstage:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("pluginstage", flag.ContinueOnError)
	flags.SetOutput(stderr)
	source := flags.String("src", "", "source package directory")
	root := flags.String("root", "", "resources root; packages stage under <root>/plugins")
	expected := flags.String("expected", "", "declared expected-package JSON file to refresh")
	checkStale := flags.Bool("check-stale", false,
		"fail when the staged package or declaration differs from the source")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *source == "" || *root == "" || *expected == "" {
		return errors.New("-src, -root, and -expected are required")
	}
	options := pluginstage.Options{Source: *source, Root: *root, Expected: *expected}
	if *checkStale {
		result, err := pluginstage.CheckStale(options)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "verified %s %s %s\n", result.ID, result.Version, result.Digest)
		return nil
	}
	result, err := pluginstage.Stage(options)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "staged %s %s %s\n", result.ID, result.Version, result.Digest)
	for _, worker := range result.Workers {
		fmt.Fprintf(stdout, "worker %s %s %s\n", worker.Arch, worker.Path, worker.SHA256)
	}
	fmt.Fprintf(stdout, "refresh %s\n", *expected)
	return nil
}
