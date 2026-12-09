package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

func TestScriptSnippetFieldsPersistAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := t.TempDir() + "/natcatty.db"
	when := time.Unix(1700000000, 0).UTC()

	first, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	script := domainvault.Snippet{
		ID: "script-1", Label: "Deploy", Command: "nct.log('deploy')",
		Kind: domainvault.SnippetKindScript, Language: domainvault.ScriptLanguageJavaScript,
		Description: "deploys the app", Trigger: domainvault.ScriptTriggerOnOutput,
		TriggerPattern: "ready|failed", Package: "ops/web",
		Tags: []string{"ops"}, TargetsAllHosts: true,
		OrderKey: 1000, CreatedAt: when, UpdatedAt: when,
	}
	if err := first.SaveSnippet(ctx, script); err != nil {
		t.Fatalf("SaveSnippet: %v", err)
	}
	// An old row decodes with the zero values that mean Snippet/manual/JS.
	old := domainvault.Snippet{
		ID: "old-1", Label: "Uptime", Command: "uptime",
		OrderKey: 2000, CreatedAt: when, UpdatedAt: when,
	}
	if err := first.SaveSnippet(ctx, old); err != nil {
		t.Fatalf("SaveSnippet old: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer second.Close()

	loaded, err := second.GetSnippet(ctx, script.ID)
	if err != nil {
		t.Fatalf("GetSnippet: %v", err)
	}
	if !reflect.DeepEqual(loaded, script) {
		t.Fatalf("script = %+v, want %+v", loaded, script)
	}
	loadedOld, err := second.GetSnippet(ctx, old.ID)
	if err != nil {
		t.Fatalf("GetSnippet old: %v", err)
	}
	if loadedOld.IsScript() || loadedOld.Kind != "" ||
		loadedOld.EffectiveLanguage() != domainvault.ScriptLanguageJavaScript ||
		loadedOld.EffectiveTrigger() != domainvault.ScriptTriggerManual {
		t.Fatalf("old row = %+v", loadedOld)
	}
}
