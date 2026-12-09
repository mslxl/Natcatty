package app

// Ticket 02: the attachment tools are an explicit unavailable contract. This
// build has no AI chat attachment store and no tool that could populate one, so
// both tools report the typed mcp_tool_unavailable failure for every input. The
// arguments are never resolved, stat'ed, canonicalized, or opened.

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	"github.com/mslxl/natcatty/internal/mcp/catalog"
)

func TestMCPAttachmentToolsReportUnavailableWithoutFilesystemAccess(t *testing.T) {
	fixture := newMCPWriteFixture(t)

	dir := t.TempDir()
	const canaryContents = "attachment-canary-contents-must-not-leak"
	canary := filepath.Join(dir, "canary.txt")
	if err := os.WriteFile(canary, []byte(canaryContents), 0o600); err != nil {
		t.Fatalf("write the canary attachment: %v", err)
	}
	// An unreadable file and a directory would each yield a distinct filesystem
	// error if the handler tried to open or stat the argument. A missing path
	// would yield ENOENT and a NUL-containing path an invalid-argument error.
	unreadable := filepath.Join(dir, "unreadable.txt")
	if err := os.WriteFile(unreadable, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write the unreadable attachment: %v", err)
	}
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatalf("make the attachment unreadable: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

	entriesBefore, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("snapshot the attachment directory: %v", err)
	}

	paths := []struct {
		name  string
		value string
	}{
		{"benign", "notes.txt"},
		{"relative_traversal", "../../etc/passwd"},
		{"backslash_traversal", `..\..\windows\win.ini`},
		{"absolute", "/etc/passwd"},
		{"absolute_windows", `C:\Windows\win.ini`},
		{"unc", `\\server\share\secret.txt`},
		{"nul", "attachment\x00name"},
		{"existing_file", canary},
		{"existing_directory", dir},
		{"unreadable_file", unreadable},
		{"missing_file", filepath.Join(dir, "missing.txt")},
	}

	for _, toolName := range []string{"list_attachments", "read_attachment"} {
		toolName := toolName
		for _, candidate := range paths {
			candidate := candidate
			t.Run(toolName+"/"+candidate.name, func(t *testing.T) {
				result := callMCPTool(t, fixture, toolName, map[string]any{
					"filePath": candidate.value,
					"filename": candidate.value,
				})
				requireMCPWriteCode(t, toolName, result, appmcp.CodeToolUnavailable)

				// The exact envelope proves the path was neither echoed nor
				// replaced by a filesystem error or a different result.
				want := map[string]any{
					"ok":    false,
					"code":  string(appmcp.CodeToolUnavailable),
					"error": attachmentsUnavailableMessage,
					"tool":  toolName,
				}
				if !reflect.DeepEqual(result, want) {
					t.Fatalf("%s with %q = %#v, want %#v", toolName, candidate.value, result, want)
				}

				rendered := fmt.Sprint(result)
				if strings.Contains(rendered, canaryContents) {
					t.Fatalf("%s leaked the canary file contents: %s", toolName, rendered)
				}
				if strings.Contains(rendered, candidate.value) {
					t.Fatalf("%s echoed the input path %q: %s", toolName, candidate.value, rendered)
				}
			})
		}
	}

	entriesAfter, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("re-read the attachment directory: %v", err)
	}
	if len(entriesAfter) != len(entriesBefore) {
		t.Fatalf("attachment directory changed: before %v, after %v", entriesBefore, entriesAfter)
	}
	for i := range entriesBefore {
		if entriesBefore[i].Name() != entriesAfter[i].Name() {
			t.Fatalf("attachment directory entry %d changed: before %v, after %v",
				i, entriesBefore[i].Name(), entriesAfter[i].Name())
		}
	}
	if contents, err := os.ReadFile(canary); err != nil || string(contents) != canaryContents {
		t.Fatalf("canary file changed: contents %q, error %v", contents, err)
	}
}

// TestMCPAttachmentToolsStayDiscoverable pins that the unavailable contract did
// not hide the tools: both remain in the catalog, in the deferred attachments
// toolset, and with their original policies.
func TestMCPAttachmentToolsStayDiscoverable(t *testing.T) {
	wantPolicies := map[string]catalog.Policy{
		"list_attachments": {
			Write: false, SensitiveRead: false, LongRunning: false,
			RequiresChatSession: true, BypassesObserverBlock: false,
			BypassesApproval: true, BypassesChatCancel: true,
		},
		"read_attachment": {
			Write: false, SensitiveRead: true, LongRunning: false,
			RequiresChatSession: true, BypassesObserverBlock: false,
			BypassesApproval: true, BypassesChatCancel: true,
		},
	}
	for name, wantPolicy := range wantPolicies {
		tool, ok := catalog.ByName(name)
		if !ok {
			t.Fatalf("%s is missing from the catalog", name)
		}
		if tool.Policy != wantPolicy {
			t.Fatalf("%s policy = %#v, want %#v", name, tool.Policy, wantPolicy)
		}
	}
	loaded := catalog.Toolsets["attachments"]
	for _, name := range []string{"list_attachments", "read_attachment"} {
		found := false
		for _, loadedName := range loaded {
			if loadedName == name {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s is missing from the attachments toolset %v", name, loaded)
		}
	}
}
