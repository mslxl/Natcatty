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
