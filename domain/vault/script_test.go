package vault

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/mslxl/natcatty/domain/model"
)

func TestSnippetDecodesOldRowAsManualJavaScriptSnippet(t *testing.T) {
	var snippet Snippet
	if err := json.Unmarshal([]byte(`{"id":"old","label":"Uptime","command":"uptime","tags":["ops"]}`), &snippet); err != nil {
		t.Fatalf("decode the old row: %v", err)
	}
	if snippet.IsScript() {
		t.Fatalf("an old row decoded as a script: %+v", snippet)
	}
	if snippet.Kind != "" || snippet.EffectiveLanguage() != ScriptLanguageJavaScript ||
		snippet.EffectiveTrigger() != ScriptTriggerManual {
		t.Fatalf("old-row defaults = kind %q language %q trigger %q",
			snippet.Kind, snippet.EffectiveLanguage(), snippet.EffectiveTrigger())
	}
	if snippet.Command != "uptime" || !reflect.DeepEqual(snippet.Tags, []string{"ops"}) {
		t.Fatalf("old row lost fields: %+v", snippet)
	}
}

func TestScriptFieldsRoundTripThroughJSON(t *testing.T) {
	script := Snippet{
		ID: "script-1", Label: "Deploy", Command: "nct.log('x')",
		Kind: SnippetKindScript, Language: ScriptLanguageJavaScript,
		Description: "deploys the app", Trigger: ScriptTriggerOnOutput,
		TriggerPattern: "ready|failed",
		Tags:           []string{"ops"}, Targets: []model.HostID{"host-1"},
		TargetGroups: []string{"prod"}, Package: "ops/web",
	}
	data, err := json.Marshal(script)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded Snippet
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(decoded, script) {
		t.Fatalf("round trip = %+v, want %+v", decoded, script)
	}
}

func TestNormalizeScriptDraftDefaultsAndValidates(t *testing.T) {
	draft, err := NormalizeScriptDraft(ScriptDraft{
		SnippetDraft: SnippetDraft{
			Label: "  Deploy ", Command: "nct.log('x')", Package: "ops",
			TargetsAllHosts: true, Targets: []model.HostID{"host-1"},
		},
	})
	if err != nil {
		t.Fatalf("NormalizeScriptDraft: %v", err)
	}
	if draft.Label != "Deploy" || draft.Language != ScriptLanguageJavaScript ||
		draft.Trigger != ScriptTriggerManual || draft.Targets != nil {
		t.Fatalf("normalized script = %+v", draft)
	}

	onOutput, err := NormalizeScriptDraft(ScriptDraft{
		SnippetDraft: SnippetDraft{Label: "x", Command: "nct.log('x')"},
		Trigger:      ScriptTriggerOnOutput, TriggerPattern: "^ready$",
	})
	if err != nil {
		t.Fatalf("onOutput script: %v", err)
	}
	if onOutput.Trigger != ScriptTriggerOnOutput || onOutput.TriggerPattern != "^ready$" {
		t.Fatalf("onOutput = %+v", onOutput)
	}

	cases := []struct {
		name  string
		draft ScriptDraft
		field Field
		rule  Rule
	}{
		{
			name:  "missing label",
			draft: ScriptDraft{SnippetDraft: SnippetDraft{Command: "nct.log('x')"}},
			field: FieldSnippet, rule: RuleRequired,
		},
		{
			name:  "missing content",
			draft: ScriptDraft{SnippetDraft: SnippetDraft{Label: "x"}},
			field: FieldSnippetCommand, rule: RuleRequired,
		},
		{
			name: "invalid language",
			draft: ScriptDraft{
				SnippetDraft: SnippetDraft{Label: "x", Command: "nct.log('x')"},
				Language:     "ruby",
			},
			field: FieldSnippetLanguage, rule: RuleUnsupported,
		},
		{
			name: "invalid trigger",
			draft: ScriptDraft{
				SnippetDraft: SnippetDraft{Label: "x", Command: "nct.log('x')"},
				Trigger:      "sometimes",
			},
			field: FieldSnippetTrigger, rule: RuleUnsupported,
		},
		{
			name: "onOutput without pattern",
			draft: ScriptDraft{
				SnippetDraft: SnippetDraft{Label: "x", Command: "nct.log('x')"},
				Trigger:      ScriptTriggerOnOutput,
			},
			field: FieldSnippetTriggerPattern, rule: RuleRequired,
		},
		{
			name: "onOutput invalid pattern",
			draft: ScriptDraft{
				SnippetDraft: SnippetDraft{Label: "x", Command: "nct.log('x')"},
				Trigger:      ScriptTriggerOnOutput, TriggerPattern: "[unclosed",
			},
			field: FieldSnippetTriggerPattern, rule: RuleInvalid,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var invalid *ValidationError
			_, err := NormalizeScriptDraft(tc.draft)
			if !errors.As(err, &invalid) || invalid.Field != tc.field || invalid.Rule != tc.rule {
				t.Fatalf("error = %v, want %s/%s", err, tc.field, tc.rule)
			}
		})
	}
}

func TestRemoveConnectScriptIDKeepsOrder(t *testing.T) {
	host := Host{ConnectScriptIDs: []string{"a", "b", "c"}}
	pruned, changed := RemoveConnectScriptID(host, "b")
	if !changed || !reflect.DeepEqual(pruned.ConnectScriptIDs, []string{"a", "c"}) {
		t.Fatalf("pruned = %#v changed = %v", pruned.ConnectScriptIDs, changed)
	}
	if _, changed := RemoveConnectScriptID(host, "missing"); changed {
		t.Fatal("an unrelated delete changed the queue")
	}
	single, changed := RemoveConnectScriptID(Host{ConnectScriptIDs: []string{"a"}}, "a")
	if !changed || single.ConnectScriptIDs != nil {
		t.Fatalf("single-entry queue = %#v changed = %v", single.ConnectScriptIDs, changed)
	}
}
