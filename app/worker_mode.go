package app

import (
	"context"
	"io"

	"github.com/mslxl/natcatty/internal/nct/worker"
)

// RunWorkerIfInvoked serves the hidden script-worker mode when this process
// was re-executed as a worker. It returns handled=false for a normal launch so
// the desktop or phone composition root can proceed. The dispatch lives here
// rather than in main so the main package keeps its import boundary to app.
func RunWorkerIfInvoked(ctx context.Context, args []string,
	stdin io.Reader, stdout io.Writer) (bool, int) {
	if !worker.IsInvocation(args) {
		return false, 0
	}
	return true, worker.Main(ctx, stdin, stdout)
}
