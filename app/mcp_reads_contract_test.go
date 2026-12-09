package app

// Contract tests for the eight read tools that had no direct test: they run
// through the real External MCP policy handler over a real SQLite Vault, so
// each result shape and every empty/missing path is the production contract,
// not the read bridge called in isolation.

import (
	"sort"
	"strings"
	"testing"

	appvault "github.com/mslxl/natcatty/application/vault"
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
		Path: "prod/db", Username: "deploy", Port: 2222,
		Protocol: domainvault.ProtocolSSH, AuthMethod: domainvault.HostAuthKey,
		IdentityID: "identity-1", KeyID: "key-1", UseSSHAgent: true,
		RequiresMFA: true, LegacyAlgorithms: true, SkipEcdsaHostKey: true,
		ProxyProfileID: "proxy-1", NetworkProfileID: "network-1",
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
	requireMCPResultKeys(t, "group", leaf, "path", "defaults")
	defaults := leaf["defaults"].(map[string]any)
	requireMCPResultKeys(t, "group defaults", defaults,
		"path", "username", "port", "protocol", "authMethod", "identityId",
		"keyId", "useSshAgent", "requiresMfa", "legacyAlgorithms",
		"skipEcdsaHostKey", "proxyProfileId", "networkProfileId")
	if defaults["path"] != "prod/db" || defaults["username"] != "deploy" ||
		defaults["port"] != 2222 ||
		defaults["protocol"] != string(domainvault.ProtocolSSH) ||
		defaults["authMethod"] != string(domainvault.HostAuthKey) ||
		defaults["identityId"] != "identity-1" || defaults["keyId"] != "key-1" ||
		defaults["useSshAgent"] != true || defaults["requiresMfa"] != true ||
		defaults["legacyAlgorithms"] != true || defaults["skipEcdsaHostKey"] != true ||
		defaults["proxyProfileId"] != "proxy-1" ||
		defaults["networkProfileId"] != "network-1" {
		t.Fatalf("leaf group defaults = %#v", defaults)
	}
	ancestor := mcpRecordWith(t, "groups", groups, "path", "prod")
	requireMCPResultKeys(t, "group", ancestor, "path", "defaults")
	ancestorDefaults := ancestor["defaults"].(map[string]any)
	if ancestorDefaults["username"] != "" || ancestorDefaults["port"] != 0 ||
		ancestorDefaults["protocol"] != "" || ancestorDefaults["identityId"] != "" ||
		ancestorDefaults["proxyProfileId"] != "" {
		t.Fatalf("ancestor group defaults = %#v", ancestorDefaults)
	}
}

func TestMCPReadContractVaultNotesList(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	empty := callMCPTool(t, fixture, "vault_notes_list", nil)
	requireMCPWriteOK(t, "vault_notes_list", empty)
	requireMCPResultKeys(t, "vault_notes_list", empty, "ok", "notes")
	if notes := empty["notes"].([]any); len(notes) != 0 {
		t.Fatalf("notes = %#v, want empty", notes)
	}

	note, err := fixture.vault.CreateNote(fixture.ctx, domainvault.NoteDraft{
		Title: " Runbook ", Content: "a\U0001F600b", Group: "ops",
	})
	if err != nil {
		t.Fatalf("create the Note: %v", err)
	}

	result := callMCPTool(t, fixture, "vault_notes_list", nil)
	requireMCPWriteOK(t, "vault_notes_list", result)
	requireMCPResultKeys(t, "vault_notes_list", result, "ok", "notes")
	notes := result["notes"].([]any)
	if len(notes) != 1 {
		t.Fatalf("notes = %d, want 1", len(notes))
	}
	summary := notes[0].(map[string]any)
	requireMCPResultKeys(t, "note summary", summary,
		"id", "title", "group", "tags", "linkedHostIds", "updatedAt", "contentLength")
	if summary["id"] != note.ID || summary["title"] != "Runbook" || summary["group"] != "ops" {
		t.Fatalf("note summary = %#v", summary)
	}
	if tags := summary["tags"].([]any); len(tags) != 0 {
		t.Fatalf("note tags = %#v, want empty", tags)
	}
	if linked := summary["linkedHostIds"].([]any); len(linked) != 0 {
		t.Fatalf("note linkedHostIds = %#v, want empty", linked)
	}
	if summary["updatedAt"] != appvault.FormatVaultTime(note.UpdatedAt) {
		t.Fatalf("note updatedAt = %v, want %q", summary["updatedAt"],
			appvault.FormatVaultTime(note.UpdatedAt))
	}
	// The emoji is two UTF-16 code units, so contentLength is 4, not 3.
	if summary["contentLength"] != 4 {
		t.Fatalf("note contentLength = %v, want 4", summary["contentLength"])
	}
}

func TestMCPReadContractVaultNotesGetExcerptQueryAndOffset(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	note, err := fixture.vault.CreateNote(fixture.ctx, domainvault.NoteDraft{
		Title: "Alphabet", Content: "abcdefghijklmnopqrstuvwxyz",
	})
	if err != nil {
		t.Fatalf("create the Note: %v", err)
	}
	updatedAt := appvault.FormatVaultTime(note.UpdatedAt)

	missing := callMCPTool(t, fixture, "vault_notes_get", map[string]any{"noteId": "missing-note"})
	requireMCPReadError(t, "vault_notes_get", missing, `Vault note "missing-note" was not found.`)

	full := callMCPTool(t, fixture, "vault_notes_get", map[string]any{"noteId": note.ID})
	requireMCPWriteOK(t, "vault_notes_get", full)
	requireMCPResultKeys(t, "vault_notes_get", full,
		"ok", "note", "offset", "endOffset", "totalChars", "nextOffset", "hasMore")
	noteBody := full["note"].(map[string]any)
	requireMCPResultKeys(t, "note", noteBody,
		"id", "title", "content", "createdAt", "updatedAt")
	if noteBody["id"] != note.ID || noteBody["title"] != note.Title ||
		noteBody["content"] != note.Content ||
		noteBody["createdAt"] != appvault.FormatVaultTime(note.CreatedAt) ||
		noteBody["updatedAt"] != updatedAt {
		t.Fatalf("full note = %#v", noteBody)
	}
	if full["offset"] != 0 || full["endOffset"] != 26 || full["totalChars"] != 26 ||
		full["nextOffset"] != nil || full["hasMore"] != false {
		t.Fatalf("full read bounds = %#v", full)
	}
	if _, present := full["matchOffset"]; present {
		t.Fatalf("a read without query returned matchOffset: %#v", full)
	}

	first := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "maxChars": 5,
	})
	requireMCPWriteOK(t, "vault_notes_get", first)
	if first["note"].(map[string]any)["content"] != "abcde" ||
		first["offset"] != 0 || first["endOffset"] != 5 ||
		first["nextOffset"] != 5 || first["hasMore"] != true {
		t.Fatalf("first excerpt = %#v", first)
	}
	second := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "offset": 5, "maxChars": 5, "expectedUpdatedAt": updatedAt,
	})
	requireMCPWriteOK(t, "vault_notes_get", second)
	if second["note"].(map[string]any)["content"] != "fghij" ||
		second["offset"] != 5 || second["endOffset"] != 10 ||
		second["nextOffset"] != 10 || second["hasMore"] != true {
		t.Fatalf("second excerpt = %#v", second)
	}
	tail := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "offset": 25, "maxChars": 5,
	})
	requireMCPWriteOK(t, "vault_notes_get", tail)
	if tail["note"].(map[string]any)["content"] != "z" ||
		tail["offset"] != 25 || tail["endOffset"] != 26 ||
		tail["nextOffset"] != nil || tail["hasMore"] != false {
		t.Fatalf("tail excerpt = %#v", tail)
	}

	match := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "query": "mno",
	})
	requireMCPWriteOK(t, "vault_notes_get", match)
	requireMCPResultKeys(t, "vault_notes_get", match,
		"ok", "note", "offset", "endOffset", "totalChars", "nextOffset", "hasMore", "matchOffset")
	if match["matchOffset"] != 12 || match["note"].(map[string]any)["content"] != "mnopqrstuvwxyz" ||
		match["offset"] != 12 || match["endOffset"] != 26 ||
		match["nextOffset"] != 13 || match["hasMore"] != true {
		t.Fatalf("query match = %#v", match)
	}
	noMatchAfter := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "offset": 13, "query": "mno",
	})
	requireMCPWriteOK(t, "vault_notes_get", noMatchAfter)
	if noMatchAfter["matchOffset"] != nil ||
		noMatchAfter["note"].(map[string]any)["content"] != "" ||
		noMatchAfter["offset"] != 26 || noMatchAfter["nextOffset"] != nil ||
		noMatchAfter["hasMore"] != false {
		t.Fatalf("no further match = %#v", noMatchAfter)
	}

	stale := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "expectedUpdatedAt": "2000-01-01T00:00:00.000Z",
	})
	requireMCPReadError(t, "vault_notes_get", stale,
		"The note changed. Restart reading from offset 0 without expectedUpdatedAt.")
	badOffset := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "offset": 100,
	})
	requireMCPReadError(t, "vault_notes_get", badOffset,
		"offset must be an integer within the note content.")
	badMax := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "maxChars": 1,
	})
	requireMCPReadError(t, "vault_notes_get", badMax,
		"maxChars must be an integer of at least 2 (capped at 6000).")
	badQuery := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": note.ID, "query": strings.Repeat("q", appvault.MaxNoteQueryChars+1),
	})
	requireMCPReadError(t, "vault_notes_get", badQuery,
		"query must be a nonempty literal string of at most 200 characters.")

	unicodeNote, err := fixture.vault.CreateNote(fixture.ctx, domainvault.NoteDraft{
		Title: "Emoji", Content: "a\U0001F600b",
	})
	if err != nil {
		t.Fatalf("create the Unicode Note: %v", err)
	}
	split := callMCPTool(t, fixture, "vault_notes_get", map[string]any{
		"noteId": unicodeNote.ID, "offset": 2,
	})
	requireMCPReadError(t, "vault_notes_get", split,
		"offset splits a Unicode character. Use the returned nextOffset.")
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
