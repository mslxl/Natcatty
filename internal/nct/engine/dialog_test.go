package engine_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/mslxl/natcatty/internal/nct/engine"
)

// TestDialogSurfaceSendsUpstreamShapes proves every nct.dialog method crosses
// the host callback with the upstream wire shape and unwraps the answer to the
// documented JavaScript type. select, radio, and checkbox must be one-field
// form calls, matching upstream's convenience helpers.
func TestDialogSurfaceSendsUpstreamShapes(t *testing.T) {
	var mu sync.Mutex
	payloads := map[string][]string{}
	logs := []string{}

	host := func(method, value string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "dialog.alert":
			payloads[method] = append(payloads[method], value)
			return nil, nil
		case "dialog.confirm":
			payloads[method] = append(payloads[method], value)
			return true, nil
		case "dialog.prompt":
			payloads[method] = append(payloads[method], value)
			return "Alice", nil
		case "dialog.form":
			payloads[method] = append(payloads[method], value)
			return formAnswer(t, value), nil
		case "log":
			logs = append(logs, value)
		}
		return nil, nil
	}

	err := engine.New(engine.Options{DisableDynamicCode: true}).RunScript(context.Background(), `
const alertResult = await nct.dialog.alert("hello");
await nct.log(typeof alertResult);
await nct.log(String(await nct.dialog.confirm("sure?")));
await nct.log(await nct.dialog.prompt("name?", "def", { sensitive: true }));
const form = await nct.dialog.form({ message: "form", fields: [{ type: "checkbox", name: "flag" }] });
await nct.log(JSON.stringify(form));
await nct.log(await nct.dialog.select("pick", ["x", { label: "Y", value: "y" }], "y"));
await nct.log(await nct.dialog.radio("pick", ["x", "y"], "x"));
await nct.log(String(await nct.dialog.checkbox("ok?", true)));
`, host)
	if err != nil {
		t.Fatalf("RunScript: %v", err)
	}

	wantLogs := []string{"undefined", "true", "Alice", `{"flag":true}`, "y", "x", "true"}
	if len(logs) != len(wantLogs) {
		t.Fatalf("logs = %#v, want %#v", logs, wantLogs)
	}
	for index := range wantLogs {
		if logs[index] != wantLogs[index] {
			t.Fatalf("log %d = %q, want %q", index, logs[index], wantLogs[index])
		}
	}

	if got := payloads["dialog.alert"]; len(got) != 1 || got[0] != `{"message":"hello"}` {
		t.Fatalf("alert payloads = %#v", got)
	}
	if got := payloads["dialog.confirm"]; len(got) != 1 || got[0] != `{"message":"sure?"}` {
		t.Fatalf("confirm payloads = %#v", got)
	}
	if got := payloads["dialog.prompt"]; len(got) != 1 ||
		got[0] != `{"message":"name?","defaultValue":"def","sensitive":true}` {
		t.Fatalf("prompt payloads = %#v", got)
	}
	if got := payloads["dialog.form"]; len(got) != 4 {
		t.Fatalf("form payloads = %#v, want four (form and three helpers)", got)
	} else {
		// The convenience helpers are one-field form calls whose default uses
		// upstream's defaultValue key and whose label is the message.
		for index, want := range map[int]string{
			1: `"defaultValue":"y"`,
			2: `"defaultValue":"x"`,
			3: `"defaultValue":true`,
		} {
			if !strings.Contains(got[index], want) {
				t.Fatalf("form payload %d = %s, want %s", index, got[index], want)
			}
		}
		if !strings.Contains(got[1], `"label":"pick"`) {
			t.Fatalf("select payload = %s, want the message as its label", got[1])
		}
	}
}

// formAnswer returns the answer a host would send for one form request. It
// distinguishes the direct form from the select, radio, and checkbox helpers
// by their synthesized field type.
func formAnswer(t *testing.T, value string) map[string]any {
	t.Helper()
	var spec struct {
		Message string `json:"message"`
		Fields  []struct {
			Type string `json:"type"`
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(value), &spec); err != nil {
		t.Fatalf("form payload is not JSON: %v (%s)", err, value)
	}
	if spec.Message == "form" || len(spec.Fields) != 1 {
		return map[string]any{"flag": true}
	}
	switch spec.Fields[0].Type {
	case "select":
		return map[string]any{"value": "y"}
	case "radio":
		return map[string]any{"value": "x"}
	case "checkbox":
		return map[string]any{"value": true}
	}
	return map[string]any{"flag": true}
}

// TestDialogSelectMutatesNoGlobalState repeats select twice with different
// answers, pinning that the helper unwraps each response rather than keeping
// the first.
func TestDialogSelectMutatesNoGlobalState(t *testing.T) {
	var mu sync.Mutex
	var logs []string
	err := engine.New(engine.Options{DisableDynamicCode: true}).RunScript(context.Background(), `
await nct.log(await nct.dialog.select("one", ["a", "b"], "a"));
await nct.log(await nct.dialog.select("two", ["a", "b"], "b"));
`, func(method, value string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "dialog.form":
			if strings.Contains(value, `"one"`) {
				return map[string]any{"value": "a"}, nil
			}
			return map[string]any{"value": "b"}, nil
		case "log":
			logs = append(logs, value)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("RunScript: %v", err)
	}
	if len(logs) != 2 || logs[0] != "a" || logs[1] != "b" {
		t.Fatalf("logs = %#v, want [a b]", logs)
	}
}
