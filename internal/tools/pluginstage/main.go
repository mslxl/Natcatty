// Command pluginstage stages one plugin package's runtime file closure into an
// install-relative resources root.
//
//	go run ./internal/tools/pluginstage \
//	  -src plugins/<id> -root resources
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
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *source == "" || *root == "" {
		return errors.New("-src and -root are required")
	}
	result, err := pluginstage.Stage(pluginstage.Options{Source: *source, Root: *root})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "staged %s %s %s\n", result.ID, result.Version, result.Digest)
	for _, worker := range result.Workers {
		fmt.Fprintf(stdout, "worker %s %s %s\n", worker.Arch, worker.Path, worker.SHA256)
	}
	return nil
}
