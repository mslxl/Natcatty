package engine_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/mslxl/natcatty/internal/nct/engine"
)

// TestScreenWaitSurfacePassesStructuredArguments proves each wait method sends
// the runtime's structured request and unwraps the structured result, including
// the screen metrics getText refreshes.
func TestScreenWaitSurfacePassesStructuredArguments(t *testing.T) {
	var mu sync.Mutex
	payloads := map[string][]string{}
	var logs []string
	host := func(method, value string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "screen.waitForText":
			payloads[method] = append(payloads[method], value)
			return `{"value":"READY","index":0}`, nil
		case "screen.waitForAny":
			payloads[method] = append(payloads[method], value)
			return `{"index":1}`, nil
		case "screen.waitForRegex":
			payloads[method] = append(payloads[method], value)
			return `{"value":"x\ny"}`, nil
		case "screen.getText":
			payloads[method] = append(payloads[method], value)
			return `{"text":"line0","rows":30,"cols":100,"currentRow":12}`, nil
		case "log":
			logs = append(logs, value)
		}
		return nil, nil
	}

	err := engine.New(engine.Options{
		DisableDynamicCode: true,
		Screen:             engine.ScreenState{Rows: 40, Cols: 120, CurrentRow: 7},
	}).RunScript(context.Background(), `
const matched = await nct.screen.waitForText("READY", 1234);
const index = await nct.screen.waitForAny(["first", /sec.ond/i], 500);
const value = await nct.screen.waitForRegex(/x.y/s, 600);
await nct.log(matched);
await nct.log(String(index));
await nct.log(value);
await nct.log(nct.screen.rows + "x" + nct.screen.cols + "@" + nct.screen.currentRow);
await nct.log(await nct.screen.getText(0, 0));
await nct.log(nct.screen.rows + "x" + nct.screen.cols + "@" + nct.screen.currentRow);
`, host)
	if err != nil {
		t.Fatalf("RunScript: %v", err)
	}

	wantPayloads := map[string]string{
		"screen.waitForText":  `{"pattern":{"type":"string","value":"READY"},"timeoutMs":1234}`,
		"screen.waitForAny":   `{"patterns":[{"type":"string","value":"first"},{"type":"regex","source":"sec.ond","flags":"i"}],"timeoutMs":500}`,
		"screen.waitForRegex": `{"pattern":{"type":"regex","source":"x.y","flags":"s"},"timeoutMs":600}`,
		"screen.getText":      `{"startRow":0,"endRow":0}`,
	}
	for method, want := range wantPayloads {
		if len(payloads[method]) != 1 {
			t.Fatalf("%s payloads = %#v, want exactly one", method, payloads[method])
		}
		if payloads[method][0] != want {
			t.Fatalf("%s payload = %s, want %s", method, payloads[method][0], want)
		}
	}

	wantLogs := []string{"READY", "1", "x\ny", "40x120@7", "line0", "30x100@12"}
	if len(logs) != len(wantLogs) {
		t.Fatalf("logs = %#v, want %#v", logs, wantLogs)
	}
	for index := range wantLogs {
		if logs[index] != wantLogs[index] {
			t.Fatalf("log %d = %q, want %q", index, logs[index], wantLogs[index])
		}
	}
}

// TestScreenWaitDefaultsAndValidation proves the default timeouts and that a
// non-string waitForText pattern fails before any host call.
func TestScreenWaitDefaultsAndValidation(t *testing.T) {
	var mu sync.Mutex
	payloads := map[string]string{}
	host := func(method, value string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		payloads[method] = value
		switch method {
		case "screen.waitForText":
			return `{"value":""}`, nil
		case "screen.waitForPrompt":
			return `{"index":0}`, nil
		}
		return nil, nil
	}
	err := engine.New(engine.Options{DisableDynamicCode: true}).RunScript(context.Background(), `
await nct.screen.waitForText("ready");
await nct.screen.waitForPrompt();
`, host)
	if err != nil {
		t.Fatalf("RunScript: %v", err)
	}
	if got, want := payloads["screen.waitForText"], `{"pattern":{"type":"string","value":"ready"},"timeoutMs":30000}`; got != want {
		t.Fatalf("waitForText payload = %s, want %s", got, want)
	}
	if got, want := payloads["screen.waitForPrompt"], `{"timeoutMs":60000}`; got != want {
		t.Fatalf("waitForPrompt payload = %s, want %s", got, want)
	}

	err = engine.New(engine.Options{DisableDynamicCode: true}).RunScript(
		context.Background(), `await nct.screen.waitForText(42);`, host)
	if err == nil || !strings.Contains(err.Error(), "waitForText pattern must be a string") {
		t.Fatalf("non-string waitForText error = %v", err)
	}
}
