//go:build !ios && !android

package app

// Ticket 19's full-surface acceptance path. One ordered script calls every one
// of the 69 catalog tools at least once, after loading every toolset, and runs
// unchanged through two real transports: the compiled cmd/natcatty-mcp helper
// over stdio, and the Streamable HTTP endpoint. Both transports sit on the real
// mcpPolicyHandler, a real SQLite Vault, and the real write executor, so each
// call proves the tool is actually callable, not just listed. The fake script
// runtime stands in for the worker process; every other backend is the
// production wiring or the existing fake SSH/SFTP transport.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/internal/adapters/mcprpc"
	"github.com/mslxl/natcatty/internal/mcp/catalog"
)

// fullSurfaceCaller is the transport seam: the same sequence runs over stdio
// and HTTP without knowing which transport carries it. e2eToolResult is the
// ticket-58 result shape.
type fullSurfaceCaller interface {
	Call(t *testing.T, tool string, arguments map[string]any) e2eToolResult
	ListTools(t *testing.T) []string
}

// stdioSurfaceCaller adapts the compiled-helper client.
type stdioSurfaceCaller struct {
	client *stdioMCPClient
}

func (c stdioSurfaceCaller) Call(t *testing.T, tool string,
	arguments map[string]any) e2eToolResult {
	t.Helper()
	return e2eToolCall(t, c.client, tool, arguments)
}

func (c stdioSurfaceCaller) ListTools(t *testing.T) []string {
	t.Helper()
	// receiveID skips the loader's tools/list_changed notification, which
	// request would mistake for the response.
	id := c.client.send("tools/list", nil)
	return surfaceToolNames(t, c.client.receiveID(t, id).Result["tools"])
}

// httpSurfaceCaller speaks Streamable HTTP against the production endpoint.
type httpSurfaceCaller struct {
	t       *testing.T
	base    string
	token   string
	session string
	client  *http.Client
	nextID  int
}

// newHTTPFullSurfaceClient initializes a Streamable HTTP session.
func newHTTPFullSurfaceClient(t *testing.T, base, token string) *httpSurfaceCaller {
	t.Helper()
	caller := &httpSurfaceCaller{
		t: t, base: base, token: token,
		client: &http.Client{Timeout: 60 * time.Second},
	}
	status, headers, payload := caller.post(map[string]any{
		"jsonrpc": "2.0", "id": caller.id(), "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "ticket19-http", "version": "1"},
		},
	}, "")
	if status != http.StatusOK {
		t.Fatalf("HTTP initialize status = %d, body = %s", status, payload)
	}
	caller.session = headers.Get("Mcp-Session-Id")
	if caller.session == "" {
		t.Fatal("HTTP initialize returned no session")
	}
	status, _, payload = caller.post(map[string]any{
		"jsonrpc": "2.0", "method": "notifications/initialized", "params": map[string]any{},
	}, caller.session)
	if status != http.StatusAccepted && status != http.StatusOK {
		t.Fatalf("HTTP initialized notification status = %d, body = %s", status, payload)
	}
	return caller
}

func (c *httpSurfaceCaller) id() int {
	c.nextID++
	return c.nextID
}

func (c *httpSurfaceCaller) post(body any, session string) (int, http.Header, []byte) {
	c.t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		c.t.Fatalf("encode HTTP request: %v", err)
	}
	request, err := http.NewRequest(http.MethodPost, c.base, bytes.NewReader(encoded))
	if err != nil {
		c.t.Fatalf("build HTTP request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.token)
	if session != "" {
		request.Header.Set("Mcp-Session-Id", session)
	}
	response, err := c.client.Do(request)
	if err != nil {
		c.t.Fatalf("HTTP request: %v", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		c.t.Fatalf("read HTTP response: %v", err)
	}
	return response.StatusCode, response.Header, payload
}

func (c *httpSurfaceCaller) rpc(method string, params any) map[string]any {
	c.t.Helper()
	status, _, payload := c.post(map[string]any{
		"jsonrpc": "2.0", "id": c.id(), "method": method, "params": params,
	}, c.session)
	if status != http.StatusOK {
		c.t.Fatalf("HTTP %s status = %d, body = %s", method, status, payload)
	}
	var message struct {
		Result map[string]any   `json:"result"`
		Error  *mcprpc.RPCError `json:"error"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		c.t.Fatalf("decode HTTP %s response %s: %v", method, payload, err)
	}
	if message.Error != nil {
		c.t.Fatalf("HTTP %s protocol error: %+v", method, message.Error)
	}
	return message.Result
}

func (c *httpSurfaceCaller) Call(t *testing.T, tool string,
	arguments map[string]any) e2eToolResult {
	t.Helper()
	result := c.rpc("tools/call", map[string]any{"name": tool, "arguments": arguments})
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("HTTP %s tool result has no content: %#v", tool, result)
	}
	block, _ := content[0].(map[string]any)
	text, _ := block["text"].(string)
	isError, _ := result["isError"].(bool)
	call := e2eToolResult{text: text, isError: isError}
	if !isError {
		if err := json.Unmarshal([]byte(text), &call.result); err != nil {
			t.Fatalf("HTTP %s result is not JSON: %v\n%s", tool, err, text)
		}
	}
	return call
}

func (c *httpSurfaceCaller) ListTools(t *testing.T) []string {
	t.Helper()
	return surfaceToolNames(t, c.rpc("tools/list", nil)["tools"])
}

// surfaceToolNames extracts the sorted names from a tools/list result.
func surfaceToolNames(t *testing.T, raw any) []string {
	t.Helper()
	tools, ok := raw.([]any)
	if !ok {
		t.Fatalf("tools/list result = %#v", raw)
	}
	names := make([]string, 0, len(tools))
	for _, entry := range tools {
		tool, _ := entry.(map[string]any)
		name, _ := tool["name"].(string)
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// requireSurfaceOK calls one tool and requires a non-error result. Tools whose
// result carries an explicit ok flag must report it true; get_environment and
// the loader speak their own shapes.
func requireSurfaceOK(t *testing.T, caller fullSurfaceCaller, tool string,
	arguments map[string]any) map[string]any {
	t.Helper()
	call := caller.Call(t, tool, arguments)
	if call.isError {
		t.Fatalf("%s failed: %s", tool, call.text)
	}
	if ok, present := call.result["ok"].(bool); present && !ok {
		t.Fatalf("%s result = %#v", tool, call.result)
	}
	t.Logf("%s -> ok", tool)
	return call.result
}

// requireSurfaceCode calls one tool and requires the typed error code.
func requireSurfaceCode(t *testing.T, caller fullSurfaceCaller, tool string,
	arguments map[string]any, code string) {
	t.Helper()
	call := caller.Call(t, tool, arguments)
	if !call.isError {
		t.Fatalf("%s unexpectedly succeeded: %s", tool, call.text)
	}
	if !strings.Contains(call.text, code) {
		t.Fatalf("%s error = %q, want code %q", tool, call.text, code)
	}
	t.Logf("%s -> unavailable (%s)", tool, code)
}

// surfaceListContains reports whether a list result holds a record whose key
// equals value.
func surfaceListContains(result map[string]any, listKey, key, value string) bool {
	entries, _ := result[listKey].([]any)
	for _, raw := range entries {
		record, _ := raw.(map[string]any)
		if record[key] == value {
			return true
		}
	}
	return false
}

func surfaceWaitJob(t *testing.T, caller fullSurfaceCaller, jobID string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		polled := requireSurfaceOK(t, caller, "terminal_poll", map[string]any{
			"jobId": jobID, "offset": float64(0),
		})
		if polled["completed"] == true {
			return
		}
		select {
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatalf("background job %q did not complete", jobID)
}

// runMCPFullSurface drives every catalog tool and the loader once, in the
// order their state dependencies require. It records the tools it called and
// fails if any catalog tool was never called.
func runMCPFullSurface(t *testing.T, caller fullSurfaceCaller,
	fixture *mcpWriteFixture) {
	t.Helper()
	called := map[string]bool{}
	ok := func(tool string, arguments map[string]any) map[string]any {
		called[tool] = true
		return requireSurfaceOK(t, caller, tool, arguments)
	}
	errCode := func(tool string, arguments map[string]any, code string) {
		called[tool] = true
		requireSurfaceCode(t, caller, tool, arguments, code)
	}

	// The loader is the 70th tool: loading every toolset must expose all 69
	// catalog tools plus the loader itself.
	loaded := caller.Call(t, "load_netcatty_tools", map[string]any{"toolset": "all"})
	if loaded.isError {
		t.Fatalf("load all tools failed: %s", loaded.text)
	}
	names := caller.ListTools(t)
	if len(names) != 70 {
		t.Fatalf("loaded tools = %d, want 70: %v", len(names), names)
	}
	listed := map[string]bool{}
	for _, name := range names {
		listed[name] = true
	}
	if !listed[catalog.LoaderName] {
		t.Fatalf("tools/list omitted %s", catalog.LoaderName)
	}

	// Environment and live terminal tools.
	ok("get_environment", nil)
	executed := ok("terminal_execute", map[string]any{
		"sessionId": string(fixture.localSession),
		"command":   "echo ncmcp-full-surface-execute",
	})
	if stdout, _ := executed["stdout"].(string); !strings.Contains(stdout, "ncmcp-full-surface-execute") {
		t.Fatalf("terminal_execute stdout = %q", stdout)
	}
	started := ok("terminal_start", map[string]any{
		"sessionId": string(fixture.localSession),
		"command":   "echo ncmcp-full-surface-job",
	})
	jobID := e2eField(t, started, "jobId")
	surfaceWaitJob(t, caller, jobID)
	ok("terminal_poll", map[string]any{"jobId": jobID, "offset": float64(0)})
	ok("terminal_stop", map[string]any{"jobId": jobID})
	ok("terminal_read_context", map[string]any{"sessionId": string(fixture.localSession)})

	// SFTP reads and writes over the fake transport.
	sshSessionID := string(fixture.sshSession)
	ok("sftp_list", map[string]any{"sessionId": sshSessionID, "path": "/"})
	ok("sftp_read_file", map[string]any{"sessionId": sshSessionID, "path": "/remote/full-read.txt"})
	ok("sftp_stat", map[string]any{"sessionId": sshSessionID, "path": "/"})
	ok("sftp_home", map[string]any{"sessionId": sshSessionID})
	ok("sftp_write_file", map[string]any{
		"sessionId": sshSessionID, "path": "/remote/full-written.txt", "content": "full surface written",
	})
	ok("sftp_mkdir", map[string]any{"sessionId": sshSessionID, "path": "/remote/full-dir"})
	ok("sftp_rename", map[string]any{
		"sessionId": sshSessionID, "oldPath": "/remote/full-written.txt",
		"newPath": "/remote/full-renamed.txt",
	})
	ok("sftp_chmod", map[string]any{
		"sessionId": sshSessionID, "path": "/remote/full-renamed.txt", "mode": "755",
	})
	ok("sftp_download", map[string]any{
		"sessionId": sshSessionID, "remotePath": "/remote/full-read.txt",
		"localPath": "/local/full-downloaded.txt",
	})
	ok("sftp_upload", map[string]any{
		"sessionId": sshSessionID, "localPath": "/local/full-upload.txt",
		"remotePath": "/remote/full-uploaded.txt",
	})
	ok("sftp_delete", map[string]any{
		"sessionId": sshSessionID, "path": "/remote/full-renamed.txt",
	})

	// Vault Hosts, notes, identities, proxy profiles, and groups.
	hostID := string(fixture.host.ID)
	hosts := ok("vault_hosts_list", nil)
	if !surfaceListContains(hosts, "hosts", "id", hostID) {
		t.Fatalf("vault_hosts_list omitted the fixture Host: %#v", hosts)
	}
	ok("host_get", map[string]any{"hostId": hostID})
	opened := ok("host_open", map[string]any{"hostId": hostID, "newTab": "true"})
	if opened["status"] != "opened" {
		t.Fatalf("host_open result = %#v", opened)
	}
	created := ok("vault_hosts_create", map[string]any{
		"hosts": `[{"hostname":"full.example","label":"full","username":"ops"}]`,
	})
	createdHostID := e2eNestedID(t, created, "created", "id")
	ok("vault_hosts_update", map[string]any{
		"hostId": createdHostID, "label": "full-renamed", "notes": "full details",
	})
	ok("host_notes_set", map[string]any{"hostId": createdHostID, "notes": "full notes"})
	notes := ok("host_notes_get", map[string]any{"hostId": createdHostID})
	if notes["notes"] != "full notes" {
		t.Fatalf("host_notes_get = %#v", notes)
	}
	ok("vault_hosts_import", map[string]any{
		"format": "csv", "text": "hostname,label\nfull-import.example,full-import\n",
	})
	ok("vault_hosts_delete", map[string]any{"hostId": createdHostID})

	note := ok("vault_notes_create", map[string]any{
		"title": "full surface note", "content": "# full surface\nbody",
	})
	noteID := e2eField(t, note, "id")
	ok("vault_notes_get", map[string]any{"noteId": noteID})
	ok("vault_notes_update", map[string]any{"noteId": noteID, "content": "changed by full surface"})
	ok("vault_notes_import", map[string]any{
		"fileName": "full-surface.md", "content": "imported by full surface",
	})
	noteList := ok("vault_notes_list", nil)
	if !surfaceListContains(noteList, "notes", "id", noteID) {
		t.Fatalf("vault_notes_list omitted the created note: %#v", noteList)
	}
	ok("vault_notes_delete", map[string]any{"noteId": noteID})
	ok("vault_identities_list", nil)
	ok("vault_proxy_profiles_list", nil)

	ok("vault_groups_create", map[string]any{
		"path": "full/infra", "defaults": `{"username":"full-group"}`,
	})
	groupList := ok("vault_groups_list", nil)
	if !surfaceListContains(groupList, "groups", "path", "full/infra") {
		t.Fatalf("vault_groups_list omitted the created group: %#v", groupList)
	}
	ok("vault_groups_update", map[string]any{
		"path": "full/infra", "newPath": "full/prod", "defaults": `{"username":"full-prod"}`,
	})
	ok("vault_groups_delete", map[string]any{"path": "full/prod", "deleteHosts": "false"})

	// Snippets keep their text-only contract.
	snippet := ok("snippets_create", map[string]any{
		"label": "full surface snippet", "content": "echo ncmcp-full-surface-snippet",
	})
	snippetID := e2eField(t, snippet, "id")
	ok("snippets_get", map[string]any{"snippetId": snippetID})
	snippetList := ok("snippets_list", nil)
	if !surfaceListContains(snippetList, "snippets", "id", snippetID) {
		t.Fatalf("snippets_list omitted the created snippet: %#v", snippetList)
	}
	ok("snippets_run", map[string]any{
		"snippetId": snippetID, "sessionId": string(fixture.localSession),
	})
	ok("snippets_update", map[string]any{
		"snippetId": snippetID, "label": "full surface snippet renamed", "noAutoRun": "true",
	})
	ok("snippets_delete", map[string]any{"snippetId": snippetID})

	// Scripts are managed in the real Vault and run through the fake runtime.
	script := ok("scripts_create", map[string]any{
		"label": "full surface script", "content": `await nct.screen.send("full")`,
		"trigger": "onConnect", "targetsAllHosts": "true",
	})
	scriptRecord, _ := script["script"].(map[string]any)
	scriptID := e2eField(t, scriptRecord, "id")
	ok("scripts_get", map[string]any{"scriptId": scriptID})
	scriptList := ok("scripts_list", nil)
	if !surfaceListContains(scriptList, "scripts", "id", scriptID) {
		t.Fatalf("scripts_list omitted the created script: %#v", scriptList)
	}
	ok("scripts_update", map[string]any{"scriptId": scriptID, "label": "full surface script renamed"})
	ok("scripts_targets_set", map[string]any{
		"scriptId": scriptID, "targets": hostID, "targetsAllHosts": "false",
	})
	ok("scripts_reference", nil)
	run := ok("scripts_run", map[string]any{
		"scriptId": scriptID, "sessionId": sshSessionID, "wait": "false",
	})
	runID := e2eField(t, run, "runId")
	runs := ok("scripts_runs_list", nil)
	if !surfaceListContains(runs, "runs", "runId", runID) {
		t.Fatalf("scripts_runs_list omitted the submitted run: %#v", runs)
	}
	ok("scripts_run_pause", map[string]any{"runId": runID})
	ok("scripts_run_resume", map[string]any{"runId": runID})
	ok("scripts_run_stop", map[string]any{"runId": runID})
	ok("host_connect_scripts_set", map[string]any{
		"hostId": hostID, "scriptIds": fmt.Sprintf("[%q]", scriptID),
	})
	connectList := ok("host_connect_scripts_list", map[string]any{"hostId": hostID})
	if !surfaceListContains(connectList, "resolvedScripts", "id", scriptID) {
		t.Fatalf("host_connect_scripts_list omitted the queued script: %#v", connectList)
	}
	ok("scripts_delete", map[string]any{"scriptId": scriptID})

	// Port forwarding rules and the active tunnel list.
	ok("portforward_rules_list", nil)
	rule := ok("portforward_rules_create", map[string]any{
		"label": "full surface rule", "type": "local", "localPort": float64(28090),
		"bindAddress": "127.0.0.1", "remoteHost": "db.internal",
		"remotePort": float64(5432), "hostId": hostID,
	})
	ruleID := e2eField(t, rule, "ruleId")
	ok("portforward_rules_update", map[string]any{
		"ruleId": ruleID, "label": "full surface rule updated", "localPort": float64(28091),
	})
	duplicated := ok("portforward_rules_duplicate", map[string]any{"ruleId": ruleID})
	duplicateID := e2eField(t, duplicated, "ruleId")
	tunnels := ok("portforward_tunnels_list", nil)
	if entries, _ := tunnels["tunnels"].([]any); len(entries) != 0 {
		t.Fatalf("inactive port-forward tunnels = %#v", entries)
	}
	ok("portforward_start", map[string]any{"ruleId": duplicateID})
	ok("portforward_stop", map[string]any{"ruleId": duplicateID})
	ok("portforward_rules_delete", map[string]any{"ruleId": duplicateID})
	ok("portforward_rules_delete", map[string]any{"ruleId": ruleID})

	// The attachment tools are the explicit unavailable contract.
	errCode("list_attachments", nil, string(appmcp.CodeToolUnavailable))
	errCode("read_attachment", map[string]any{"filePath": "/etc/passwd"},
		string(appmcp.CodeToolUnavailable))

	// Closing a Session is the last call: no later tool needs it.
	closed := ok("session_close", map[string]any{"sessionId": sshSessionID})
	if closed["status"] != "closed" {
		t.Fatalf("session_close result = %#v", closed)
	}

	// The sequence is only a full-surface proof if it really called every
	// catalog tool; a new catalog entry without a call fails here.
	want := make(map[string]bool, len(names))
	for _, name := range names {
		if name == catalog.LoaderName {
			continue
		}
		want[name] = true
	}
	for name := range want {
		if !called[name] {
			t.Errorf("catalog tool %q was never called by the full-surface sequence", name)
		}
	}
	for name := range called {
		if !want[name] {
			t.Errorf("the full-surface sequence called %q, which is not a catalog tool", name)
		}
	}
	if t.Failed() {
		t.Fatalf("full surface covered %d of %d catalog tools", len(called), len(want))
	}
}

// newFullSurfaceFixture builds the real app graph with the fake script runtime
// and seeds the fake SFTP filesystem.
func newFullSurfaceFixture(t *testing.T) (*mcpWriteFixture, *fakeScriptRuntime) {
	t.Helper()
	fixture := newMCPWriteFixture(t)
	fixture.setMode(appmcp.ModeAuto)
	runtime := newFakeScriptRuntime()
	attachFakeScriptRuntime(fixture, runtime)
	fixture.remote.files["/remote/full-read.txt"] = []byte("full surface download")
	fixture.local.files["/local/full-upload.txt"] = []byte("full surface upload")
	return fixture, runtime
}

// TestMCPFullSurfaceThroughRealStdioClient runs the whole sequence through the
// compiled helper and the authenticated loopback listener.
func TestMCPFullSurfaceThroughRealStdioClient(t *testing.T) {
	fixture, _ := newFullSurfaceFixture(t)
	client, cleanup := startCompiledStdioClient(t, fixture.bridge, fixture.handler, "ticket19-full")
	defer cleanup()

	runMCPFullSurface(t, stdioSurfaceCaller{client: client}, fixture)
}

// TestMCPFullSurfaceThroughRealHTTP runs the same sequence through the
// Streamable HTTP endpoint and the real policy handler.
func TestMCPFullSurfaceThroughRealHTTP(t *testing.T) {
	fixture, _ := newFullSurfaceFixture(t)
	token := mcpHTTPTestToken
	endpoint := newExternalMCPHTTP(fixture.handler, func() string { return token }, t.Logf)
	defer endpoint.Close()

	settings := domainpreferences.Defaults().ExternalMCP
	settings.Enabled = true
	settings.HTTPEnabled = true
	settings.HTTPPort = 0 // ephemeral for the test
	if err := endpoint.Apply(settings); err != nil {
		t.Fatalf("enable the endpoint: %v", err)
	}
	state := endpoint.transport.State()
	if !state.Listening || state.Port == 0 {
		t.Fatalf("enabled state = %+v, want a listener", state)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d/mcp", state.Port)

	caller := newHTTPFullSurfaceClient(t, base, token)
	runMCPFullSurface(t, caller, fixture)
}
