// Package worker implements the hidden worker mode of the Natcatty
// executable.
//
// A script run happens in a supervised child process: the app re-executes its
// own executable with ModeArgument and speaks newline-delimited JSON RPC over
// the child's stdin and stdout. This ships no third binary and no external
// runtime, and it works the same inside a MyGo-packaged app bundle because the
// executable re-executes itself by path.
//
// The worker is untrusted: it holds no Vault, credential, network, or
// filesystem access. Every capability is an RPC back to the app, which checks
// the method allow-list, run ownership, and Session generation. The runtime
// wiring that implements those methods is not part of this scaffold.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

// ModeArgument is the hidden command-line argument that switches the Natcatty
// executable from the desktop app into the script worker. It is internal: the
// app passes it to itself and no user-facing interface documents it.
const ModeArgument = "--natcatty-internal-worker"

// IsInvocation reports whether args selects worker mode. It ignores args[0],
// the executable path.
func IsInvocation(args []string) bool {
	for _, arg := range args[1:] {
		if arg == ModeArgument {
			return true
		}
	}
	return false
}

// Command returns the re-executed worker process, using the executable that is
// running this process. The caller wires its own standard streams and starts
// it. A command-line flag is used instead of an environment variable so the
// parent->child handoff is explicit and cannot leak into an unrelated child
// process through the environment.
func Command(ctx context.Context) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("worker: resolve executable: %w", err)
	}
	return exec.CommandContext(ctx, executable, ModeArgument), nil
}

// Request is one newline-delimited JSON RPC request.
type Request struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response is the reply to one Request.
type Response struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Result any             `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// JSON RPC error codes used by this scaffold.
const (
	CodeMethodNotFound = -32601
)

// Serve reads newline-delimited JSON requests from in and writes exactly one
// response per request to out. It returns nil when in reaches end of file,
// which is how the app shuts a worker down after its run, and when ctx ends.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	decoder := json.NewDecoder(in)
	encoder := json.NewEncoder(out)
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		var request Request
		if err := decoder.Decode(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("worker: decode request: %w", err)
		}
		if err := encoder.Encode(handle(request)); err != nil {
			return fmt.Errorf("worker: encode response: %w", err)
		}
	}
}

// handle dispatches one request. The scaffold exposes only a liveness RPC; the
// nct surface is wired in the runtime ticket.
func handle(request Request) Response {
	switch request.Method {
	case "ping":
		return Response{ID: request.ID, Result: map[string]bool{"pong": true}}
	default:
		return Response{
			ID:    request.ID,
			Error: &RPCError{Code: CodeMethodNotFound, Message: "method not found: " + request.Method},
		}
	}
}

// Main runs worker mode over the supplied streams and returns the process exit
// status: zero when stdin closes or ctx ends, one when a stream breaks.
func Main(ctx context.Context, in io.Reader, out io.Writer) int {
	if err := Serve(ctx, in, out); err != nil {
		return 1
	}
	return 0
}
