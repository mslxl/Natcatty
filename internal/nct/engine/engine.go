// Package engine is the only package in Natcatty that imports the JavaScript
// engine that runs nct automation scripts.
//
// The engine is github.com/MoeForge/moejs, pinned in go.mod. Scripts are
// untrusted, so every runtime is created with a memory limit and with dynamic
// code generation disabled. Interrupting a run (a stop, a stall, or process
// teardown) is the caller's job; cancelling the context passed to Run does it.
//
// The engine is confined to the worker process (the Natcatty executable
// re-executed in worker mode, see internal/nct/worker). The host process never
// evaluates script source. The documented fallback engine (goja, see decision
// tickets 03 and 09) would replace this package's body only; switching engines
// requires the maintainer's approval.
//
// The moejs Node and Web API packages are deliberately not imported. They add
// filesystem and network host capabilities that the script sandbox must not
// have.
package engine

import (
	"context"
	"errors"
	"strconv"
	"sync"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
)

// DefaultMemoryLimit is the in-engine memory cap for one script run. It
// matches Electron's old-generation heap limit of 64 MiB. The supervisor also
// enforces an OS-level cap, so this is the cooperative limit the engine can
// enforce before the process itself is killed.
const DefaultMemoryLimit int64 = 64 << 20

// MaxPendingRPCs is the number of host calls one run may have outstanding at
// once. A script that starts more before any settles fails the run instead of
// exhausting the worker or the app.
const MaxPendingRPCs = 128

// LimitError is a script abuse limit hit. It is a typed failure so the caller
// can tell a limit breach from an ordinary script exception.
type LimitError struct {
	Resource string
	Limit    int
}

// Error implements error.
func (e *LimitError) Error() string {
	return "Script exceeded the " + strconv.Itoa(e.Limit) + " " + e.Resource + " limit."
}

// Options configure one Engine.
type Options struct {
	// MemoryLimit is the number of bytes the script may retain plus allocate.
	// Zero means DefaultMemoryLimit.
	MemoryLimit int64
	// DisableDynamicCode makes eval and the Function constructors throw an
	// EvalError instead of compiling source at run time. It must stay true for
	// nct scripts, matching Electron's codeGeneration.strings = false.
	DisableDynamicCode bool
	// Version is what nct.version reports. Empty means "0.0.0", matching the
	// original runtime's fallback when the app version is unavailable.
	Version string
	// OnIdle is called when the event loop has nothing to run and is about to
	// wait, such as while a host call is outstanding or a timer is pending.
	// A supervisor suspends its stall watchdog there.
	OnIdle func()
	// OnWake is called when the event loop resumes with JavaScript to run,
	// before it runs it. A supervisor restarts its stall watchdog there.
	OnWake func() error
	// Screen is the Session's starting screen state. Zero values fall back to
	// the upstream defaults (24 rows, 80 columns, row 0).
	Screen ScreenState
}

// Engine is one JavaScript global environment. It must be used from one
// goroutine at a time; only Interrupt may be called concurrently.
//
// A run is expected to discard its Engine afterwards, mirroring the worker
// process that is discarded after one script run, so no reset or pooling is
// exposed here.
type Engine struct {
	runtime *moejs.Runtime
	version string
	onIdle  func()
	onWake  func() error
	screen  ScreenState
	// mu guards runLoop, which RunScript installs while the event loop runs so
	// Interrupt can wake an idle loop instead of only interrupting JavaScript.
	mu      sync.Mutex
	runLoop *eventloop.Loop
}

// New creates an Engine with the supplied limits.
func New(opts Options) *Engine {
	limit := opts.MemoryLimit
	if limit == 0 {
		limit = DefaultMemoryLimit
	}
	version := opts.Version
	if version == "" {
		version = "0.0.0"
	}
	return &Engine{
		runtime: moejs.NewRuntime(moejs.Options{
			MemoryLimit:        limit,
			DisableDynamicCode: opts.DisableDynamicCode,
		}),
		version: version,
		onIdle:  opts.OnIdle,
		onWake:  opts.OnWake,
		screen:  opts.Screen,
	}
}

// Run compiles and runs source as a classic script. Cancelling ctx interrupts
// the script. A script that passes the memory limit returns an error for which
// IsMemoryLimit reports true; an interrupted script returns one for which
// IsInterrupted reports true.
//
// Compilation is host-side and runs before the context scope; the scripts the
// runtime executes are small, so it is not separately interruptible.
func (e *Engine) Run(ctx context.Context, source string) error {
	script, err := moejs.CompileScript("nct", source)
	if err != nil {
		return err
	}
	return e.runtime.RunContext(ctx, func(rt *moejs.Runtime) error {
		_, runErr := rt.RunScript(script)
		return runErr
	})
}

// Interrupt stops the running script from another goroutine. reason is carried
// by the resulting interruption error and is used by the supervisor as the
// run's failure message.
func (e *Engine) Interrupt(reason string) {
	e.mu.Lock()
	loop := e.runLoop
	e.mu.Unlock()
	if loop != nil {
		loop.Interrupt(reason)
		return
	}
	e.runtime.Interrupt(reason)
}

// IsInterrupted reports whether err is an engine interruption, which covers a
// cancelled Run context, an explicit Interrupt, and a memory-limit hit.
func IsInterrupted(err error) bool {
	var interrupted *moejs.InterruptedError
	return errors.As(err, &interrupted)
}

// IsMemoryLimit reports whether err is the engine's memory-limit hit.
func IsMemoryLimit(err error) bool {
	return errors.Is(err, moejs.ErrMemoryLimit)
}
