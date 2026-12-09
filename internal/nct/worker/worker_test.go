package worker_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/mslxl/natcatty/internal/nct/worker"
)

// TestMain turns the test binary into a real worker when it is re-executed
// with the hidden argument, mirroring how main dispatches worker mode before
// the desktop app starts.
func TestMain(m *testing.M) {
	if worker.IsInvocation(os.Args) {
		os.Exit(worker.Main(context.Background(), os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

func TestReexecServesPingAndExitsCleanly(t *testing.T) {
	ctx := context.Background()
	cmd, err := worker.Command(ctx)
	if err != nil {
		t.Fatalf("worker.Command: %v", err)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("start worker: %v", err)
	}

	if _, err := io.WriteString(stdin, `{"id":1,"method":"ping"}`+"\n"); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read response: %v (stderr: %s)", err, stderr.String())
	}

	var response struct {
		ID     int `json:"id"`
		Result struct {
			Pong bool `json:"pong"`
		} `json:"result"`
		Error *worker.RPCError `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		t.Fatalf("decode response %q: %v", line, err)
	}
	if response.Error != nil {
		t.Fatalf("ping error = %+v", response.Error)
	}
	if response.ID != 1 || !response.Result.Pong {
		t.Fatalf("response = %+v, want id 1 with pong true", response)
	}

	// Closing stdin is the clean shutdown handshake: the worker reaches EOF,
	// returns zero, and the process exits without a signal.
	if err := stdin.Close(); err != nil {
		t.Fatalf("close stdin: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("worker exit: %v (stderr: %s)", err, stderr.String())
	}
}

func TestUnknownMethodReturnsRPCError(t *testing.T) {
	ctx := context.Background()
	var out bytes.Buffer
	in := bytes.NewBufferString(`{"id":7,"method":"not-a-method"}` + "\n")
	if err := worker.Serve(ctx, in, &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	var response worker.Response
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", out.String(), err)
	}
	if response.Error == nil || response.Error.Code != worker.CodeMethodNotFound {
		t.Fatalf("response = %+v, want method-not-found error", response)
	}
}
