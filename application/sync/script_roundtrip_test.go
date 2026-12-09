package sync

import (
	"encoding/json"
	"testing"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// TestScriptFieldsRoundTripThroughSyncPayload proves the new Snippet fields
// survive the sync payload's canonical record, so another device receives the
// script unchanged.
func TestScriptFieldsRoundTripThroughSyncPayload(t *testing.T) {
	payload := Payload{Snippets: []domainvault.Snippet{{
		ID: "script-1", Label: "Deploy", Command: "nct.log('deploy')",
		Kind: domainvault.SnippetKindScript, Language: domainvault.ScriptLanguageJavaScript,
		Description: "deploys the app", Trigger: domainvault.ScriptTriggerOnOutput,
		TriggerPattern: "ready|failed", Package: "ops/web",
		Tags: []string{"ops"}, TargetsAllHosts: true, OrderKey: 1000,
	}}}
	snapshot, err := payloadSnapshot(payload)
	if err != nil {
		t.Fatalf("payloadSnapshot: %v", err)
	}
	snippets := recordsByValueID(t, snapshot.Families["snippets"])
	fields, ok := snippets["script-1"]
	if !ok {
		t.Fatalf("sync snippets = %v, want script-1", snippets)
	}
	for key, want := range map[string]string{
		"kind": `"script"`, "language": `"javascript"`,
		"description": `"deploys the app"`, "trigger": `"onOutput"`,
		"triggerPattern": `"ready|failed"`, "command": `"nct.log('deploy')"`,
	} {
		raw, exists := fields[key]
		if !exists {
			t.Fatalf("sync record lost %q: %v", key, fields)
		}
		var decoded string
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode %s: %v", key, err)
		}
		var expected string
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatalf("decode expectation %s: %v", want, err)
		}
		if decoded != expected {
			t.Fatalf("%s = %q, want %q", key, decoded, expected)
		}
	}
}
