package engine_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/nct/engine"
)

// These tests prove the four engine guarantees the nct runtime relies on:
// an interrupt stops a runaway loop, the 64 MiB memory limit stops an
// allocating script, dynamic code generation is disabled, and the
// backtracking regular-expression engine checks interrupts. Every context has
// a hard deadline so a broken guarantee fails the test instead of hanging it.

func TestContextCancellationStopsRunawayLoop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	started := time.Now()
	err := engine.New(engine.Options{}).Run(ctx, `while (true) {}`)
	if !engine.IsInterrupted(err) {
		t.Fatalf("Run(while (true)) error = %v, want an interruption", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("interrupt took %v, want under 5s", elapsed)
	}
}

func TestMemoryLimitStopsAllocatingScript(t *testing.T) {
	// The 30s deadline is a guard against the memory limit silently not
	// firing: the context would then interrupt first and IsMemoryLimit would
	// fail the test instead of hanging it.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const source = `
let keep = [];
while (true) {
	keep.push(new Array(4096).fill(0));
}
`
	err := engine.New(engine.Options{}).Run(ctx, source)
	if !engine.IsMemoryLimit(err) {
		t.Fatalf("Run(allocating loop) error = %v, want the memory limit; limit = %d bytes", err, engine.DefaultMemoryLimit)
	}
}

func TestDynamicCodeDisabled(t *testing.T) {
	for name, source := range map[string]string{
		"eval":      `eval("1 + 1")`,
		"Function":  `new Function("return 1")()`,
		"Function2": `Function("return 1")()`,
	} {
		t.Run(name, func(t *testing.T) {
			err := engine.New(engine.Options{DisableDynamicCode: true}).Run(context.Background(), source)
			if err == nil {
				t.Fatal("dynamic code was compiled, want an EvalError")
			}
			if !strings.Contains(err.Error(), "EvalError") {
				t.Fatalf("error = %v, want an EvalError", err)
			}
		})
	}
}

// TestRunScriptProvidesTheMinimalNCTSurface proves the worker-side entry point
// installs nct.screen.send/sendLine, nct.log, console.log, and nct.sleep, and
// that every host call crosses the callback in script order.
func TestRunScriptProvidesTheMinimalNCTSurface(t *testing.T) {
	type call struct {
		method string
		value  string
	}
	var calls []call
	err := engine.New(engine.Options{DisableDynamicCode: true}).RunScript(
		context.Background(), `
		await nct.screen.send("hello");
		await nct.screen.sendLine("world");
		await nct.log("note");
		console.log("console note");
		await nct.sleep(0);
	`, func(method, value string) (any, error) {
			calls = append(calls, call{method: method, value: value})
			return nil, nil
		})
	if err != nil {
		t.Fatalf("RunScript: %v", err)
	}
	want := []call{
		{method: "screen.send", value: "hello"},
		{method: "screen.sendLine", value: "world"},
		{method: "log", value: "note"},
		{method: "console.log", value: "console note"},
	}
	if len(calls) != len(want) {
		t.Fatalf("host calls = %#v, want %#v", calls, want)
	}
	for index := range want {
		if calls[index] != want[index] {
			t.Fatalf("host call %d = %#v, want %#v", index, calls[index], want[index])
		}
	}
}

// TestRunScriptAwaitsMainAndReportsRejection proves the source wrapper calls a
// top-level main function and that a thrown error becomes the run's error.
func TestRunScriptAwaitsMainAndReportsRejection(t *testing.T) {
	var mu sync.Mutex
	var order []string
	err := engine.New(engine.Options{}).RunScript(context.Background(), `
async function main() {
	await nct.screen.send("from-main");
}
`, func(method, value string) (any, error) {
		mu.Lock()
		order = append(order, method+":"+value)
		mu.Unlock()
		return nil, nil
	})
	if err != nil {
		t.Fatalf("RunScript(main): %v", err)
	}
	if len(order) != 1 || order[0] != "screen.send:from-main" {
		t.Fatalf("main calls = %#v", order)
	}

	err = engine.New(engine.Options{}).RunScript(context.Background(), `
throw new Error("boom");
`, nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("RunScript(throwing) error = %v, want boom", err)
	}
}

// TestRunScriptRemainingNCTSurface covers the ticket-14 API: session metadata
// getters, screen.clear, startLog/stopLog, disconnect, progress, and version.
// Metadata and progress are synchronous host calls, so their order is exact.
func TestRunScriptRemainingNCTSurface(t *testing.T) {
	type call struct {
		method string
		value  string
	}
	var calls []call
	err := engine.New(engine.Options{Version: "9.9.9"}).RunScript(
		context.Background(), `
		await nct.screen.send(nct.version);
		await nct.screen.send(nct.session.name + "|" + nct.session.hostname + "|" + nct.session.username + "|" + nct.session.connected);
		await nct.screen.clear();
		await nct.session.startLog("/tmp/script.log");
		await nct.session.stopLog();
		await nct.session.disconnect();
		nct.progress.start("steps", 3);
		nct.progress.set(1, "working");
		nct.progress.step("more");
		nct.progress.done();
		await nct.log("done");
	`, func(method, value string) (any, error) {
			calls = append(calls, call{method: method, value: value})
			switch method {
			case "session.metadata":
				switch value {
				case "connected":
					return true, nil
				case "name":
					return "Session A", nil
				case "hostname":
					return "host.example", nil
				case "username":
					return "alice", nil
				}
			}
			return nil, nil
		})
	if err != nil {
		t.Fatalf("RunScript: %v", err)
	}
	want := []call{
		{method: "screen.send", value: "9.9.9"},
		{method: "session.metadata", value: "name"},
		{method: "session.metadata", value: "hostname"},
		{method: "session.metadata", value: "username"},
		{method: "session.metadata", value: "connected"},
		{method: "screen.send", value: "Session A|host.example|alice|true"},
		{method: "screen.clear", value: ""},
		{method: "session.startLog", value: "/tmp/script.log"},
		{method: "session.stopLog", value: ""},
		{method: "session.disconnect", value: ""},
		{method: "progress.start", value: `{"label":"steps","total":3}`},
		{method: "progress.set", value: `{"current":1,"detail":"working"}`},
		{method: "progress.step", value: `{"detail":"more"}`},
		{method: "progress.done", value: ""},
		{method: "log", value: "done"},
	}
	if len(calls) != len(want) {
		t.Fatalf("host calls = %#v, want %#v", calls, want)
	}
	for index := range want {
		if calls[index] != want[index] {
			t.Fatalf("host call %d = %#v, want %#v", index, calls[index], want[index])
		}
	}
}

// TestRunScriptWrappingForms pins the three upstream source-wrapping rules.
// The main cases include a trailing await main() to prove it is stripped
// before the wrapper appends its own call.
func TestRunScriptWrappingForms(t *testing.T) {
	cases := map[string]struct {
		source string
		want   []string
	}{
		"async IIFE runs as-is": {
			source: `(async () => { await nct.screen.send("iife"); })()`,
			want:   []string{"screen.send:iife"},
		},
		"async main is wrapped and awaited once": {
			source: "async function main() { await nct.screen.send(\"main\"); }\nawait main();",
			want:   []string{"screen.send:main"},
		},
		"non-async main is wrapped": {
			source: `function main() { nct.progress.step("sync-main"); }`,
			want:   []string{"progress.step:" + `{"detail":"sync-main"}`},
		},
		"bare statements are wrapped": {
			source: `await nct.screen.send("bare");`,
			want:   []string{"screen.send:bare"},
		},
		"trailing main call with a comment is stripped": {
			source: "async function main() { await nct.screen.send(\"main\"); }\nawait main();\n// done",
			want:   []string{"screen.send:main"},
		},
		"a non-trailing main call is not stripped and keeps statement order": {
			source: "async function main() { await nct.screen.send(\"main\"); }\nawait main();\nawait nct.screen.send(\"after\");",
			want:   []string{"screen.send:main", "screen.send:after", "screen.send:main"},
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			var got []string
			err := engine.New(engine.Options{}).RunScript(
				context.Background(), testCase.source,
				func(method, value string) (any, error) {
					got = append(got, method+":"+value)
					return nil, nil
				})
			if err != nil {
				t.Fatalf("RunScript: %v", err)
			}
			if len(got) != len(testCase.want) {
				t.Fatalf("calls = %#v, want %#v", got, testCase.want)
			}
			for index := range testCase.want {
				if got[index] != testCase.want[index] {
					t.Fatalf("call %d = %q, want %q", index, got[index], testCase.want[index])
				}
			}
		})
	}
}

func TestRunScriptRejectsEmptySource(t *testing.T) {
	err := engine.New(engine.Options{}).RunScript(context.Background(), "  \n\t", nil)
	if err == nil || !strings.Contains(err.Error(), "Script content is empty") {
		t.Fatalf("RunScript(empty) error = %v, want Script content is empty", err)
	}
}

// TestRunScriptReportsIdleAndWake proves the engine tells the worker when the
// loop waits for a host call (so the supervisor suspends the stall watchdog)
// and when it resumes JavaScript (so the watchdog restarts).
func TestRunScriptReportsIdleAndWake(t *testing.T) {
	release := make(chan struct{})
	idle := make(chan struct{}, 4)
	wake := make(chan struct{}, 4)
	done := make(chan error, 1)
	go func() {
		done <- engine.New(engine.Options{
			OnIdle: func() { idle <- struct{}{} },
			OnWake: func() error {
				wake <- struct{}{}
				return nil
			},
		}).RunScript(context.Background(), `await nct.log("hold");`,
			func(string, string) (any, error) {
				<-release
				return nil, nil
			})
	}()

	select {
	case <-idle:
	case <-time.After(10 * time.Second):
		t.Fatal("engine never reported idle while the host call was outstanding")
	}
	close(release)
	select {
	case <-wake:
	case <-time.After(10 * time.Second):
		t.Fatal("engine never reported wake after the host call settled")
	}
	if err := <-done; err != nil {
		t.Fatalf("RunScript: %v", err)
	}
}

// TestRunScriptExposesNoHostOrNodeGlobals proves the only ambient APIs are the
// nct surface, setTimeout, and console.log. A script cannot reach a filesystem,
// network, process, or module loader.
func TestRunScriptExposesNoHostOrNodeGlobals(t *testing.T) {
	source := `
		const denied = [
			"require", "process", "module", "exports", "Buffer",
			"__dirname", "__filename", "fetch", "XMLHttpRequest",
			"WebSocket", "Deno", "Bun", "window", "document", "global",
		];
		for (const name of denied) {
			if (typeof globalThis[name] !== "undefined") {
				throw new Error(name + " is exposed");
			}
		}
		const consoleMethods = Object.keys(console).join(",");
		if (consoleMethods !== "log") {
			throw new Error("console exposes " + consoleMethods);
		}
	`
	if err := engine.New(engine.Options{DisableDynamicCode: true}).
		RunScript(context.Background(), source, nil); err != nil {
		t.Fatalf("RunScript(sandbox check): %v", err)
	}
}

func TestCatastrophicRegexIsInterruptible(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// A lookahead puts the pattern outside the RE2 class, so moejs runs it on
	// its backtracking VM. The inner (a+)+$ over a run of a's followed by b
	// explores exponentially many ways to split the run before the anchor
	// fails; without interrupt checks the context deadline could never stop it.
	source := `/^(?=(a+)+$)/.test("` + strings.Repeat("a", 40) + `b");`

	started := time.Now()
	err := engine.New(engine.Options{}).Run(ctx, source)
	if !engine.IsInterrupted(err) {
		t.Fatalf("Run(catastrophic regex) error = %v, want an interruption", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("regex interruption took %v, want under 5s", elapsed)
	}
}
