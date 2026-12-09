package app

// Shared harness for tests that drive the compiled cmd/natcatty-mcp helper
// against an in-process policy handler. Building the helper, serving the
// authenticated loopback listener, and initializing the MCP session are the
// same steps in the ticket-58 write tests, the real-transport tests, and the
// ticket-19 full-surface tests, so they live here once.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mslxl/natcatty/internal/adapters/mcprpc"
)

// startCompiledStdioClient builds the helper, serves handler on the
// authenticated loopback listener for bridge, starts the helper process, and
// initializes the MCP session. clientName identifies the client in approval
// prompts. The returned cleanup closes stdin, waits for a clean exit, and
// tears the listener down.
func startCompiledStdioClient(t *testing.T, bridge *mcpReadBridge,
	handler *mcpPolicyHandler, clientName string) (*stdioMCPClient, func()) {
	t.Helper()
	root := policyModuleRoot(t)
	buildContext, cancelBuild := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancelBuild()
	binaryName := "natcatty-mcp"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(t.TempDir(), binaryName)
	build := exec.CommandContext(buildContext, "go", "build", "-o", binaryPath, "./cmd/natcatty-mcp")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build cmd/natcatty-mcp: %v\n%s", err, output)
	}

	discoveryPath := filepath.Join(t.TempDir(), "discovery.json")
	listenerContext, cancelListener := context.WithCancel(context.Background())
	listener, err := startExternalMCP(listenerContext, bridge, discoveryPath, nil,
		withMCPHandler(handler))
	if err != nil {
		cancelListener()
		t.Fatalf("start the external MCP listener: %v", err)
	}

	commandContext, cancelCommand := context.WithTimeout(context.Background(), 300*time.Second)
	command := exec.CommandContext(commandContext, binaryPath)
	command.Dir = root
	command.Env = append(os.Environ(),
		mcprpc.EnvDiscoveryFile+"="+discoveryPath,
		mcprpc.EnvPort+"=",
		mcprpc.EnvToken+"=",
	)
	stdin, err := command.StdinPipe()
	if err != nil {
		cancelCommand()
		listener.Close()
		cancelListener()
		t.Fatalf("stdin: %v", err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		cancelCommand()
		listener.Close()
		cancelListener()
		t.Fatalf("stdout: %v", err)
	}
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		cancelCommand()
		listener.Close()
		cancelListener()
		t.Fatalf("start natcatty-mcp: %v", err)
	}
	client := newStdioMCPClient(stdin, stdout)
	response := client.request(t, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": clientName, "version": "1.0"},
	})
	if response.Error != nil {
		t.Fatalf("initialize: %+v", response.Error)
	}

	cleanup := func() {
		_ = stdin.Close()
		waitDone := make(chan error, 1)
		go func() { waitDone <- command.Wait() }()
		select {
		case <-waitDone:
		case <-time.After(30 * time.Second):
			t.Errorf("natcatty-mcp did not exit after stdin closed: %s", stderr.String())
			_ = command.Process.Kill()
		}
		cancelCommand()
		listener.Close()
		cancelListener()
	}
	return client, cleanup
}
