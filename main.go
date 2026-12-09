package main

import (
	"context"
	"log"
	"os"

	"github.com/mslxl/natcatty/app"
	"github.com/mslxl/natcatty/internal/nct/worker"
)

func main() {
	// A script run re-executes this executable in a hidden worker mode. The
	// check happens before the desktop composition root so a worker never
	// opens a window or touches the user's profile; it only serves the RPC
	// stream on stdin/stdout.
	if worker.IsInvocation(os.Args) {
		os.Exit(worker.Main(context.Background(), os.Stdin, os.Stdout))
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
