//go:build !ios && !android

package app

// Ticket-14 contract tests: the scripts_reference result keeps the upstream
// structure and API names with the three required edits, and run records
// expose the progress fields the nct API updates.

import (
	"strings"
	"testing"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

func TestMCPScriptsReferenceKeepsStructureWithRequiredEdits(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	// reference is a read tool: it must work in observer mode.
	fixture.setMode(appmcp.ModeObserver)

	result := callMCPTool(t, fixture, "scripts_reference", nil)
	requireMCPWriteOK(t, "scripts_reference", result)
	reference, ok := result["reference"].(string)
	if !ok || strings.TrimSpace(reference) == "" {
		t.Fatalf("scripts_reference reference = %#v", result["reference"])
	}

	for _, want := range []string{
		"# Netcatty automation script reference",
		"## Script source wrapping",
		"## Triggers and host targeting",
		"## nct API reference",
		"### nct.screen",
		"### nct.session",
		"### nct.dialog",
		"### nct.progress",
		"### nct.log",
		"## Minimal template",
		"waitForPrompt",
		"waitForText",
		"waitForRegex",
		"waitForAny",
		"sendLine",
		"getText",
		"startLog",
		"stopLog",
		"disconnect",
		"nct.progress.start",
		"isolated Go worker process running moejs",
		"label only",
		"rejects Python scripts",
		"native desktop dialogs",
	} {
		if !strings.Contains(reference, want) {
			t.Fatalf("reference is missing %q", want)
		}
	}
	if strings.Contains(reference, "Node vm") {
		t.Fatal("reference still describes the Node vm sandbox")
	}
}

func TestMCPScriptsRunsListSerializesProgressFields(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	runtime.addRun(nctruntime.Run{
		ID: "run-progress", ScriptID: "script-1", ScriptLabel: "Steps",
		SessionID: string(fixture.localSession), Status: nctruntime.StatusCompleted,
		StartedAt: base, EndedAt: base.Add(2 * time.Second),
		StepIndex: 2, TotalSteps: 5, ProgressMode: "determinate",
		ProgressLabel: "steps", ProgressCurrent: 2, ProgressTotal: 5,
		ActivityLabel: "halfway", WaitingFor: "",
	})

	result := callMCPTool(t, fixture, "scripts_runs_list", nil)
	requireMCPWriteOK(t, "scripts_runs_list", result)
	runs := result["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("runs = %#v, want one", runs)
	}
	record := runs[0].(map[string]any)
	if record["stepIndex"] != 2 || record["totalSteps"] != 5 ||
		record["progressMode"] != "determinate" || record["progressLabel"] != "steps" ||
		record["progressCurrent"] != 2 || record["progressTotal"] != 5 ||
		record["activityLabel"] != "halfway" {
		t.Fatalf("progress record = %#v", record)
	}
}
