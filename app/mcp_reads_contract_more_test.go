package app

// Ticket 19 closes the last four catalog read tools that had no direct
// contract test. sftp_stat and sftp_home run over the fake remote filesystem;
// the two port-forward lists run over the real forwarding manager. Each
// asserts its success shape; the two SFTP reads also assert the missing
// required argument.

import "testing"

func TestMCPReadContractSFTPStatHomeAndPortForwardLists(t *testing.T) {
	fixture := newMCPWriteFixture(t)
	sshSessionID := string(fixture.sshSession)

	fixture.remote.files["/remote/stat-me.txt"] = []byte("stat contents")

	stat := callMCPTool(t, fixture, "sftp_stat", map[string]any{
		"sessionId": sshSessionID, "path": "/remote/stat-me.txt",
	})
	requireMCPWriteOK(t, "sftp_stat", stat)
	requireMCPResultKeys(t, "sftp_stat", stat, "ok", "stat")
	statRecord := stat["stat"].(map[string]any)
	requireMCPResultKeys(t, "sftp stat", statRecord,
		"name", "type", "size", "sizeKnown", "lastModified", "permissions")
	if statRecord["name"] != "stat-me.txt" || statRecord["type"] != "file" ||
		statRecord["size"] != int64(len("stat contents")) ||
		statRecord["permissions"] != "644" {
		t.Fatalf("sftp_stat = %#v", statRecord)
	}
	requireMCPReadError(t, "sftp_stat",
		callMCPTool(t, fixture, "sftp_stat", map[string]any{"sessionId": sshSessionID}),
		"path is required")

	home := callMCPTool(t, fixture, "sftp_home", map[string]any{"sessionId": sshSessionID})
	requireMCPWriteOK(t, "sftp_home", home)
	requireMCPResultKeys(t, "sftp_home", home, "ok", "homeDir")
	if home["homeDir"] != "/" {
		t.Fatalf("sftp_home = %#v", home)
	}
	requireMCPReadError(t, "sftp_home",
		callMCPTool(t, fixture, "sftp_home", nil),
		"sessionId is required.")

	rules := callMCPTool(t, fixture, "portforward_rules_list", nil)
	requireMCPWriteOK(t, "portforward_rules_list", rules)
	requireMCPResultKeys(t, "portforward_rules_list", rules, "ok", "rules")
	if entries, _ := rules["rules"].([]any); len(entries) != 0 {
		t.Fatalf("fresh port-forward rules = %#v", entries)
	}

	created := callMCPTool(t, fixture, "portforward_rules_create", map[string]any{
		"label": "contract rule", "type": "local", "localPort": float64(28092),
		"bindAddress": "127.0.0.1", "remoteHost": "db.internal",
		"remotePort": float64(5432), "hostId": string(fixture.host.ID),
	})
	requireMCPWriteOK(t, "portforward_rules_create", created)
	ruleID, _ := created["ruleId"].(string)

	listed := callMCPTool(t, fixture, "portforward_rules_list", nil)
	requireMCPWriteOK(t, "portforward_rules_list", listed)
	entries, _ := listed["rules"].([]any)
	if len(entries) != 1 {
		t.Fatalf("port-forward rules after create = %#v", entries)
	}
	entry := entries[0].(map[string]any)
	requireMCPResultKeys(t, "port-forward rule", entry,
		"id", "label", "type", "localPort", "bindAddress", "remoteHost",
		"remotePort", "hostId", "autoStart", "autoReconnect", "status",
		"error", "createdAt")
	if entry["id"] != ruleID || entry["label"] != "contract rule" || entry["type"] != "local" {
		t.Fatalf("port-forward rule = %#v", entry)
	}

	tunnels := callMCPTool(t, fixture, "portforward_tunnels_list", nil)
	requireMCPWriteOK(t, "portforward_tunnels_list", tunnels)
	requireMCPResultKeys(t, "portforward_tunnels_list", tunnels, "ok", "tunnels")
	if entries, _ := tunnels["tunnels"].([]any); len(entries) != 0 {
		t.Fatalf("inactive tunnels = %#v", entries)
	}
}
