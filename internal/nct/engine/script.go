package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
)

// HostFunc handles one nct host call. method is the dotted nct method name
// ("screen.send", "session.metadata", "progress.start", ...) and value is the
// single string argument the script passed. Methods with several arguments
// encode them as JSON, which the app decodes. The returned value is converted
// back to JavaScript. An error rejects the script's promise, which fails the
// run.
type HostFunc func(method, value string) (any, error)

// nctPrelude installs the nct surface before the user source runs. Waits and
// dialogs are added by nctWaitPrelude and nctDialogPrelude; the API reference
// documents them because it mirrors the upstream reference.
//
// __NCT_VERSION__ is replaced with the quoted runtime version. Progress and
// session metadata are synchronous host calls: the API reference calls
// progress without awaiting it, and the metadata properties are plain getters,
// so both must take effect before JavaScript continues.
const nctPrelude = `
globalThis.nct = {
  screen: {
    send(data) {
      return __nctCall("screen.send", data === undefined ? "" : String(data));
    },
    sendLine(data) {
      return __nctCall("screen.sendLine", data === undefined ? "" : String(data));
    },
    clear() {
      return __nctCall("screen.clear", "");
    },
  },
  session: {
    get connected() { return Boolean(__nctCallSync("session.metadata", "connected")); },
    get name() { return __nctStr(__nctCallSync("session.metadata", "name")); },
    get hostname() { return __nctStr(__nctCallSync("session.metadata", "hostname")); },
    get username() { return __nctStr(__nctCallSync("session.metadata", "username")); },
    sleep(ms) { return __nctSleep(ms); },
    startLog(path) {
      return __nctCall("session.startLog", path === undefined ? "" : String(path));
    },
    stopLog() {
      return __nctCall("session.stopLog", "");
    },
    disconnect() {
      return __nctCall("session.disconnect", "");
    },
  },
  progress: {
    start(label, total) {
      return __nctCallSync("progress.start", JSON.stringify({
        label: label === undefined ? "" : String(label),
        total: Number(total) || 0,
      }));
    },
    set(current, detail) {
      return __nctCallSync("progress.set", JSON.stringify({
        current: Number(current) || 0,
        detail: detail === undefined ? "" : String(detail),
      }));
    },
    step(detail) {
      return __nctCallSync("progress.step", JSON.stringify({
        detail: detail === undefined ? "" : String(detail),
      }));
    },
    done() {
      return __nctCallSync("progress.done", "");
    },
  },
  log(message) {
    return __nctCall("log", message === undefined ? "" : String(message));
  },
  sleep(ms) { return __nctSleep(ms); },
  version: __NCT_VERSION__,
};
// console exposes log only, matching the upstream surface. Other console
// methods are absent rather than silent no-ops.
globalThis.console = {
  log(message) {
    return __nctCall("console.log", message === undefined ? "" : String(message));
  },
};
function __nctStr(value) {
  return (value === undefined || value === null) ? "" : String(value);
}
function __nctSleep(ms) {
  const delay = Number(ms);
  return new Promise((resolve) => setTimeout(resolve, Number.isFinite(delay) && delay > 0 ? delay : 0));
}
`

// The upstream source-wrapping rules. An async IIFE at the start runs exactly
// as written; a script that defines main is wrapped with an appended await;
// everything else is wrapped as bare statements.
var (
	asyncIIFEStart = regexp.MustCompile(`^\s*\(async\s*(?:\(\s*\)\s*=>|function\s*\(\s*\)\s*\{)`)
	mainFunction   = regexp.MustCompile(`(?m)(?:^|\n)\s*(async\s+)?function\s+main\s*\(`)
	asyncMain      = regexp.MustCompile(`(?m)(?:^|\n)\s*async\s+function\s+main\s*\(`)
	// Only a wait that is truly last is stripped: it must start at the start of
	// the text or after a statement boundary, and only whitespace or comments
	// may follow it. The boundary is kept in the replacement.
	trailingMain = regexp.MustCompile(
		`(?s)(^|[;{}\n])\s*await\s+main\s*\(\s*\)\s*;?\s*(?:(?://[^\n]*(?:\n|$))|(?:/\*.*?\*/))*\s*$`)
)

// wrapScriptSource applies the upstream rules and prepends the nct prelude.
// Empty or whitespace-only source is rejected before a wrapper is built. The
// resulting script's last expression is a promise the event loop awaits.
func wrapScriptSource(source, version string) (string, error) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return "", errors.New("Script content is empty")
	}
	prelude := strings.ReplaceAll(nctPrelude, "__NCT_VERSION__", strconv.Quote(version))
	prelude += "\n" + nctWaitPrelude + "\n" + nctDialogPrelude
	if asyncIIFEStart.MatchString(trimmed) {
		return prelude + "\n" + source, nil
	}
	if mainFunction.MatchString(trimmed) {
		body := trailingMain.ReplaceAllString(trimmed, "$1")
		await := "await main();"
		if !asyncMain.MatchString(trimmed) {
			await = "await Promise.resolve(main());"
		}
		return prelude + "\n(async () => {\n" + body + "\n" + await + "\n})()", nil
	}
	return prelude + "\n(async () => {\n" + source + "\n})()", nil
}

// RunScript runs source with the nct prelude installed and the supplied host
// callback for every nct call. It drives the engine's event loop, because the
// minimal surface is asynchronous: screen writes resolve from the host and
// nct.sleep uses a timer. Cancelling ctx interrupts the running script.
//
// RunScript is the worker-side entry point; the host process never evaluates
// script source.
func (e *Engine) RunScript(ctx context.Context, source string, host HostFunc) error {
	loop, err := eventloop.New(e.runtime, eventloop.Options{
		OnIdle: e.onIdle,
		OnWake: e.onWake,
	})
	if err != nil {
		return err
	}
	var limitErr atomic.Pointer[LimitError]
	if err := e.runtime.SetGlobal("__nctCall", e.nctCall(loop, host, &limitErr)); err != nil {
		return err
	}
	if err := e.runtime.SetGlobal("__nctCallSync", e.nctSync(host)); err != nil {
		return err
	}
	rows, cols, currentRow := e.screen.Rows, e.screen.Cols, e.screen.CurrentRow
	if rows <= 0 {
		rows = 24
	}
	if cols <= 0 {
		cols = 80
	}
	if currentRow < 0 {
		currentRow = 0
	}
	if err := e.runtime.SetGlobal("__nctScreen", map[string]any{
		"rows": rows, "cols": cols, "currentRow": currentRow,
	}); err != nil {
		return err
	}
	wrapped, err := wrapScriptSource(source, e.version)
	if err != nil {
		return err
	}
	script, err := moejs.CompileScript("nct", wrapped)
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
	if limit := limitErr.Load(); limit != nil {
		// The limit interrupted the loop; report the typed breach rather than
		// the generic interruption that stopped it.
		return limit
	}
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
func (e *Engine) nctCall(loop *eventloop.Loop, host HostFunc, limitErr *atomic.Pointer[LimitError]) moejs.NativeFunc {
	var pending atomic.Int64
	return func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		if pending.Add(1) > MaxPendingRPCs {
			pending.Add(-1)
			limit := &LimitError{Resource: "pending RPC", Limit: MaxPendingRPCs}
			limitErr.CompareAndSwap(nil, limit)
			// An interrupt stops the whole run even if the script would catch
			// the thrown error and continue issuing calls.
			loop.Interrupt(limit.Error())
			return moejs.Undefined(), limit
		}
		method := moejs.Arg(args, 0).String()
		value := moejs.Arg(args, 1).String()
		promise, settle := loop.NewPromise()
		go func() {
			defer pending.Add(-1)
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

// nctSync makes the JavaScript bridge function for calls that must take effect
// before JavaScript continues: the nct.session metadata getters and the
// progress updates. It blocks the script's goroutine on the host answer, which
// is safe because the worker's RPC loop runs on another goroutine.
func (e *Engine) nctSync(host HostFunc) moejs.NativeFunc {
	return func(realm *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		method := moejs.Arg(args, 0).String()
		value := moejs.Arg(args, 1).String()
		var result any
		var err error
		if host != nil {
			result, err = host(method, value)
		}
		if err != nil {
			return moejs.Undefined(), err
		}
		return realm.FromGo(result)
	}
}

// rejectedScriptError renders a rejected promise as the run's failure. A
// thrown Error carries a message property; any other value falls back to its
// string form.
func rejectedScriptError(rt *moejs.Runtime, value moejs.Value) error {
	if !value.IsUndefined() && !value.IsNull() {
		if message, err := rt.Get(value, "message"); err == nil && !message.IsUndefined() {
			// Keep a distinct error class: an EvalError from the dynamic-code
			// ban is otherwise indistinguishable from a generic script
			// failure. A plain Error's message is the run failure upstream
			// records (for example "Dialog timed out").
			if name, nameErr := rt.Get(value, "name"); nameErr == nil &&
				!name.IsUndefined() && name.String() != "" && name.String() != "Error" {
				return fmt.Errorf("%s: %s", name.String(), message.String())
			}
			return errors.New(message.String())
		}
	}
	if value.IsUndefined() {
		return errors.New("script failed")
	}
	return fmt.Errorf("%s", value.String())
}
