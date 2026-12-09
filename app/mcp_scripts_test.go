//go:build !ios && !android

package app

// Contract tests for the script Vault tools that share the Snippet record
// space: create, list, get, delete, kind guards, and host-queue pruning run
// through the real External MCP policy handler over a real SQLite Vault.

import (
	"strings"
	"testing"

	appmcp "github.com/mslxl/natcatty/application/mcp"
)

func TestMCPScriptsCreateListGetDelete(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	empty := callMCPTool(t, fixture, "scripts_list", nil)
	requireMCPWriteOK(t, "scripts_list", empty)
	requireMCPResultKeys(t, "scripts_list", empty, "ok", "scripts")
	if scripts := empty["scripts"].([]any); len(scripts) != 0 {
		t.Fatalf("scripts = %#v, want empty", scripts)
	}

	created := callMCPTool(t, fixture, "scripts_create", map[string]any{
		"label": "  Deploy app  ", "content": "nct.log('deploy')",
		"tags": `["ops","web"]`, "targets": `["host-1"]`, "package": "ops/web",
		"description": "Runs the deploy",
	})
	requireMCPWriteOK(t, "scripts_create", created)
	requireMCPResultKeys(t, "scripts_create", created, "ok", "script")
	createdDetail := created["script"].(map[string]any)
	requireMCPResultKeys(t, "script", createdDetail,
		"id", "label", "kind", "tags", "targets", "targetGroups",
		"targetsAllHosts", "package", "language", "description", "trigger",
		"triggerPattern", "command")
	if createdDetail["label"] != "Deploy app" || createdDetail["kind"] != "script" ||
		createdDetail["language"] != "javascript" || createdDetail["trigger"] != "manual" ||
		createdDetail["command"] != "nct.log('deploy')" || createdDetail["package"] != "ops/web" ||
		createdDetail["description"] != "Runs the deploy" {
		t.Fatalf("created script = %#v", createdDetail)
	}
	scriptID := createdDetail["id"].(string)

	onOutput := callMCPTool(t, fixture, "scripts_create", map[string]any{
		"label": "On failure", "content": "nct.log('failed')",
		"trigger": "onOutput", "triggerPattern": "error|failed",
	})
	requireMCPWriteOK(t, "scripts_create", onOutput)
	onOutputDetail := onOutput["script"].(map[string]any)
	if onOutputDetail["trigger"] != "onOutput" || onOutputDetail["triggerPattern"] != "error|failed" {
		t.Fatalf("onOutput script = %#v", onOutputDetail)
	}

	listed := callMCPTool(t, fixture, "scripts_list", nil)
	requireMCPWriteOK(t, "scripts_list", listed)
	scripts := listed["scripts"].([]any)
	if len(scripts) != 2 {
		t.Fatalf("scripts = %d, want 2", len(scripts))
	}
	first := scripts[0].(map[string]any)
	if first["id"] != scriptID {
		t.Fatalf("scripts are not in Vault order: %#v", scripts)
	}
	if _, present := first["command"]; present {
		t.Fatalf("scripts_list leaked source: %#v", first)
	}

	got := callMCPTool(t, fixture, "scripts_get", map[string]any{"scriptId": scriptID})
	requireMCPWriteOK(t, "scripts_get", got)
	requireMCPResultKeys(t, "scripts_get", got, "ok", "script")
	gotScript := got["script"].(map[string]any)
	if gotScript["command"] != "nct.log('deploy')" || gotScript["trigger"] != "manual" {
		t.Fatalf("scripts_get = %#v", gotScript)
	}

	// Text-Snippet tools never see or accept the script row.
	snippets := callMCPTool(t, fixture, "snippets_list", nil)
	requireMCPWriteOK(t, "snippets_list", snippets)
	if records := snippets["snippets"].([]any); len(records) != 0 {
		t.Fatalf("snippets_list exposed scripts: %#v", records)
	}
	snippetGet := callMCPTool(t, fixture, "snippets_get", map[string]any{"snippetId": scriptID})
	requireMCPReadError(t, "snippets_get", snippetGet,
		`Snippet "`+scriptID+`" was not found.`)
	snippetUpdate := callMCPTool(t, fixture, "snippets_update", map[string]any{
		"snippetId": scriptID, "label": "hijacked",
	})
	requireMCPWriteCode(t, "snippets_update", snippetUpdate, appmcp.CodeNotFound)
	snippetRun := callMCPTool(t, fixture, "snippets_run", map[string]any{
		"snippetId": scriptID, "sessionId": string(fixture.localSession),
	})
	requireMCPWriteCode(t, "snippets_run", snippetRun, appmcp.CodeInvalidArgument)

	deleted := callMCPTool(t, fixture, "scripts_delete", map[string]any{"scriptId": scriptID})
	requireMCPWriteOK(t, "scripts_delete", deleted)
	requireMCPResultKeys(t, "scripts_delete", deleted, "ok", "scriptId")
	if deleted["scriptId"] != scriptID {
		t.Fatalf("scripts_delete = %#v", deleted)
	}
	missing := callMCPTool(t, fixture, "scripts_get", map[string]any{"scriptId": scriptID})
	requireMCPWriteCode(t, "scripts_get", missing, appmcp.CodeNotFound)
}

func TestMCPScriptsValidationAndNotFound(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	text := callMCPTool(t, fixture, "snippets_create", map[string]any{
		"label": "text snippet", "content": "uptime",
	})
	requireMCPWriteOK(t, "snippets_create", text)
	snippetID := text["id"].(string)

	cases := []struct {
		name      string
		tool      string
		arguments map[string]any
		code      appmcp.ErrorCode
		message   string
	}{
		{
			name: "missing label", tool: "scripts_create",
			arguments: map[string]any{"content": "nct.log('x')"},
			code:      appmcp.CodeInvalidArgument, message: "label is required.",
		},
		{
			name: "missing content", tool: "scripts_create",
			arguments: map[string]any{"label": "x"},
			code:      appmcp.CodeInvalidArgument, message: "content is required.",
		},
		{
			name: "invalid trigger", tool: "scripts_create",
			arguments: map[string]any{
				"label": "x", "content": "nct.log('x')", "trigger": "sometimes",
			},
			code:    appmcp.CodeInvalidArgument,
			message: "trigger must be manual, onConnect, or onOutput.",
		},
		{
			name: "onOutput without pattern", tool: "scripts_create",
			arguments: map[string]any{
				"label": "x", "content": "nct.log('x')", "trigger": "onOutput",
			},
			code:    appmcp.CodeInvalidArgument,
			message: "triggerPattern is required for onOutput.",
		},
		{
			name: "onOutput invalid pattern", tool: "scripts_create",
			arguments: map[string]any{
				"label": "x", "content": "nct.log('x')", "trigger": "onOutput",
				"triggerPattern": "[unclosed",
			},
			code:    appmcp.CodeInvalidArgument,
			message: "triggerPattern must be a valid regular expression.",
		},
		{
			name: "get missing id", tool: "scripts_get",
			arguments: map[string]any{},
			code:      appmcp.CodeInvalidArgument, message: "scriptId is required.",
		},
		{
			name: "get unknown", tool: "scripts_get",
			arguments: map[string]any{"scriptId": "missing-script"},
			code:      appmcp.CodeNotFound, message: `Script "missing-script" was not found.`,
		},
		{
			name: "get text snippet", tool: "scripts_get",
			arguments: map[string]any{"scriptId": snippetID},
			code:      appmcp.CodeNotFound, message: `Script "` + snippetID + `" was not found.`,
		},
		{
			name: "delete missing id", tool: "scripts_delete",
			arguments: map[string]any{},
			code:      appmcp.CodeInvalidArgument, message: "scriptId is required.",
		},
		{
			name: "delete unknown", tool: "scripts_delete",
			arguments: map[string]any{"scriptId": "missing-script"},
			code:      appmcp.CodeNotFound, message: `Script "missing-script" was not found.`,
		},
		{
			name: "delete text snippet", tool: "scripts_delete",
			arguments: map[string]any{"scriptId": snippetID},
			code:      appmcp.CodeNotFound, message: `Script "` + snippetID + `" was not found.`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := callMCPTool(t, fixture, tc.tool, tc.arguments)
			requireMCPWriteCode(t, tc.tool, result, tc.code)
			if got, _ := result["error"].(string); got != tc.message {
				t.Fatalf("%s error = %q, want %q", tc.tool, got, tc.message)
			}
		})
	}
}

func TestMCPScriptsDeletePrunesHostConnectQueue(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	created := callMCPTool(t, fixture, "scripts_create", map[string]any{
		"label": "Connect setup", "content": "nct.log('ready')", "trigger": "onConnect",
	})
	requireMCPWriteOK(t, "scripts_create", created)
	createdDetail := created["script"].(map[string]any)
	scriptID := createdDetail["id"].(string)

	host, err := fixture.vault.Get(fixture.ctx, fixture.host.ID)
	if err != nil {
		t.Fatalf("get the fixture Host: %v", err)
	}
	host.ConnectScriptIDs = []string{scriptID, "another-script"}
	if err := fixture.database.Save(fixture.ctx, host); err != nil {
		t.Fatalf("store the Host queue: %v", err)
	}

	deleted := callMCPTool(t, fixture, "scripts_delete", map[string]any{"scriptId": scriptID})
	requireMCPWriteOK(t, "scripts_delete", deleted)

	stored, err := fixture.vault.Get(fixture.ctx, fixture.host.ID)
	if err != nil {
		t.Fatalf("get the Host after delete: %v", err)
	}
	if len(stored.ConnectScriptIDs) != 1 || stored.ConnectScriptIDs[0] != "another-script" {
		t.Fatalf("Host queue = %#v, want only the unrelated id", stored.ConnectScriptIDs)
	}
}

// TestMCPHostQueueSurvivesHostEdit proves the connect queue is not part of the
// Host form and an unrelated edit does not wipe it.
func TestMCPHostQueueSurvivesHostEdit(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	host, err := fixture.vault.Get(fixture.ctx, fixture.host.ID)
	if err != nil {
		t.Fatalf("get the fixture Host: %v", err)
	}
	host.ConnectScriptIDs = []string{"script-a", "script-b"}
	if err := fixture.database.Save(fixture.ctx, host); err != nil {
		t.Fatalf("store the Host queue: %v", err)
	}
	updated := callMCPTool(t, fixture, "vault_hosts_update", map[string]any{
		"hostId": string(host.ID), "label": "renamed host",
	})
	requireMCPWriteOK(t, "vault_hosts_update", updated)
	stored, err := fixture.vault.Get(fixture.ctx, host.ID)
	if err != nil {
		t.Fatalf("get the Host: %v", err)
	}
	if strings.Join(stored.ConnectScriptIDs, ",") != "script-a,script-b" {
		t.Fatalf("Host queue = %#v, want the stored order", stored.ConnectScriptIDs)
	}
}
