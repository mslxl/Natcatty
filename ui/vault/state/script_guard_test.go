package state

import (
	"testing"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// TestDesktopSnippetSurfaceOmitsScriptRows proves a script-kind row never
// reaches the text-Snippet list or run seam.
func TestDesktopSnippetSurfaceOmitsScriptRows(t *testing.T) {
	state, repo, runner := newSnippetState(t, nil)
	repo.snippets = []domainvault.Snippet{
		{ID: "script-1", Label: "Auto deploy", Command: "nct.log('deploy')",
			Kind: domainvault.SnippetKindScript, Trigger: domainvault.ScriptTriggerManual},
		{ID: "snippet-1", Label: "Uptime", Command: "uptime"},
	}
	if err := state.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if state.SnippetCount() != 1 {
		t.Fatalf("SnippetCount = %d, want only the text Snippet", state.SnippetCount())
	}
	if _, ok := state.SnippetByID("script-1"); ok {
		t.Fatal("the script row remained addressable as a Snippet")
	}
	if state.BeginSnippetRun("script-1", SnippetDestinationActive) {
		t.Fatal("the script row opened the text-Snippet run path")
	}
	if len(runner.activeCommands) != 0 {
		t.Fatalf("the runner received %q", runner.activeCommands)
	}
}
