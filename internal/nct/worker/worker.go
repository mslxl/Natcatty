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
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/mslxl/natcatty/internal/buildinfo"
	"github.com/mslxl/natcatty/internal/nct/engine"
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

// Request is one newline-delimited JSON RPC request or notification. A
// request carries an ID and waits for a Response; a notification has no ID.
// RunID and Token identify the run that owns the call so the app can reject a
// worker acting for any other run.
type Request struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
	RunID  string          `json:"runId,omitempty"`
	Token  string          `json:"token,omitempty"`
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

// JSON RPC error codes used by this worker.
const (
	CodeMethodNotFound = -32601
	CodeExecution      = -32000
)

// runner holds the worker's bidirectional plumbing. The app sends run and stop
// requests; the script's nct calls travel the other way as host requests. One
// call is in flight per goroutine, so the pending map correlates responses to
// the host callback that waits for them.
type runner struct {
	encoder *json.Encoder
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan Response
	nextID    atomic.Int64

	runMu   sync.Mutex
	runDone context.CancelFunc

	// runID and token are bound from the run request before the engine starts
	// and never change afterwards, so reads from engine hooks need no lock.
	runID string
	token string
}

func newRunner(out io.Writer) *runner {
	return &runner{
		encoder: json.NewEncoder(out),
		pending: map[string]chan Response{},
	}
}

func (r *runner) write(value any) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.encoder.Encode(value)
}

// call sends one host request to the app and waits for its response.
func (r *runner) call(method, value string) (any, error) {
	id := strconv.FormatInt(r.nextID.Add(1), 10)
	key := id
	response := make(chan Response, 1)
	r.pendingMu.Lock()
	r.pending[key] = response
	r.pendingMu.Unlock()

	params, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		r.forget(key)
		return nil, err
	}
	request := Request{
		ID: json.RawMessage(id), Method: method, Params: params,
		RunID: r.runID, Token: r.token,
	}
	if err := r.write(request); err != nil {
		r.forget(key)
		return nil, err
	}
	reply := <-response
	if reply.Error != nil {
		return nil, errors.New(reply.Error.Message)
	}
	return reply.Result, nil
}

// bind ties every later notification and host call to one run.
func (r *runner) bind(runID, token string) {
	r.runID = runID
	r.token = token
}

// notify sends a one-way lifecycle notification. Heartbeats mean JavaScript is
// running; idle means the event loop is waiting, so a host call or timer is
// outstanding and the app must suspend its stall watchdog.
func (r *runner) notify(method string) error {
	return r.write(Request{Method: method, RunID: r.runID, Token: r.token})
}

func (r *runner) forget(key string) {
	r.pendingMu.Lock()
	delete(r.pending, key)
	r.pendingMu.Unlock()
}

func (r *runner) deliver(id json.RawMessage, result json.RawMessage, rpcErr *RPCError) {
	key := string(id)
	r.pendingMu.Lock()
	waiter := r.pending[key]
	delete(r.pending, key)
	r.pendingMu.Unlock()
	if waiter != nil {
		var value any
		if len(result) > 0 {
			// Keep the raw JSON so the engine converts it exactly as the app
			// encoded it: strings stay strings and objects stay objects.
			value = result
		}
		waiter <- Response{ID: id, Result: value, Error: rpcErr}
	}
}

func (r *runner) respond(id json.RawMessage, result any) {
	_ = r.write(Response{ID: id, Result: result})
}

func (r *runner) fail(id json.RawMessage, code int, message string) {
	_ = r.write(Response{ID: id, Error: &RPCError{Code: code, Message: message}})
}

// Serve reads newline-delimited JSON requests from in and writes responses to
// out. It returns nil when in reaches end of file, which is how the app shuts a
// worker down after its run, and when ctx ends.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	decoder := json.NewDecoder(in)
	r := newRunner(out)
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		var frame struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method,omitempty"`
			Params json.RawMessage `json:"params,omitempty"`
			Result json.RawMessage `json:"result,omitempty"`
			Error  *RPCError       `json:"error,omitempty"`
		}
		if err := decoder.Decode(&frame); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("worker: decode request: %w", err)
		}
		if frame.Method == "" {
			r.deliver(frame.ID, frame.Result, frame.Error)
			continue
		}
		switch frame.Method {
		case "ping":
			r.respond(frame.ID, map[string]bool{"pong": true})
		case "run":
			runCtx, cancel := context.WithCancel(ctx)
			r.runMu.Lock()
			r.runDone = cancel
			r.runMu.Unlock()
			go func(id json.RawMessage, params json.RawMessage) {
				err := runScript(runCtx, params, r)
				cancel()
				r.runMu.Lock()
				r.runDone = nil
				r.runMu.Unlock()
				if err != nil {
					r.fail(id, CodeExecution, err.Error())
					return
				}
				r.respond(id, map[string]string{"status": "completed"})
			}(frame.ID, frame.Params)
		case "stop":
			r.runMu.Lock()
			cancel := r.runDone
			r.runMu.Unlock()
			if cancel != nil {
				cancel()
			}
			r.respond(frame.ID, map[string]bool{"stopped": true})
		default:
			r.fail(frame.ID, CodeMethodNotFound, "method not found: "+frame.Method)
		}
	}
}

// runScript executes one run request with the minimal nct surface. Every nct
// call crosses the stdio RPC back to the app; the worker has no Session or
// terminal access of its own.
func runScript(ctx context.Context, raw json.RawMessage, r *runner) error {
	var request struct {
		Source     string `json:"source"`
		Language   string `json:"language"`
		RunID      string `json:"runId"`
		Token      string `json:"token"`
		Rows       int    `json:"rows"`
		Cols       int    `json:"cols"`
		CurrentRow int    `json:"currentRow"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return fmt.Errorf("worker: decode run request: %w", err)
	}
	if request.Language != "" && request.Language != "javascript" {
		return fmt.Errorf("unsupported script language %q", request.Language)
	}
	if request.RunID == "" {
		return errors.New("worker: run request has no run id")
	}
	r.bind(request.RunID, request.Token)
	// The first heartbeat starts the app's stall watchdog; without it a worker
	// that never reaches JavaScript would wait for the start limit instead.
	if err := r.notify("heartbeat"); err != nil {
		return err
	}
	script := engine.New(engine.Options{
		DisableDynamicCode: true,
		Version:            buildinfo.Version,
		OnIdle:             func() { _ = r.notify("idle") },
		OnWake:             func() error { return r.notify("heartbeat") },
		Screen: engine.ScreenState{
			Rows: request.Rows, Cols: request.Cols, CurrentRow: request.CurrentRow,
		},
	})
	err := script.RunScript(ctx, request.Source, r.call)
	if engine.IsMemoryLimit(err) {
		return errors.New("Script exceeded the 64 MiB memory limit.")
	}
	return err
}

// Main runs worker mode over the supplied streams and returns the process exit
// status: zero when stdin closes or ctx ends, one when a stream breaks.
func Main(ctx context.Context, in io.Reader, out io.Writer) int {
	if err := Serve(ctx, in, out); err != nil {
		return 1
	}
	return 0
}
