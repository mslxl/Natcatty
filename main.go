package main

import (
	"context"
	"log"
	"os"

	"github.com/mslxl/natcatty/app"
)

func main() {
	// A script run re-executes this executable in a hidden worker mode. The
	// check happens before the composition root so a worker never opens a
	// window or touches the user's profile; it only serves the RPC stream on
	// stdin/stdout.
	if handled, code := app.RunWorkerIfInvoked(
		context.Background(), os.Args, os.Stdin, os.Stdout); handled {
		os.Exit(code)
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
