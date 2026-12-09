//go:build !ios && !android

package app

// Contract tests for ticket 07: present-field script updates, target scope
// replacement, Host connect queue sync, queue resolution, and the Host Group
// rename/move/delete invariants. They run the real External MCP policy handler
// over a real SQLite Vault.

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

func createMCPScriptRecord(t *testing.T, fixture *mcpWriteFixture,
	arguments map[string]any) (string, map[string]any) {
	t.Helper()
	result := callMCPTool(t, fixture, "scripts_create", arguments)
	requireMCPWriteOK(t, "scripts_create", result)
	detail := result["script"].(map[string]any)
	return detail["id"].(string), detail
}

func createMCPGroup(t *testing.T, fixture *mcpWriteFixture, path string) domainvault.Group {
	t.Helper()
	group, err := fixture.vault.CreateGroup(fixture.ctx, domainvault.GroupDraft{Path: path})
	if err != nil {
		t.Fatalf("create group %q: %v", path, err)
	}
	return group
}

func createMCPHost(t *testing.T, fixture *mcpWriteFixture, label string) domainvault.Host {
	t.Helper()
	host, err := fixture.vault.Create(fixture.ctx, domainvault.Draft{
		Label: label, Hostname: label + ".example", Port: 22,
		Username: "deploy", Protocol: domainvault.ProtocolSSH,
	})
	if err != nil {
		t.Fatalf("create host %q: %v", label, err)
	}
	return host
}

func assignMCPHostGroup(t *testing.T, fixture *mcpWriteFixture,
	hostID model.HostID, groupID string) {
	t.Helper()
	if err := fixture.vault.AssignHostGroup(fixture.ctx, hostID, groupID); err != nil {
		t.Fatalf("assign host %q to group %q: %v", hostID, groupID, err)
	}
}

func mcpHostQueue(t *testing.T, fixture *mcpWriteFixture, hostID model.HostID) []string {
	t.Helper()
	host, err := fixture.vault.Get(fixture.ctx, hostID)
	if err != nil {
		t.Fatalf("get host %q: %v", hostID, err)
	}
	return host.ConnectScriptIDs
}

func mcpStringList(t *testing.T, value any) []string {
	t.Helper()
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("list item %#v is not a string", item)
		}
		out = append(out, text)
	}
	return out
}

func TestMCPScriptsUpdateAppliesPresenceSemantics(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	host := fixture.host
	scriptID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "Deploy", "content": "nct.log('deploy')",
		"tags": `["ops","web"]`, "targets": fmt.Sprintf(`[%q]`, string(host.ID)),
		"package": "ops/web", "description": "deploys the app",
	})

	updated := callMCPTool(t, fixture, "scripts_update", map[string]any{
		"scriptId": scriptID, "label": "Deploy v2",
	})
	requireMCPWriteOK(t, "scripts_update", updated)
	detail := updated["script"].(map[string]any)
	if detail["label"] != "Deploy v2" {
		t.Fatalf("label = %v", detail["label"])
	}
	for key, want := range map[string]any{
		"command":         "nct.log('deploy')",
		"package":         "ops/web",
		"description":     "deploys the app",
		"trigger":         "manual",
		"targetsAllHosts": false,
	} {
		if detail[key] != want {
			t.Fatalf("%s = %#v, want %#v (omitted fields must be untouched)", key, detail[key], want)
		}
	}
	if tags := mcpStringList(t, detail["tags"]); !reflect.DeepEqual(tags, []string{"ops", "web"}) {
		t.Fatalf("tags = %#v", tags)
	}
	if targets := mcpStringList(t, detail["targets"]); !reflect.DeepEqual(targets, []string{string(host.ID)}) {
		t.Fatalf("targets = %#v", targets)
	}

	cleared := callMCPTool(t, fixture, "scripts_update", map[string]any{
		"scriptId": scriptID, "tags": `[]`, "targets": `[]`,
		"description": "re-deployed",
	})
	requireMCPWriteOK(t, "scripts_update", cleared)
	clearedDetail := cleared["script"].(map[string]any)
	if tags := mcpStringList(t, clearedDetail["tags"]); len(tags) != 0 {
		t.Fatalf("tags = %#v, want cleared", tags)
	}
	if targets := mcpStringList(t, clearedDetail["targets"]); len(targets) != 0 {
		t.Fatalf("targets = %#v, want cleared", targets)
	}
	if clearedDetail["description"] != "re-deployed" ||
		clearedDetail["command"] != "nct.log('deploy')" {
		t.Fatalf("cleared update = %#v", clearedDetail)
	}

	onOutput := callMCPTool(t, fixture, "scripts_update", map[string]any{
		"scriptId": scriptID, "trigger": "onOutput", "triggerPattern": "error|failed",
	})
	requireMCPWriteOK(t, "scripts_update", onOutput)
	if got := onOutput["script"].(map[string]any); got["trigger"] != "onOutput" ||
		got["triggerPattern"] != "error|failed" {
		t.Fatalf("onOutput update = %#v", got)
	}

	// Updating only the pattern keeps the stored trigger and source.
	patternOnly := callMCPTool(t, fixture, "scripts_update", map[string]any{
		"scriptId": scriptID, "triggerPattern": "fatal",
	})
	requireMCPWriteOK(t, "scripts_update", patternOnly)
	if got := patternOnly["script"].(map[string]any); got["trigger"] != "onOutput" ||
		got["triggerPattern"] != "fatal" || got["command"] != "nct.log('deploy')" {
		t.Fatalf("pattern-only update = %#v", got)
	}
}

func TestMCPScriptsUpdateValidationAndNotFound(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	scriptID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "Valid", "content": "nct.log('x')",
	})
	text := callMCPTool(t, fixture, "snippets_create", map[string]any{
		"label": "text", "content": "uptime",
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
			name: "missing id", tool: "scripts_update",
			arguments: map[string]any{"label": "x"},
			code:      appmcp.CodeInvalidArgument, message: "scriptId is required.",
		},
		{
			name: "unknown id", tool: "scripts_update",
			arguments: map[string]any{"scriptId": "missing", "label": "x"},
			code:      appmcp.CodeNotFound, message: `Script "missing" was not found.`,
		},
		{
			name: "text snippet", tool: "scripts_update",
			arguments: map[string]any{"scriptId": snippetID, "label": "x"},
			code:      appmcp.CodeNotFound, message: `Script "` + snippetID + `" was not found.`,
		},
		{
			name: "empty label", tool: "scripts_update",
			arguments: map[string]any{"scriptId": scriptID, "label": "  "},
			code:      appmcp.CodeInvalidArgument, message: "label is required.",
		},
		{
			name: "empty content", tool: "scripts_update",
			arguments: map[string]any{"scriptId": scriptID, "content": "  "},
			code:      appmcp.CodeInvalidArgument, message: "content is required.",
		},
		{
			name: "invalid trigger", tool: "scripts_update",
			arguments: map[string]any{"scriptId": scriptID, "trigger": "sometimes"},
			code:      appmcp.CodeInvalidArgument,
			message:   "trigger must be manual, onConnect, or onOutput.",
		},
		{
			name: "onOutput without pattern", tool: "scripts_update",
			arguments: map[string]any{"scriptId": scriptID, "trigger": "onOutput"},
			code:      appmcp.CodeInvalidArgument,
			message:   "triggerPattern is required for onOutput.",
		},
		{
			name: "onOutput invalid pattern", tool: "scripts_update",
			arguments: map[string]any{
				"scriptId": scriptID, "trigger": "onOutput", "triggerPattern": "[unclosed",
			},
			code:    appmcp.CodeInvalidArgument,
			message: "triggerPattern must be a valid regular expression.",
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

func TestMCPScriptsTargetsSetReplacesScope(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	first := fixture.host
	second := createMCPHost(t, fixture, "second")

	scriptID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "Targets", "content": "nct.log('x')",
		"targets": fmt.Sprintf(`[%q]`, string(first.ID)),
	})

	replaced := callMCPTool(t, fixture, "scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targets": fmt.Sprintf(`[%q]`, string(second.ID)),
	})
	requireMCPWriteOK(t, "scripts_targets_set", replaced)
	detail := replaced["script"].(map[string]any)
	if targets := mcpStringList(t, detail["targets"]); !reflect.DeepEqual(targets, []string{string(second.ID)}) {
		t.Fatalf("targets = %#v, want the replacement", targets)
	}

	// Omitting targets keeps them; providing groups merges into the scope.
	grouped := callMCPTool(t, fixture, "scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targetGroups": `["prod"]`,
	})
	requireMCPWriteOK(t, "scripts_targets_set", grouped)
	groupedDetail := grouped["script"].(map[string]any)
	if targets := mcpStringList(t, groupedDetail["targets"]); !reflect.DeepEqual(targets, []string{string(second.ID)}) {
		t.Fatalf("targets = %#v, want preserved", targets)
	}
	if groups := mcpStringList(t, groupedDetail["targetGroups"]); !reflect.DeepEqual(groups, []string{"prod"}) {
		t.Fatalf("targetGroups = %#v", groups)
	}

	// All-Hosts clears every explicit scope.
	all := callMCPTool(t, fixture, "scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targetsAllHosts": "true",
	})
	requireMCPWriteOK(t, "scripts_targets_set", all)
	allDetail := all["script"].(map[string]any)
	if allDetail["targetsAllHosts"] != true {
		t.Fatalf("targetsAllHosts = %#v", allDetail["targetsAllHosts"])
	}
	if targets := mcpStringList(t, allDetail["targets"]); len(targets) != 0 {
		t.Fatalf("targets = %#v, want cleared", targets)
	}
	if groups := mcpStringList(t, allDetail["targetGroups"]); len(groups) != 0 {
		t.Fatalf("targetGroups = %#v, want cleared", groups)
	}

	// Explicit empty arrays clear the scope and turn all-hosts off.
	cleared := callMCPTool(t, fixture, "scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targetsAllHosts": "false", "targets": `[]`, "targetGroups": `[]`,
	})
	requireMCPWriteOK(t, "scripts_targets_set", cleared)
	clearedDetail := cleared["script"].(map[string]any)
	if clearedDetail["targetsAllHosts"] != false ||
		len(mcpStringList(t, clearedDetail["targets"])) != 0 ||
		len(mcpStringList(t, clearedDetail["targetGroups"])) != 0 {
		t.Fatalf("cleared scope = %#v", clearedDetail)
	}

	// The source and kind survive a target-only edit.
	if clearedDetail["command"] != "nct.log('x')" || clearedDetail["kind"] != "script" {
		t.Fatalf("target edit changed the record: %#v", clearedDetail)
	}
}

func TestMCPScriptsTargetsSetValidation(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	text := callMCPTool(t, fixture, "snippets_create", map[string]any{
		"label": "text", "content": "uptime",
	})
	requireMCPWriteOK(t, "snippets_create", text)

	for _, tc := range []struct {
		name      string
		arguments map[string]any
		code      appmcp.ErrorCode
		message   string
	}{
		{
			name:      "missing id",
			arguments: map[string]any{"targets": `[]`},
			code:      appmcp.CodeInvalidArgument,
			message:   "scriptId is required.",
		},
		{
			name:      "unknown id",
			arguments: map[string]any{"scriptId": "missing", "targets": `[]`},
			code:      appmcp.CodeNotFound,
			message:   `Script "missing" was not found.`,
		},
		{
			name:      "text snippet",
			arguments: map[string]any{"scriptId": text["id"], "targets": `[]`},
			code:      appmcp.CodeNotFound,
			message:   `Script "` + text["id"].(string) + `" was not found.`,
		},
		{
			name: "malformed targets",
			arguments: map[string]any{
				"scriptId": text["id"], "targets": `[not-json`,
			},
			code:    appmcp.CodeNotFound,
			message: `Script "` + text["id"].(string) + `" was not found.`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := callMCPTool(t, fixture, "scripts_targets_set", tc.arguments)
			requireMCPWriteCode(t, "scripts_targets_set", result, tc.code)
			if got, _ := result["error"].(string); got != tc.message {
				t.Fatalf("error = %q, want %q", got, tc.message)
			}
		})
	}

	scriptID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "valid", "content": "nct.log('x')",
	})
	malformed := callMCPTool(t, fixture, "scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targets": `[not-json`,
	})
	requireMCPWriteCode(t, "scripts_targets_set", malformed, appmcp.CodeInvalidArgument)
	if got, _ := malformed["error"].(string); got != "targets must be a JSON array of strings." {
		t.Fatalf("malformed targets error = %q", got)
	}
}

func TestMCPScriptsUpdateSyncsHostConnectQueues(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	hostA := createMCPHost(t, fixture, "sync-a")
	hostB := createMCPHost(t, fixture, "sync-b")
	hostC := createMCPHost(t, fixture, "sync-c")
	group := createMCPGroup(t, fixture, "prod")
	hostG := createMCPHost(t, fixture, "sync-group")
	assignMCPHostGroup(t, fixture, hostG.ID, group.ID)

	scriptID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "Connect", "content": "nct.log('connect')", "trigger": "onConnect",
		"targets": fmt.Sprintf(`[%q]`, string(hostA.ID)),
	})
	if queue := mcpHostQueue(t, fixture, hostA.ID); len(queue) != 0 {
		t.Fatalf("create must not write a queue: %#v", queue)
	}

	targets := func(ids ...model.HostID) string {
		return joinHostIDs(ids)
	}
	update := func(arguments map[string]any) {
		t.Helper()
		arguments["scriptId"] = scriptID
		result := callMCPTool(t, fixture, "scripts_update", arguments)
		requireMCPWriteOK(t, "scripts_update", result)
	}

	// Only a newly targeted Host gains a queue entry; one that was already
	// an explicit target (but never queued) is not re-added.
	update(map[string]any{"targets": targets(hostA.ID, hostB.ID)})
	if queue := mcpHostQueue(t, fixture, hostA.ID); len(queue) != 0 {
		t.Fatalf("host A queue = %#v, want untouched", queue)
	}
	if queue := mcpHostQueue(t, fixture, hostB.ID); !reflect.DeepEqual(queue, []string{scriptID}) {
		t.Fatalf("host B queue = %#v, want the new target", queue)
	}

	// Dropping a target removes it from that Host's queue.
	update(map[string]any{"targets": targets(hostA.ID)})
	if queue := mcpHostQueue(t, fixture, hostB.ID); len(queue) != 0 {
		t.Fatalf("host B queue = %#v, want removed", queue)
	}

	// A queue-only binding on an untargeted Host is still an "every queue"
	// removal for all-hosts and for leaving onConnect.
	setQueue := func(hostID model.HostID) {
		t.Helper()
		result := callMCPTool(t, fixture, "host_connect_scripts_set", map[string]any{
			"hostId": string(hostID), "scriptIds": fmt.Sprintf(`[%q]`, scriptID),
		})
		requireMCPWriteOK(t, "host_connect_scripts_set", result)
	}
	setQueue(hostC.ID)

	update(map[string]any{"targetsAllHosts": "true"})
	for _, hostID := range []model.HostID{hostA.ID, hostB.ID, hostC.ID} {
		if queue := mcpHostQueue(t, fixture, hostID); len(queue) != 0 {
			t.Fatalf("all-hosts queue for %s = %#v, want removed", hostID, queue)
		}
	}

	// All-hosts normalization clears the explicit list, so turning it off and
	// naming a Host makes that Host newly targeted.
	update(map[string]any{"targetsAllHosts": "false", "targets": targets(hostA.ID)})
	if queue := mcpHostQueue(t, fixture, hostA.ID); !reflect.DeepEqual(queue, []string{scriptID}) {
		t.Fatalf("host A queue after all-hosts off = %#v", queue)
	}

	// Leaving onConnect removes the script from every queue.
	setQueue(hostC.ID)
	update(map[string]any{"trigger": "manual"})
	if queue := mcpHostQueue(t, fixture, hostA.ID); len(queue) != 0 {
		t.Fatalf("host A queue after manual = %#v", queue)
	}
	if queue := mcpHostQueue(t, fixture, hostC.ID); len(queue) != 0 {
		t.Fatalf("host C queue after manual = %#v", queue)
	}

	// Becoming onConnect while changing targets reconciles the explicit diff.
	update(map[string]any{"trigger": "onConnect", "targets": targets(hostB.ID)})
	if queue := mcpHostQueue(t, fixture, hostB.ID); !reflect.DeepEqual(queue, []string{scriptID}) {
		t.Fatalf("host B queue after trigger flip = %#v", queue)
	}

	// A group-only change never touches an explicit queue: group matches are
	// dynamic. Keep a manual queue entry to prove it survives.
	setQueue(hostC.ID)
	update(map[string]any{"targetGroups": `["prod"]`})
	if queue := mcpHostQueue(t, fixture, hostB.ID); !reflect.DeepEqual(queue, []string{scriptID}) {
		t.Fatalf("explicit target queue after group change = %#v", queue)
	}
	if queue := mcpHostQueue(t, fixture, hostC.ID); !reflect.DeepEqual(queue, []string{scriptID}) {
		t.Fatalf("queue-only binding after group change = %#v", queue)
	}
	if queue := mcpHostQueue(t, fixture, hostG.ID); len(queue) != 0 {
		t.Fatalf("group host queue = %#v, want dynamic only", queue)
	}
	resolved := callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{
		"hostId": string(hostG.ID),
	})
	requireMCPWriteOK(t, "host_connect_scripts_list", resolved)
	if ids := mcpStringList(t, resolved["connectScriptIds"]); len(ids) != 0 {
		t.Fatalf("group host explicit queue = %#v", ids)
	}
	if items := resolved["resolvedScripts"].([]any); len(items) != 1 ||
		items[0].(map[string]any)["id"] != scriptID {
		t.Fatalf("dynamic group resolution = %#v", items)
	}

	// Dropping the group also leaves explicit queues untouched; resolution
	// simply stops matching it.
	update(map[string]any{"targetGroups": `[]`})
	if queue := mcpHostQueue(t, fixture, hostB.ID); !reflect.DeepEqual(queue, []string{scriptID}) {
		t.Fatalf("explicit target queue after group clear = %#v", queue)
	}
	resolved = callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{
		"hostId": string(hostG.ID),
	})
	requireMCPWriteOK(t, "host_connect_scripts_list", resolved)
	if items := resolved["resolvedScripts"].([]any); len(items) != 0 {
		t.Fatalf("group resolution after clear = %#v", items)
	}
}

func joinHostIDs(ids []model.HostID) string {
	quoted := make([]string, 0, len(ids))
	for _, id := range ids {
		quoted = append(quoted, fmt.Sprintf("%q", string(id)))
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

func TestMCPHostConnectScriptsSetValidatesAndWritesVerbatim(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	connectOne, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "one", "content": "nct.log(1)", "trigger": "onConnect",
	})
	connectTwo, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "two", "content": "nct.log(2)", "trigger": "onConnect",
	})
	manualID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "manual", "content": "nct.log(3)",
	})
	text := callMCPTool(t, fixture, "snippets_create", map[string]any{
		"label": "text", "content": "uptime",
	})
	requireMCPWriteOK(t, "snippets_create", text)
	snippetID := text["id"].(string)

	set := func(arguments map[string]any) map[string]any {
		t.Helper()
		arguments["hostId"] = string(fixture.host.ID)
		return callMCPTool(t, fixture, "host_connect_scripts_set", arguments)
	}

	written := set(map[string]any{
		"scriptIds": fmt.Sprintf(`[%q, %q, %q]`,
			connectOne, connectTwo, connectOne),
	})
	requireMCPWriteOK(t, "host_connect_scripts_set", written)
	if got := mcpStringList(t, written["connectScriptIds"]); !reflect.DeepEqual(
		got, []string{connectOne, connectTwo}) {
		t.Fatalf("connectScriptIds = %#v", got)
	}
	if queue := mcpHostQueue(t, fixture, fixture.host.ID); !reflect.DeepEqual(
		queue, []string{connectOne, connectTwo}) {
		t.Fatalf("stored queue = %#v", queue)
	}
	// Writing a queue never rewrites the scripts' own targets.
	for _, id := range []string{connectOne, connectTwo} {
		got := callMCPTool(t, fixture, "scripts_get", map[string]any{"scriptId": id})
		requireMCPWriteOK(t, "scripts_get", got)
		detail := got["script"].(map[string]any)
		if len(mcpStringList(t, detail["targets"])) != 0 || detail["targetsAllHosts"] != false {
			t.Fatalf("script %s targets changed: %#v", id, detail)
		}
	}

	// A queue-only script runs on a Host it does not target.
	unscoped, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "queue only", "content": "nct.log(4)", "trigger": "onConnect",
	})
	queued := set(map[string]any{"scriptIds": fmt.Sprintf(`[%q]`, unscoped)})
	requireMCPWriteOK(t, "host_connect_scripts_set", queued)
	if got := mcpStringList(t, queued["connectScriptIds"]); !reflect.DeepEqual(got, []string{unscoped}) {
		t.Fatalf("queue-only connectScriptIds = %#v", got)
	}

	cleared := set(map[string]any{"scriptIds": `[]`})
	requireMCPWriteOK(t, "host_connect_scripts_set", cleared)
	if queue := mcpHostQueue(t, fixture, fixture.host.ID); len(queue) != 0 {
		t.Fatalf("cleared queue = %#v", queue)
	}

	for _, tc := range []struct {
		name      string
		arguments map[string]any
		code      appmcp.ErrorCode
		message   string
	}{
		{
			name:      "missing scriptIds",
			arguments: map[string]any{},
			code:      appmcp.CodeInvalidArgument,
			message:   "scriptIds is required.",
		},
		{
			name:      "empty scriptIds",
			arguments: map[string]any{"scriptIds": "  "},
			code:      appmcp.CodeInvalidArgument,
			message:   "scriptIds is required.",
		},
		{
			name:      "malformed scriptIds",
			arguments: map[string]any{"scriptIds": "nope"},
			code:      appmcp.CodeInvalidArgument,
			message:   "scriptIds must be a JSON array of strings.",
		},
		{
			name:      "unknown script",
			arguments: map[string]any{"scriptIds": `["missing"]`},
			code:      appmcp.CodeNotFound,
			message:   `Script "missing" was not found.`,
		},
		{
			name:      "manual script",
			arguments: map[string]any{"scriptIds": fmt.Sprintf(`[%q]`, manualID)},
			code:      appmcp.CodeInvalidArgument,
			message:   `Script "` + manualID + `" is not an onConnect automation script.`,
		},
		{
			name:      "text snippet",
			arguments: map[string]any{"scriptIds": fmt.Sprintf(`[%q]`, snippetID)},
			code:      appmcp.CodeInvalidArgument,
			message:   `Script "` + snippetID + `" is not an onConnect automation script.`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := set(tc.arguments)
			requireMCPWriteCode(t, "host_connect_scripts_set", result, tc.code)
			if got, _ := result["error"].(string); got != tc.message {
				t.Fatalf("error = %q, want %q", got, tc.message)
			}
		})
	}

	unknownHost := callMCPTool(t, fixture, "host_connect_scripts_set", map[string]any{
		"hostId": "missing", "scriptIds": fmt.Sprintf(`[%q]`, connectOne),
	})
	requireMCPWriteCode(t, "host_connect_scripts_set", unknownHost, appmcp.CodeNotFound)
	if got, _ := unknownHost["error"].(string); got != `Host "missing" was not found.` {
		t.Fatalf("unknown host error = %q", got)
	}
	missingHost := callMCPTool(t, fixture, "host_connect_scripts_set", map[string]any{
		"scriptIds": `[]`,
	})
	requireMCPWriteCode(t, "host_connect_scripts_set", missingHost, appmcp.CodeInvalidArgument)
	if got, _ := missingHost["error"].(string); got != "hostId is required." {
		t.Fatalf("missing host error = %q", got)
	}
}

func TestMCPHostConnectScriptsListResolvesAndDedupes(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	group := createMCPGroup(t, fixture, "prod")
	host := createMCPHost(t, fixture, "resolve")
	assignMCPHostGroup(t, fixture, host.ID, group.ID)

	globalOne, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "global one", "content": "nct.log(1)", "trigger": "onConnect",
		"targetsAllHosts": "true",
	})
	globalTwo, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "global two", "content": "nct.log(2)", "trigger": "onConnect",
		"targetsAllHosts": "true",
	})
	groupScript, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "group", "content": "nct.log(3)", "trigger": "onConnect",
		"targetGroups": `["prod"]`,
	})
	queueOnly, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "queue only", "content": "nct.log(4)", "trigger": "onConnect",
	})
	manualID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "manual", "content": "nct.log(5)",
	})

	// Write the queue directly to include stale, duplicate, and non-onConnect
	// ids that the tool must prune on read.
	stored, err := fixture.vault.Get(fixture.ctx, host.ID)
	if err != nil {
		t.Fatalf("get the Host: %v", err)
	}
	stored.ConnectScriptIDs = []string{
		globalTwo, "missing", manualID, queueOnly, globalTwo,
	}
	if err := fixture.database.Save(fixture.ctx, stored); err != nil {
		t.Fatalf("store the Host queue: %v", err)
	}

	result := callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{
		"hostId": string(host.ID),
	})
	requireMCPWriteOK(t, "host_connect_scripts_list", result)
	if got := mcpStringList(t, result["connectScriptIds"]); !reflect.DeepEqual(
		got, []string{globalTwo, queueOnly}) {
		t.Fatalf("connectScriptIds = %#v", got)
	}
	resolved := result["resolvedScripts"].([]any)
	gotIDs := make([]string, 0, len(resolved))
	for _, item := range resolved {
		record := item.(map[string]any)
		if _, leaked := record["command"]; leaked {
			t.Fatalf("resolved script leaked source: %#v", record)
		}
		gotIDs = append(gotIDs, record["id"].(string))
	}
	want := []string{globalOne, globalTwo, groupScript, queueOnly}
	if !reflect.DeepEqual(gotIDs, want) {
		t.Fatalf("resolved order = %#v, want %#v", gotIDs, want)
	}

	missingID := callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{})
	requireMCPWriteCode(t, "host_connect_scripts_list", missingID, appmcp.CodeInvalidArgument)
	if got, _ := missingID["error"].(string); got != "hostId is required." {
		t.Fatalf("missing host error = %q", got)
	}
	unknown := callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{
		"hostId": "missing",
	})
	requireMCPWriteCode(t, "host_connect_scripts_list", unknown, appmcp.CodeNotFound)
	if got, _ := unknown["error"].(string); got != `Host "missing" was not found.` {
		t.Fatalf("unknown host error = %q", got)
	}
}

func TestMCPHostGroupChangesKeepScriptTargetsAndQueues(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	group := createMCPGroup(t, fixture, "prod")
	host := createMCPHost(t, fixture, "grouped")
	assignMCPHostGroup(t, fixture, host.ID, group.ID)

	scriptID, _ := createMCPScriptRecord(t, fixture, map[string]any{
		"label": "group connect", "content": "nct.log('g')", "trigger": "onConnect",
	})
	scoped := callMCPTool(t, fixture, "scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targetGroups": `["prod"]`,
	})
	requireMCPWriteOK(t, "scripts_targets_set", scoped)

	// A group-only target edit never copies the script into a Host queue; the
	// group match is resolved dynamically at connect time instead.
	if queue := mcpHostQueue(t, fixture, host.ID); len(queue) != 0 {
		t.Fatalf("queue after group scope = %#v, want dynamic only", queue)
	}
	resolvedAfterScope := callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{
		"hostId": string(host.ID),
	})
	requireMCPWriteOK(t, "host_connect_scripts_list", resolvedAfterScope)
	if ids := mcpStringList(t, resolvedAfterScope["connectScriptIds"]); len(ids) != 0 {
		t.Fatalf("explicit queue after group scope = %#v", ids)
	}
	if items := resolvedAfterScope["resolvedScripts"].([]any); len(items) != 1 ||
		items[0].(map[string]any)["id"] != scriptID {
		t.Fatalf("dynamic group resolution = %#v", items)
	}
	// An explicit queue binding is independent of the group and must survive
	// every group mutation below.
	queued := callMCPTool(t, fixture, "host_connect_scripts_set", map[string]any{
		"hostId": string(host.ID), "scriptIds": fmt.Sprintf(`[%q]`, scriptID),
	})
	requireMCPWriteOK(t, "host_connect_scripts_set", queued)

	assertScriptGroups := func(want []string) {
		t.Helper()
		result := callMCPTool(t, fixture, "scripts_get", map[string]any{"scriptId": scriptID})
		requireMCPWriteOK(t, "scripts_get", result)
		detail := result["script"].(map[string]any)
		got := mcpStringList(t, detail["targetGroups"])
		if len(got) != len(want) {
			t.Fatalf("targetGroups = %#v, want %#v", got, want)
		}
		for index := range want {
			if got[index] != want[index] {
				t.Fatalf("targetGroups = %#v, want %#v", got, want)
			}
		}
	}
	assertQueue := func() {
		t.Helper()
		if got := mcpHostQueue(t, fixture, host.ID); !reflect.DeepEqual(got, []string{scriptID}) {
			t.Fatalf("queue = %#v, want the script id preserved", got)
		}
	}

	// Rename.
	renamed, err := fixture.vault.UpdateGroup(fixture.ctx, group.ID,
		domainvault.GroupDraft{Path: "production"})
	if err != nil {
		t.Fatalf("rename group: %v", err)
	}
	assertScriptGroups([]string{"production"})
	assertQueue()

	// Move under another group.
	moved, err := fixture.vault.UpdateGroup(fixture.ctx, renamed.ID,
		domainvault.GroupDraft{Path: "staging/production"})
	if err != nil {
		t.Fatalf("move group: %v", err)
	}
	assertScriptGroups([]string{"staging/production"})
	assertQueue()

	// The resolved sequence follows the renamed group for its Host.
	resolved := callMCPTool(t, fixture, "host_connect_scripts_list", map[string]any{
		"hostId": string(host.ID),
	})
	requireMCPWriteOK(t, "host_connect_scripts_list", resolved)
	if items := resolved["resolvedScripts"].([]any); len(items) != 1 ||
		items[0].(map[string]any)["id"] != scriptID {
		t.Fatalf("resolved after rename = %#v", items)
	}

	// Delete clears the target group reference and keeps the Host queue.
	if err := fixture.vault.DeleteGroup(fixture.ctx, moved.ID); err != nil {
		t.Fatalf("delete group: %v", err)
	}
	assertScriptGroups(nil)
	assertQueue()
}
