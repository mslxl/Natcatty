package phoneshell

import (
	"testing"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// TestPhoneSnippetSurfaceOmitsScriptRows proves the phone shell never lists a
// script-kind row and refuses to open its text-send run path.
func TestPhoneSnippetSurfaceOmitsScriptRows(t *testing.T) {
	vault := &snippetTestVault{snippets: []domainvault.Snippet{
		{ID: "script-1", Label: "Auto deploy", Command: "nct.log('deploy')",
			Kind: domainvault.SnippetKindScript, Trigger: domainvault.ScriptTriggerManual},
		{ID: "snippet-1", Label: "Uptime", Command: "uptime"},
	}}
	opener := newSnippetTestOpener()
	shell := newSnippetTestShell(t, vault, opener)
	tt := openSnippetPage(t, shell)

	if tt.HasText("Auto deploy") {
		t.Fatalf("the phone Snippets page listed a script; texts: %v", tt.Texts())
	}
	if !tt.HasText("Uptime") {
		t.Fatalf("the text Snippet is missing; texts: %v", tt.Texts())
	}
	page := shell.vault.snippets
	if len(page.snippets) != 1 || page.snippets[0].ID != "snippet-1" {
		t.Fatalf("phone Snippets = %+v, want only the text Snippet", page.snippets)
	}

	page.beginRun(domainvault.Snippet{
		ID: "script-1", Label: "Auto deploy", Command: "nct.log('deploy')",
		Kind: domainvault.SnippetKindScript,
	})
	if page.run != nil {
		t.Fatal("the script row opened the phone run form")
	}
	if page.runProblem == "" {
		t.Fatal("the refused script run reported no problem")
	}
}
