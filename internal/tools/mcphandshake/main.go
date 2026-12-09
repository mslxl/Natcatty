// Command mcphandshake verifies a packaged natcatty-mcp helper without a
// running Natcatty app.
//
// It listens on loopback and answers the helper's mandatory auth/verify
// handshake, then drives the MCP protocol itself: initialize, load every
// toolset with load_netcatty_tools, and assert tools/list returns the expected
// tool count. It also checks that the helper reports the release version and
// exits cleanly when its stdin closes.
//
// The tool is standard library only, so the release workflow can run it on
// every platform against the helper extracted from the packaged artifact.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// serverName is the MCP identity internal/mcp reports.
	serverName = "netcatty-remote-hosts"
	// serverVersion is the protocol identity, deliberately not the app version.
	serverVersion = "1.0.0"
	// protocolVersion is a version this helper implements; initialize echoes it.
	protocolVersion = "2025-06-18"
	// loaderName is the progressive-disclosure tool that exposes every deferred
	// catalog group. tools/list only reaches the full surface after it runs.
	loaderName = "load_netcatty_tools"
	// maxLineBytes matches the transport's inbound buffer cap.
	maxLineBytes = 10 << 20
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "mcphandshake: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	helper := flag.String("helper", "", "path to the natcatty-mcp helper to verify")
	expectVersion := flag.String("expect-version", "", "version the helper must report; empty skips the check")
	expectTools := flag.Int("expect-tools", 68, "tool count tools/list must return after loading every toolset")
	timeout := flag.Duration("timeout", 60*time.Second, "overall deadline for the helper")
	flag.Parse()

	if strings.TrimSpace(*helper) == "" {
		return errors.New("-helper is required")
	}
	if *expectTools <= 0 {
		return fmt.Errorf("-expect-tools must be positive, got %d", *expectTools)
	}
	absolute, err := filepath.Abs(*helper)
	if err != nil {
		return fmt.Errorf("resolve helper path: %w", err)
	}
	if info, err := os.Stat(absolute); err != nil {
		return fmt.Errorf("stat helper: %w", err)
	} else if info.IsDir() {
		return fmt.Errorf("helper path %s is a directory", absolute)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if *expectVersion != "" {
		got, err := helperVersion(ctx, absolute)
		if err != nil {
			return err
		}
		if got != *expectVersion {
			return fmt.Errorf("helper reports version %q, want %q", got, *expectVersion)
		}
		fmt.Printf("version: natcatty-mcp %s\n", got)
	}

	if err := handshake(ctx, absolute, *expectVersion, *expectTools); err != nil {
		return err
	}
	fmt.Printf("handshake: initialize, %d tools, clean exit\n", *expectTools)
	return nil
}

// helperVersion runs the helper's --version flag and parses "natcatty-mcp <v>".
func helperVersion(ctx context.Context, helper string) (string, error) {
	output, err := exec.CommandContext(ctx, helper, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("run %s --version: %w", helper, err)
	}
	fields := strings.Fields(string(output))
	if len(fields) != 2 || fields[0] != "natcatty-mcp" {
		return "", fmt.Errorf("unexpected --version output %q", strings.TrimSpace(string(output)))
	}
	return fields[1], nil
}

// handshake starts the helper, completes the auth handshake through a stub app,
// and drives the MCP messages a client sends before it can use any tool.
func handshake(ctx context.Context, helper, appVersion string, expectTools int) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen on loopback: %w", err)
	}
	defer listener.Close()

	token, err := randomToken()
	if err != nil {
		return err
	}
	port := listener.Addr().(*net.TCPAddr).Port

	dir, err := os.MkdirTemp("", "natcatty-mcphandshake-")
	if err != nil {
		return fmt.Errorf("create temporary directory: %w", err)
	}
	defer os.RemoveAll(dir)
	discoveryPath := filepath.Join(dir, "discovery.json")
	if err := writeDiscovery(discoveryPath, port, token, appVersion); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, helper)
	cmd.Env = helperEnv(discoveryPath)
	// The helper writes progress and errors to stderr; keep them visible in the
	// release log, where a failure is diagnosed.
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open helper stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open helper stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start helper: %w", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()

	// Accept exactly one connection: the helper authenticates once and then
	// speaks MCP on stdio.
	type accepted struct {
		conn net.Conn
		err  error
	}
	acceptCh := make(chan accepted, 1)
	go func() {
		conn, err := listener.Accept()
		acceptCh <- accepted{conn: conn, err: err}
	}()

	var conn net.Conn
	select {
	case result := <-acceptCh:
		if result.err != nil {
			return fmt.Errorf("accept helper connection: %w", result.err)
		}
		conn = result.conn
	case err := <-waitCh:
		return fmt.Errorf("helper exited before connecting: %v", err)
	case <-ctx.Done():
		return errors.New("timed out waiting for the helper to connect")
	}
	defer conn.Close()

	if err := stubAuth(conn, token); err != nil {
		return err
	}

	reader := bufio.NewReaderSize(stdout, maxLineBytes)

	request := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "natcatty-mcphandshake", "version": serverVersion},
	}
	if err := writeMessage(stdin, requestEnvelope(1, "initialize", request)); err != nil {
		return err
	}
	initialize, err := awaitResponse(reader, 1)
	if err != nil {
		return err
	}
	var initialized struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(initialize.Result, &initialized); err != nil {
		return fmt.Errorf("decode initialize result: %w", err)
	}
	if initialized.ProtocolVersion != protocolVersion {
		return fmt.Errorf("initialize negotiated %q, want %q", initialized.ProtocolVersion, protocolVersion)
	}
	if initialized.ServerInfo.Name != serverName {
		return fmt.Errorf("serverInfo.name = %q, want %q", initialized.ServerInfo.Name, serverName)
	}
	if initialized.ServerInfo.Version != serverVersion {
		return fmt.Errorf("serverInfo.version = %q, want the MCP identity %q", initialized.ServerInfo.Version, serverVersion)
	}

	if err := writeMessage(stdin, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
		"params":  map[string]any{},
	}); err != nil {
		return err
	}

	// The helper exposes 15 tools until the loader runs; load every deferred
	// group so tools/list reports the full surface.
	load := map[string]any{
		"name":      loaderName,
		"arguments": map[string]any{"toolset": "all"},
	}
	if err := writeMessage(stdin, requestEnvelope(2, "tools/call", load)); err != nil {
		return err
	}
	if _, err := awaitResponse(reader, 2); err != nil {
		return err
	}

	if err := writeMessage(stdin, requestEnvelope(3, "tools/list", nil)); err != nil {
		return err
	}
	list, err := awaitResponse(reader, 3)
	if err != nil {
		return err
	}
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(list.Result, &listed); err != nil {
		return fmt.Errorf("decode tools/list result: %w", err)
	}
	if len(listed.Tools) != expectTools {
		return fmt.Errorf("tools/list returned %d tools, want %d", len(listed.Tools), expectTools)
	}
	foundLoader := false
	for _, tool := range listed.Tools {
		if tool.Name == loaderName {
			foundLoader = true
			break
		}
	}
	if !foundLoader {
		return fmt.Errorf("tools/list did not include %s", loaderName)
	}

	if err := stdin.Close(); err != nil {
		return fmt.Errorf("close helper stdin: %w", err)
	}
	select {
	case err := <-waitCh:
		if ctx.Err() != nil {
			return fmt.Errorf("helper did not exit within the deadline: %w", ctx.Err())
		}
		if err != nil {
			return fmt.Errorf("helper did not exit cleanly: %w", err)
		}
	case <-ctx.Done():
		return fmt.Errorf("helper did not exit after stdin closed: %w", ctx.Err())
	}
	return nil
}

// stubAuth answers the mandatory first message, auth/verify, with the shared
// token. The real app does the same; nothing else reaches the app during a
// handshake.
func stubAuth(conn net.Conn, token string) error {
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(conn, 64<<10)
	line, err := readLine(reader)
	if err != nil {
		return fmt.Errorf("read auth/verify: %w", err)
	}
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Token string `json:"token"`
		} `json:"params"`
	}
	if err := json.Unmarshal(line, &message); err != nil {
		return fmt.Errorf("decode auth/verify: %w", err)
	}
	if message.Method != "auth/verify" {
		return fmt.Errorf("first message was %q, want auth/verify", message.Method)
	}
	if message.Params.Token != token {
		return errors.New("helper presented the wrong auth token")
	}
	reply := map[string]any{
		"jsonrpc": "2.0",
		"id":      message.ID,
		"result":  map[string]any{"ok": true},
	}
	if err := writeMessage(conn, reply); err != nil {
		return fmt.Errorf("answer auth/verify: %w", err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	return nil
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// awaitResponse reads stdout until the response for id arrives, skipping the
// notifications the helper sends between messages.
func awaitResponse(reader *bufio.Reader, id int) (rpcResponse, error) {
	want := strconv.Itoa(id)
	for {
		line, err := readLine(reader)
		if err != nil {
			return rpcResponse{}, fmt.Errorf("read response %d: %w", id, err)
		}
		var message rpcResponse
		if err := json.Unmarshal(line, &message); err != nil {
			return rpcResponse{}, fmt.Errorf("decode helper message for %d: %w", id, err)
		}
		if len(message.ID) == 0 || string(message.ID) == "null" {
			continue
		}
		if string(message.ID) != want {
			continue
		}
		if message.Error != nil {
			return message, fmt.Errorf("helper returned error %d for id %d: %s", message.Error.Code, id, message.Error.Message)
		}
		return message, nil
	}
}

func requestEnvelope(id int, method string, params any) map[string]any {
	message := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		message["params"] = params
	}
	return message
}

// readLine reads one newline-delimited message with a bounded buffer.
func readLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(line)+len(chunk) > maxLineBytes {
			return nil, errors.New("message exceeds the transport buffer cap")
		}
		line = append(line, chunk...)
		switch {
		case err == nil:
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return line, io.EOF
		default:
			return line, err
		}
	}
}

func writeMessage(writer io.Writer, message any) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}
	payload = append(payload, '\n')
	if _, err := writer.Write(payload); err != nil {
		return fmt.Errorf("write message: %w", err)
	}
	return nil
}

// writeDiscovery writes the pointer the helper reads before it connects. The
// appVersion field makes the helper's own skew check run: a helper built with a
// different version refuses to connect.
func writeDiscovery(path string, port int, token, appVersion string) error {
	document := map[string]any{
		"version":        1,
		"host":           "127.0.0.1",
		"port":           port,
		"token":          token,
		"permissionMode": "confirm",
		"chatSessionId":  "__external_mcp__",
		"updatedAt":      time.Now().UTC().Format(time.RFC3339Nano),
	}
	if appVersion != "" {
		document["appVersion"] = appVersion
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("encode discovery: %w", err)
	}
	payload = append(payload, '\n')
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		return fmt.Errorf("write discovery: %w", err)
	}
	return nil
}

// helperEnv copies the environment but forces the discovery file and drops the
// explicit port/token overrides, which would otherwise win and skip discovery.
func helperEnv(discoveryPath string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		switch {
		case strings.HasPrefix(entry, "NETCATTY_MCP_PORT="),
			strings.HasPrefix(entry, "NETCATTY_MCP_TOKEN="),
			strings.HasPrefix(entry, "NETCATTY_EXTERNAL_MCP_DISCOVERY_FILE="):
			continue
		}
		env = append(env, entry)
	}
	return append(env, "NETCATTY_EXTERNAL_MCP_DISCOVERY_FILE="+discoveryPath)
}

func randomToken() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(raw), nil
}
