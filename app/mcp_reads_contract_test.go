package app

// Contract tests for the eight read tools that had no direct test: they run
// through the real External MCP policy handler over a real SQLite Vault, so
// each result shape and every empty/missing path is the production contract,
// not the read bridge called in isolation.

import (
	"sort"
	"strings"
	"testing"

	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
)

// requireMCPResultKeys pins the exact key set of one tool result or nested
// record. An extra key is a contract break, not incidental metadata.
func requireMCPResultKeys(t *testing.T, label string, record map[string]any, want ...string) {
	t.Helper()
	got := make([]string, 0, len(record))
	for key := range record {
		got = append(got, key)
	}
	sort.Strings(got)
	expected := append([]string(nil), want...)
	sort.Strings(expected)
	if strings.Join(got, ",") != strings.Join(expected, ",") {
		t.Fatalf("%s keys = %v, want %v", label, got, expected)
	}
}

// mcpRecordWith finds one record in a list result by a string field.
func mcpRecordWith(t *testing.T, label string, records []any, key, value string) map[string]any {
	t.Helper()
	for _, raw := range records {
		record, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("%s record = %#v", label, raw)
		}
		if record[key] == value {
			return record
		}
	}
	t.Fatalf("%s has no record with %s %q: %#v", label, key, value, records)
	return nil
}

// requireMCPReadError pins the original's application-level failure shape:
// {ok:false, error} and no typed write code.
func requireMCPReadError(t *testing.T, toolName string, result map[string]any, message string) {
	t.Helper()
	if result["ok"] != false {
		t.Fatalf("%s unexpectedly succeeded: %#v", toolName, result)
	}
	if result["error"] != message {
		t.Fatalf("%s error = %q, want %q", toolName, result["error"], message)
	}
	requireMCPResultKeys(t, toolName, result, "ok", "error")
}

func TestMCPReadContractHostNotesGet(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	hostID := string(fixture.host.ID)

	missing := callMCPTool(t, fixture, "host_notes_get", map[string]any{"hostId": "missing-host"})
	requireMCPReadError(t, "host_notes_get", missing, `Host "missing-host" was not found.`)

	empty := callMCPTool(t, fixture, "host_notes_get", map[string]any{"hostId": hostID})
	requireMCPWriteOK(t, "host_notes_get", empty)
	requireMCPResultKeys(t, "host_notes_get", empty, "ok", "hostId", "notes")
	if empty["hostId"] != hostID || empty["notes"] != "" {
		t.Fatalf("empty notes = %#v", empty)
	}

	draft := hostDraftFromHost(fixture.host)
	draft.Notes = "runbook\nrestart the web tier"
	if _, err := fixture.vault.Update(fixture.ctx, fixture.host.ID, draft); err != nil {
		t.Fatalf("set the Host notes: %v", err)
	}
	got := callMCPTool(t, fixture, "host_notes_get", map[string]any{"hostId": hostID})
	requireMCPWriteOK(t, "host_notes_get", got)
	requireMCPResultKeys(t, "host_notes_get", got, "ok", "hostId", "notes")
	if got["hostId"] != hostID || got["notes"] != draft.Notes {
		t.Fatalf("host notes = %#v, want %q", got, draft.Notes)
	}
}

func TestMCPReadContractVaultIdentitiesList(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	empty := callMCPTool(t, fixture, "vault_identities_list", nil)
	requireMCPWriteOK(t, "vault_identities_list", empty)
	requireMCPResultKeys(t, "vault_identities_list", empty, "ok", "identities")
	if identities := empty["identities"].([]any); len(identities) != 0 {
		t.Fatalf("identities = %#v, want empty", identities)
	}

	passwordIdentity, err := fixture.vault.CreateIdentity(fixture.ctx, domainvault.IdentityDraft{
		Label: "deploy", Username: "deploy", AuthMethod: domainvault.IdentityAuthPassword,
	})
	if err != nil {
		t.Fatalf("create the password Identity: %v", err)
	}
	keyIdentity, err := fixture.vault.CreateIdentity(fixture.ctx, domainvault.IdentityDraft{
		Label: "ops", Username: "opsuser", AuthMethod: domainvault.IdentityAuthKey,
		KeyID: "key-1",
	})
	if err != nil {
		t.Fatalf("create the key Identity: %v", err)
	}

	result := callMCPTool(t, fixture, "vault_identities_list", nil)
	requireMCPWriteOK(t, "vault_identities_list", result)
	requireMCPResultKeys(t, "vault_identities_list", result, "ok", "identities")
	identities := result["identities"].([]any)
	if len(identities) != 2 {
		t.Fatalf("identities = %d, want 2", len(identities))
	}

	passwordRecord := mcpRecordWith(t, "identities", identities, "id", string(passwordIdentity.ID))
	requireMCPResultKeys(t, "identity", passwordRecord,
		"id", "label", "username", "authMethod", "keyId")
	if passwordRecord["label"] != "deploy" || passwordRecord["username"] != "deploy" ||
		passwordRecord["authMethod"] != string(domainvault.IdentityAuthPassword) ||
		passwordRecord["keyId"] != "" {
		t.Fatalf("password identity = %#v", passwordRecord)
	}
	keyRecord := mcpRecordWith(t, "identities", identities, "id", string(keyIdentity.ID))
	requireMCPResultKeys(t, "identity", keyRecord,
		"id", "label", "username", "authMethod", "keyId")
	if keyRecord["label"] != "ops" || keyRecord["username"] != "opsuser" ||
		keyRecord["authMethod"] != string(domainvault.IdentityAuthKey) ||
		keyRecord["keyId"] != "key-1" {
		t.Fatalf("key identity = %#v", keyRecord)
	}
}

func TestMCPReadContractVaultProxyProfilesList(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	empty := callMCPTool(t, fixture, "vault_proxy_profiles_list", nil)
	requireMCPWriteOK(t, "vault_proxy_profiles_list", empty)
	requireMCPResultKeys(t, "vault_proxy_profiles_list", empty, "ok", "proxyProfiles")
	if profiles := empty["proxyProfiles"].([]any); len(profiles) != 0 {
		t.Fatalf("proxyProfiles = %#v, want empty", profiles)
	}

	httpProfile, err := fixture.vault.CreateProxyProfile(fixture.ctx, domainvault.ProxyProfileDraft{
		Label: "corp",
		Config: domainvault.ProxyConfig{
			Type: domainvault.ProxyHTTP, Host: "proxy.example", Port: 3128,
		},
	})
	if err != nil {
		t.Fatalf("create the HTTP proxy profile: %v", err)
	}
	commandProfile, err := fixture.vault.CreateProxyProfile(fixture.ctx, domainvault.ProxyProfileDraft{
		Label:  "jump",
		Config: domainvault.ProxyConfig{Type: domainvault.ProxyCommand, Command: "nc %h %p"},
	})
	if err != nil {
		t.Fatalf("create the command proxy profile: %v", err)
	}

	result := callMCPTool(t, fixture, "vault_proxy_profiles_list", nil)
	requireMCPWriteOK(t, "vault_proxy_profiles_list", result)
	requireMCPResultKeys(t, "vault_proxy_profiles_list", result, "ok", "proxyProfiles")
	profiles := result["proxyProfiles"].([]any)
	if len(profiles) != 2 {
		t.Fatalf("proxyProfiles = %d, want 2", len(profiles))
	}

	httpRecord := mcpRecordWith(t, "proxyProfiles", profiles, "id", httpProfile.ID)
	requireMCPResultKeys(t, "proxy profile", httpRecord, "id", "label", "type", "host", "port")
	if httpRecord["label"] != "corp" ||
		httpRecord["type"] != string(domainvault.ProxyHTTP) ||
		httpRecord["host"] != "proxy.example" || httpRecord["port"] != 3128 {
		t.Fatalf("HTTP profile = %#v", httpRecord)
	}
	commandRecord := mcpRecordWith(t, "proxyProfiles", profiles, "id", commandProfile.ID)
	requireMCPResultKeys(t, "proxy profile", commandRecord, "id", "label", "type", "host", "port")
	if commandRecord["label"] != "jump" ||
		commandRecord["type"] != string(domainvault.ProxyCommand) ||
		commandRecord["host"] != "" || commandRecord["port"] != 0 {
		t.Fatalf("command profile = %#v", commandRecord)
	}
}

func TestMCPReadContractVaultGroupsList(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	empty := callMCPTool(t, fixture, "vault_groups_list", nil)
	requireMCPWriteOK(t, "vault_groups_list", empty)
	requireMCPResultKeys(t, "vault_groups_list", empty, "ok", "groups")
	if groups := empty["groups"].([]any); len(groups) != 0 {
		t.Fatalf("groups = %#v, want empty", groups)
	}

	created, err := fixture.vault.CreateGroup(fixture.ctx, domainvault.GroupDraft{
		Path: "prod/db", Notes: " database hosts ",
	})
	if err != nil {
		t.Fatalf("create the Host Group: %v", err)
	}

	result := callMCPTool(t, fixture, "vault_groups_list", nil)
	requireMCPWriteOK(t, "vault_groups_list", result)
	requireMCPResultKeys(t, "vault_groups_list", result, "ok", "groups")
	groups := result["groups"].([]any)
	// CreateGroup materializes the missing ancestor as well.
	if len(groups) != 2 {
		t.Fatalf("groups = %#v, want the ancestor and the leaf", groups)
	}
	leaf := mcpRecordWith(t, "groups", groups, "path", created.Path)
	requireMCPResultKeys(t, "group", leaf, "path", "notes")
	if leaf["path"] != "prod/db" || leaf["notes"] != "database hosts" {
		t.Fatalf("leaf group = %#v", leaf)
	}
	ancestor := mcpRecordWith(t, "groups", groups, "path", "prod")
	requireMCPResultKeys(t, "group", ancestor, "path", "notes")
	if ancestor["notes"] != "" {
		t.Fatalf("ancestor group = %#v", ancestor)
	}

}

// createContractSnippet is setup for the snippet contract tests; the write
// tools already have their own coverage.
func createContractSnippet(t *testing.T, fixture *mcpWriteFixture,
	draft domainvault.SnippetDraft) domainvault.Snippet {
	t.Helper()
	snippet, err := fixture.vault.CreateSnippet(fixture.ctx, draft)
	if err != nil {
		t.Fatalf("create the Snippet %q: %v", draft.Label, err)
	}
	return snippet
}

func TestMCPReadContractSnippetsList(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	empty := callMCPTool(t, fixture, "snippets_list", nil)
	requireMCPWriteOK(t, "snippets_list", empty)
	requireMCPResultKeys(t, "snippets_list", empty, "ok", "snippets")
	if snippets := empty["snippets"].([]any); len(snippets) != 0 {
		t.Fatalf("snippets = %#v, want empty", snippets)
	}

	full := createContractSnippet(t, fixture, domainvault.SnippetDraft{
		Label: "Restart web", Command: "systemctl restart nginx", Package: "ops/web",
		Tags: []string{"deploy", "web"}, Targets: []model.HostID{"host-1"},
		TargetGroups: []string{"prod"}, NoAutoRun: true,
		MultiLineRunMode: domainvault.SnippetRunLineDelay,
	})
	minimal := createContractSnippet(t, fixture, domainvault.SnippetDraft{
		Label: "Uptime", Command: "uptime",
	})

	result := callMCPTool(t, fixture, "snippets_list", nil)
	requireMCPWriteOK(t, "snippets_list", result)
	requireMCPResultKeys(t, "snippets_list", result, "ok", "snippets")
	snippets := result["snippets"].([]any)
	if len(snippets) != 2 {
		t.Fatalf("snippets = %d, want 2", len(snippets))
	}

	fullRecord := mcpRecordWith(t, "snippets", snippets, "id", full.ID)
	requireMCPResultKeys(t, "snippet", fullRecord,
		"id", "label", "kind", "tags", "targets", "targetsAllHosts",
		"package", "noAutoRun", "multiLineRunMode", "targetGroups")
	if fullRecord["label"] != "Restart web" || fullRecord["kind"] != "snippet" ||
		fullRecord["package"] != "ops/web" || fullRecord["noAutoRun"] != true ||
		fullRecord["multiLineRunMode"] != string(domainvault.SnippetRunLineDelay) ||
		fullRecord["targetsAllHosts"] != false {
		t.Fatalf("snippet = %#v", fullRecord)
	}
	if got := fullRecord["tags"].([]any); len(got) != 2 || got[0] != "deploy" || got[1] != "web" {
		t.Fatalf("snippet tags = %#v", got)
	}
	if got := fullRecord["targets"].([]any); len(got) != 1 || got[0] != "host-1" {
		t.Fatalf("snippet targets = %#v", got)
	}
	if got := fullRecord["targetGroups"].([]any); len(got) != 1 || got[0] != "prod" {
		t.Fatalf("snippet targetGroups = %#v", got)
	}
	if _, present := fullRecord["command"]; present {
		t.Fatalf("the list leaked a snippet command: %#v", fullRecord)
	}

	minimalRecord := mcpRecordWith(t, "snippets", snippets, "id", minimal.ID)
	requireMCPResultKeys(t, "snippet", minimalRecord,
		"id", "label", "kind", "tags", "targets", "targetsAllHosts",
		"package", "noAutoRun", "multiLineRunMode")
	if minimalRecord["label"] != "Uptime" || minimalRecord["kind"] != "snippet" ||
		minimalRecord["package"] != "" || minimalRecord["noAutoRun"] != false ||
		minimalRecord["multiLineRunMode"] != string(domainvault.SnippetRunPaste) ||
		minimalRecord["targetsAllHosts"] != false {
		t.Fatalf("minimal snippet = %#v", minimalRecord)
	}
	if got := minimalRecord["tags"].([]any); len(got) != 0 {
		t.Fatalf("minimal snippet tags = %#v, want empty", got)
	}
	if got := minimalRecord["targets"].([]any); len(got) != 0 {
		t.Fatalf("minimal snippet targets = %#v, want empty", got)
	}
	if _, present := minimalRecord["targetGroups"]; present {
		t.Fatalf("an unset TargetGroups appeared: %#v", minimalRecord)
	}
}

func TestMCPReadContractSnippetsGet(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	snippet := createContractSnippet(t, fixture, domainvault.SnippetDraft{
		Label: "Restart web", Command: "systemctl restart nginx", Package: "ops/web",
		Tags: []string{"deploy", "web"}, Targets: []model.HostID{"host-1"},
		TargetGroups: []string{"prod"}, NoAutoRun: true,
		MultiLineRunMode: domainvault.SnippetRunLineDelay,
	})
	minimal := createContractSnippet(t, fixture, domainvault.SnippetDraft{
		Label: "Uptime", Command: "uptime",
	})

	missing := callMCPTool(t, fixture, "snippets_get", map[string]any{"snippetId": "missing-snippet"})
	requireMCPReadError(t, "snippets_get", missing, `Snippet "missing-snippet" was not found.`)

	result := callMCPTool(t, fixture, "snippets_get", map[string]any{"snippetId": snippet.ID})
	requireMCPWriteOK(t, "snippets_get", result)
	requireMCPResultKeys(t, "snippets_get", result, "ok", "snippet")
	record := result["snippet"].(map[string]any)
	requireMCPResultKeys(t, "snippet", record,
		"id", "label", "kind", "tags", "targets", "targetsAllHosts",
		"package", "noAutoRun", "multiLineRunMode", "targetGroups", "command")
	if record["id"] != snippet.ID || record["label"] != "Restart web" ||
		record["kind"] != "snippet" || record["command"] != "systemctl restart nginx" ||
		record["package"] != "ops/web" || record["noAutoRun"] != true ||
		record["multiLineRunMode"] != string(domainvault.SnippetRunLineDelay) {
		t.Fatalf("snippet get = %#v", record)
	}

	minimalResult := callMCPTool(t, fixture, "snippets_get", map[string]any{
		"snippetId": minimal.ID,
	})
	requireMCPWriteOK(t, "snippets_get", minimalResult)
	minimalRecord := minimalResult["snippet"].(map[string]any)
	requireMCPResultKeys(t, "snippet", minimalRecord,
		"id", "label", "kind", "tags", "targets", "targetsAllHosts",
		"package", "noAutoRun", "multiLineRunMode", "command")
	if minimalRecord["id"] != minimal.ID || minimalRecord["label"] != "Uptime" ||
		minimalRecord["command"] != "uptime" ||
		minimalRecord["multiLineRunMode"] != string(domainvault.SnippetRunPaste) {
		t.Fatalf("minimal snippet get = %#v", minimalRecord)
	}
	if _, present := minimalRecord["targetGroups"]; present {
		t.Fatalf("an unset TargetGroups appeared: %#v", minimalRecord)
	}
}
