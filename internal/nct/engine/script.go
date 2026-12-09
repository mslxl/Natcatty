package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
)

// HostFunc handles one nct host call. method is the dotted nct method name
// ("screen.send", "screen.sendLine", "log", "console.log") and value is the
// single string argument the script passed. The returned value is converted
// back to JavaScript; the minimal ticket-09 surface ignores it. An error
// rejects the script's promise, which fails the run.
type HostFunc func(method, value string) (any, error)

// nctPrelude installs the minimal nct surface before the user source runs.
// Only the methods ticket 09 needs are present; later tickets extend this
// prelude without changing the worker protocol.
const nctPrelude = `
globalThis.nct = {
  screen: {
    send(data) {
      return __nctCall("screen.send", data === undefined ? "" : String(data));
    },
    sendLine(data) {
      return __nctCall("screen.sendLine", data === undefined ? "" : String(data));
    },
  },
  log(message) {
    return __nctCall("log", message === undefined ? "" : String(message));
  },
  sleep(ms) {
    const delay = Number(ms);
    return new Promise((resolve) => setTimeout(resolve, Number.isFinite(delay) && delay > 0 ? delay : 0));
  },
  version: "natcatty-go",
};
globalThis.console = globalThis.console || {};
globalThis.console.log = function (message) {
  return __nctCall("console.log", message === undefined ? "" : String(message));
};
`

// wrapScriptSource follows the upstream rules closely enough for the minimal
// runtime: an async IIFE runs as-is; everything else runs inside an async
// wrapper that also awaits a top-level main function when the script defines
// one. The wrapper's promise is the script's result.
func wrapScriptSource(source string) string {
	trimmed := strings.TrimSpace(source)
	if strings.HasPrefix(trimmed, "(async") || strings.HasPrefix(trimmed, "( async") {
		return nctPrelude + "\n" + source
	}
	return nctPrelude + "\n(async () => {\n" + source +
		"\nif (typeof main === \"function\") { await main(); }\n})()"
}

// RunScript runs source with the nct prelude installed and the supplied host
// callback for every nct call. It drives the engine's event loop, because the
// minimal surface is asynchronous: screen writes resolve from the host and
// nct.sleep uses a timer. Cancelling ctx interrupts the running script.
//
// RunScript is the worker-side entry point; the host process never evaluates
// script source.
func (e *Engine) RunScript(ctx context.Context, source string, host HostFunc) error {
	loop, err := eventloop.New(e.runtime, eventloop.Options{})
	if err != nil {
		return err
	}
	if err := e.runtime.SetGlobal("__nctCall", e.nctCall(loop, host)); err != nil {
		return err
	}
	script, err := moejs.CompileScript("nct", wrapScriptSource(source))
	if err != nil {
		return err
	}

	e.mu.Lock()
	e.runLoop = loop
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.runLoop = nil
		e.mu.Unlock()
	}()

	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			loop.Interrupt(context.Cause(ctx))
		case <-stopWatch:
		}
	}()

	var result moejs.Value
	err = loop.Run(func(rt *moejs.Runtime) error {
		value, err := rt.RunScript(script)
		result = value
		return err
	})
	close(stopWatch)
	if err != nil {
		return err
	}

	state, value, ok := moejs.PromiseResult(result)
	if !ok {
		return nil
	}
	switch state {
	case moejs.PromiseRejected:
		return rejectedScriptError(e.runtime, value)
	case moejs.PromisePending:
		return errors.New("nct: script did not finish")
	default:
		return nil
	}
}

// nctCall makes the JavaScript bridge function. Each call returns a promise
// that the event loop settles once the host answers, so JavaScript keeps
// running while the app writes to the Session or records a log.
func (e *Engine) nctCall(loop *eventloop.Loop, host HostFunc) moejs.NativeFunc {
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		method := moejs.Arg(args, 0).String()
		value := moejs.Arg(args, 1).String()
		promise, settle := loop.NewPromise()
		go func() {
			var result any
			var err error
			if host != nil {
				result, err = host(method, value)
			}
			settle(func(rt *moejs.Runtime) (moejs.Value, error) {
				if err != nil {
					return moejs.Undefined(), err
				}
				if result == nil {
					return moejs.Undefined(), nil
				}
				return rt.FromGo(result)
			})
		}()
		return promise, nil
	}
}

// rejectedScriptError renders a rejected promise as the run's failure. A
// thrown Error carries a message property; any other value falls back to its
// string form.
func rejectedScriptError(rt *moejs.Runtime, value moejs.Value) error {
	if !value.IsUndefined() && !value.IsNull() {
		if message, err := rt.Get(value, "message"); err == nil && !message.IsUndefined() {
			return errors.New(message.String())
		}
	}
	if value.IsUndefined() {
		return errors.New("script failed")
	}
	return fmt.Errorf("%s", value.String())
}
