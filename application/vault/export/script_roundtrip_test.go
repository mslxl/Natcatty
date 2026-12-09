package vaultexport

import (
	"testing"

	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/domain/vaultimport"
)

// TestScriptFieldsRoundTripThroughExport proves the new script fields survive
// both in-app export formats and the matching import parser.
func TestScriptFieldsRoundTripThroughExport(t *testing.T) {
	script := domainvault.Snippet{
		ID: "script-1", Label: "Deploy", Command: "nct.log('deploy')",
		Kind: domainvault.SnippetKindScript, Language: domainvault.ScriptLanguageJavaScript,
		Description: "deploys the app", Trigger: domainvault.ScriptTriggerOnOutput,
		TriggerPattern: "ready|failed", Package: "ops/web",
		Tags: []string{"ops"}, TargetsAllHosts: true, OrderKey: 1000,
	}
	dataset := Dataset{Snippets: []domainvault.Snippet{script}}

	cases := []struct {
		name   string
		export Format
		parse  vaultimport.Format
	}{
		{name: "full vault JSON", export: FormatJSON, parse: vaultimport.FormatNetcattyJSON},
		{name: "portable Snippets JSON", export: FormatSnippets, parse: vaultimport.FormatSnippets},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := exportDatasetFor(t, dataset, tc.export, Options{})
			result := vaultimport.Parse(tc.parse, string(content), vaultimport.Options{})
			if result.Family == nil || len(result.Family.Snippets) != 1 {
				t.Fatalf("parsed family = %+v", result.Family)
			}
			got := result.Family.Snippets[0]
			if got.Kind != string(domainvault.SnippetKindScript) ||
				got.Language != string(domainvault.ScriptLanguageJavaScript) ||
				got.Description != "deploys the app" ||
				got.Trigger != string(domainvault.ScriptTriggerOnOutput) ||
				got.TriggerPattern != "ready|failed" ||
				got.Command != "nct.log('deploy')" || got.Label != "Deploy" {
				t.Fatalf("round-tripped script = %+v", got)
			}
		})
	}
}
