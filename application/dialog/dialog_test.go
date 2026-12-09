package dialog

import (
	"strings"
	"testing"
	"time"
)

// TestDecodeFormFollowsUpstreamRules pins normalizeDialogFormSpec's static
// rules: field types, names, option shapes, visibleWhen, and number bounds.
func TestDecodeFormFollowsUpstreamRules(t *testing.T) {
	invalid := map[string]string{
		"no fields":           `{"fields":[]}`,
		"unknown type":        `{"fields":[{"type":"slider","name":"x"}]}`,
		"empty name":          `{"fields":[{"type":"textarea","name":""}]}`,
		"reserved name":       `{"fields":[{"type":"textarea","name":"__proto__"}]}`,
		"duplicate name":      `{"fields":[{"type":"textarea","name":"x"},{"type":"textarea","name":"x"}]}`,
		"select no options":   `{"fields":[{"type":"select","name":"x"}]}`,
		"empty option":        `{"fields":[{"type":"select","name":"x","options":[""]}]}`,
		"duplicate option":    `{"fields":[{"type":"select","name":"x","options":["a","a"]}]}`,
		"all disabled":        `{"fields":[{"type":"radio","name":"x","options":[{"label":"A","value":"a","disabled":true}]}]}`,
		"forward visibleWhen": `{"fields":[{"type":"textarea","name":"a","visibleWhen":{"field":"b","truthy":true}},{"type":"textarea","name":"b"}]}`,
		"two operators":       `{"fields":[{"type":"textarea","name":"a"},{"type":"textarea","name":"b","visibleWhen":{"field":"a","equals":1,"truthy":true}}]}`,
		"unknown operator":    `{"fields":[{"type":"textarea","name":"a"},{"type":"textarea","name":"b","visibleWhen":{"field":"a","contains":1}}]}`,
		"step zero":           `{"fields":[{"type":"number","name":"n","step":0}]}`,
		"min over max":        `{"fields":[{"type":"number","name":"n","min":2,"max":1}]}`,
		"unaligned default":   `{"fields":[{"type":"number","name":"n","min":0,"step":2,"defaultValue":3}]}`,
		"default below min":   `{"fields":[{"type":"number","name":"n","min":5,"defaultValue":1}]}`,
		"truthy not true":     `{"fields":[{"type":"textarea","name":"a"},{"type":"textarea","name":"b","visibleWhen":{"field":"a","truthy":1}}]}`,
		"visibleWhen object":  `{"fields":[{"type":"textarea","name":"a"},{"type":"textarea","name":"b","visibleWhen":{"field":"a","equals":{"x":1}}}]}`,
		"visibleWhen null":    `{"fields":[{"type":"textarea","name":"a"},{"type":"textarea","name":"b","visibleWhen":{"field":"a","equals":null}}]}`,
	}
	for name, spec := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode("dialog.form", spec); err == nil {
				t.Fatalf("Decode(%s) succeeded, want an error", spec)
			}
		})
	}

	form, err := Decode("dialog.form", `{
		"title":"Settings",
		"message":"Pick",
		"submitLabel":"Run",
		"cancelLabel":"Back",
		"fields":[
			{"type":"select","name":"mode","options":["fast",{"label":"Slow","value":"slow"}],"defaultValue":"missing"},
			{"type":"checkbox","name":"remember","defaultValue":"yes"},
			{"type":"number","name":"count","min":"0","max":"10","step":"2","defaultValue":"4","required":false},
			{"type":"textarea","name":"note","required":true,
			 "visibleWhen":{"field":"mode","equals":"slow"}}
		]
	}`)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if form.Kind != KindForm || form.Form.Title != "Settings" || len(form.Form.Fields) != 4 {
		t.Fatalf("form = %#v", form.Form)
	}
	if form.Form.SubmitLabel != "Run" || form.Form.CancelLabel != "Back" {
		t.Fatalf("form labels = %q/%q, want Run/Back",
			form.Form.SubmitLabel, form.Form.CancelLabel)
	}
	if form.Form.Fields[0].Required != true {
		t.Fatal("a select must be required by default")
	}
	if form.Form.Fields[1].Required != false {
		t.Fatal("a checkbox must be optional by default")
	}
	if form.Form.Fields[2].Required != false {
		t.Fatal("required:false was ignored")
	}
	if form.Form.Fields[0].Options[1].Label != "Slow" ||
		form.Form.Fields[0].Options[1].Value != "slow" {
		t.Fatalf("options = %#v", form.Form.Fields[0].Options)
	}
	if form.Form.Fields[0].Default != "fast" {
		t.Fatalf("select default = %#v, want the first enabled option", form.Form.Fields[0].Default)
	}
	if form.Form.Fields[1].Default != true {
		t.Fatalf("checkbox default = %#v, want Boolean(\"yes\")", form.Form.Fields[1].Default)
	}
	if form.Form.Fields[2].Default != float64(4) {
		t.Fatalf("number default = %#v, want Number(\"4\")", form.Form.Fields[2].Default)
	}
}

// TestApplyOmitsHiddenAndValidatesVisibleFields pins the submit-time rules:
// hidden fields are neither validated nor returned, and visible fields are
// defaulted and checked against their type.
func TestApplyOmitsHiddenAndValidatesVisibleFields(t *testing.T) {
	request, err := Decode("dialog.form", `{"fields":[
		{"type":"select","name":"mode","options":["a","b"]},
		{"type":"textarea","name":"detail","visibleWhen":{"field":"mode","equals":"a"}},
		{"type":"number","name":"count","min":0,"max":5,"step":1,"required":false},
		{"type":"checkbox","name":"remember","defaultValue":true}
	]}`)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	result, err := Apply(request.Form, map[string]any{
		"mode": "b", "detail": "hidden", "count": "3", "remember": false,
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, exists := result["detail"]; exists {
		t.Fatalf("hidden field was returned: %#v", result)
	}
	if result["mode"] != "b" || result["count"] != float64(3) || result["remember"] != false {
		t.Fatalf("result = %#v", result)
	}

	visible, err := Apply(request.Form, map[string]any{"mode": "a", "detail": "shown"})
	if err != nil {
		t.Fatalf("Apply visible: %v", err)
	}
	if visible["detail"] != "shown" {
		t.Fatalf("visible result = %#v", visible)
	}
	if visible["remember"] != true {
		t.Fatalf("checkbox default = %#v, want true", visible["remember"])
	}
	if _, exists := visible["count"]; exists {
		t.Fatalf("optional empty number was returned: %#v", visible)
	}
}

func TestApplyRejectsInvalidVisibleValues(t *testing.T) {
	request, err := Decode("dialog.form", `{"fields":[
		{"type":"textarea","name":"name"},
		{"type":"select","name":"mode","options":["a","b"]},
		{"type":"number","name":"count","min":0,"max":5,"step":1,"required":false},
		{"type":"checkbox","name":"agree","required":true}
	]}`)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	valid := func() map[string]any {
		return map[string]any{"name": "x", "mode": "a", "count": 1.0, "agree": true}
	}
	cases := map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"required text":       {func(values map[string]any) { values["name"] = "" }, "required"},
		"required whitespace": {func(values map[string]any) { values["name"] = "   " }, "required"},
		"above max":           {func(values map[string]any) { values["count"] = 6.0 }, "above max"},
		"unaligned step":      {func(values map[string]any) { values["count"] = 1.5 }, "step"},
		"required check":      {func(values map[string]any) { values["agree"] = false }, "required"},
		"non-number":          {func(values map[string]any) { values["count"] = "nope" }, "number"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			values := valid()
			test.change(values)
			_, err := Apply(request.Form, values)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Apply error = %v, want %q", err, test.want)
			}
		})
	}
}

// TestNoWindowDefaults pins the upstream no-renderer answers and the exact
// timeout constants.
func TestNoWindowDefaults(t *testing.T) {
	if Timeout != 120*time.Second {
		t.Fatalf("Timeout = %v", Timeout)
	}
	if TimeoutMessage != "Dialog timed out" {
		t.Fatalf("TimeoutMessage = %q", TimeoutMessage)
	}
	confirm, _ := Decode("dialog.confirm", `{"message":"x"}`)
	if value := DefaultResult(confirm); value != false {
		t.Fatalf("confirm default = %#v, want false", value)
	}
	prompt, _ := Decode("dialog.prompt", `{"message":"x","defaultValue":"def"}`)
	if value := DefaultResult(prompt); value != "def" {
		t.Fatalf("prompt default = %#v, want def", value)
	}
	form, _ := Decode("dialog.form", `{"fields":[{"type":"checkbox","name":"x"}]}`)
	if value := DefaultResult(form); len(value.(map[string]any)) != 0 {
		t.Fatalf("form default = %#v, want {}", value)
	}
	alert, _ := Decode("dialog.alert", `{"message":"x"}`)
	if value := DefaultResult(alert); value != nil {
		t.Fatalf("alert default = %#v, want nil", value)
	}
	if value := DefaultResult(Request{Kind: KindWaitTimeout}); value != "abort" {
		t.Fatalf("wait-timeout default = %#v, want abort", value)
	}
}

// TestStopSettlesUpstreamDefaults pins the values upstream's
// defaultDialogValue uses when a run stops. A stopped prompt is empty, not its
// supplied default.
func TestStopSettlesUpstreamDefaults(t *testing.T) {
	prompt, _ := Decode("dialog.prompt", `{"message":"x","defaultValue":"def"}`)
	if value := StopResult(prompt); value != "" {
		t.Fatalf("stopped prompt = %#v, want the empty string", value)
	}
	confirm, _ := Decode("dialog.confirm", `{"message":"x"}`)
	if value := StopResult(confirm); value != false {
		t.Fatalf("stopped confirm = %#v, want false", value)
	}
	form, _ := Decode("dialog.form", `{"fields":[{"type":"textarea","name":"x"}]}`)
	if value := StopResult(form); len(value.(map[string]any)) != 0 {
		t.Fatalf("stopped form = %#v, want {}", value)
	}
	alert, _ := Decode("dialog.alert", `{"message":"x"}`)
	if value := StopResult(alert); value != nil {
		t.Fatalf("stopped alert = %#v, want nil", value)
	}
	if value := StopResult(Request{Kind: KindWaitTimeout}); value != "abort" {
		t.Fatalf("stopped wait-timeout = %#v, want abort", value)
	}
}

// TestCancelRejectsWithUpstreamMessage pins the exact failure a dismissed
// dialog produces.
func TestCancelRejectsWithUpstreamMessage(t *testing.T) {
	for _, spec := range []struct {
		method string
		value  string
	}{
		{"dialog.alert", `{"message":"x"}`},
		{"dialog.confirm", `{"message":"x"}`},
		{"dialog.prompt", `{"message":"x"}`},
		{"dialog.form", `{"fields":[{"type":"textarea","name":"x"}]}`},
	} {
		request, err := Decode(spec.method, spec.value)
		if err != nil {
			t.Fatalf("Decode(%s): %v", spec.method, err)
		}
		if _, err := Resolve(request, Answer{Canceled: true}); err == nil ||
			err.Error() != CancelledMessage {
			t.Fatalf("Resolve(%s canceled) error = %v, want %q", spec.method, err, CancelledMessage)
		}
	}
	if _, err := Resolve(Request{Kind: KindWaitTimeout}, Answer{Canceled: true}); err == nil ||
		err.Error() != CancelledMessage {
		t.Fatalf("Resolve(wait-timeout canceled) error = %v, want %q", err, CancelledMessage)
	}
	if value, err := Resolve(Request{Kind: KindWaitTimeout}, Answer{Text: "retry"}); err != nil ||
		value != "retry" {
		t.Fatalf("Resolve(wait-timeout retry) = %#v, %v; want retry", value, err)
	}
}
