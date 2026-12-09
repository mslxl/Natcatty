//go:build !ios && !android

package app

// Real end-to-end tests for appScriptHost.StartLog: a live Session, the shared
// application logger, and the actual file on disk. They fail if a Path-only
// LogOptions cannot create its file or if the Documents default points at a
// home-relative path instead of the platform known folder.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/mslxl/natcatty/adapters/localpty"
	appsession "github.com/mslxl/natcatty/application/session"
)

// scriptLogTransport is a readable fake PTY: send pushes output the Session's
// read loop consumes.
type scriptLogTransport struct {
	output chan []byte
	closed chan struct{}
	once   sync.Once
}

func newScriptLogTransport() *scriptLogTransport {
	return &scriptLogTransport{output: make(chan []byte, 8), closed: make(chan struct{})}
}

func (t *scriptLogTransport) Read(buffer []byte) (int, error) {
	select {
	case chunk := <-t.output:
		return copy(buffer, chunk), nil
	case <-t.closed:
		return 0, io.EOF
	}
}

func (t *scriptLogTransport) Write([]byte) (int, error) { return 0, nil }
func (t *scriptLogTransport) Resize(int, int) error     { return nil }

func (t *scriptLogTransport) Close() error {
	t.once.Do(func() { close(t.closed) })
	return nil
}

func (t *scriptLogTransport) send(value string) {
	t.output <- []byte(value)
}

type scriptLogFactory struct {
	transport *scriptLogTransport
}

func (f scriptLogFactory) Open(ctx context.Context,
	spec appsession.StartSpec) (appsession.Transport, error) {
	if spec.Kind == appsession.KindLocal {
		return (localpty.Factory{}).Open(ctx, spec)
	}
	return f.transport, nil
}

func TestAppScriptHostStartLogCreatesAndWrites(t *testing.T) {
	documents := t.TempDir()
	mygo.App.SetPath(mygo.PathDocuments, documents)
	t.Cleanup(func() { mygo.App.SetPath(mygo.PathDocuments, "") })

	transport := newScriptLogTransport()
	sessions := appsession.NewService(scriptLogFactory{transport: transport})
	t.Cleanup(sessions.CloseAll)
	session, err := sessions.Open(context.Background(), appsession.StartSpec{
		Kind: appsession.KindSSH, Label: "log host", Hostname: "log.example",
		Port: 22, Username: "user", Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("open Session: %v", err)
	}
	host := appScriptHost{sessions: sessions}

	t.Run("explicit path", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nested", "script.log")
		if _, err := host.StartLog(string(session.ID()), path); err != nil {
			t.Fatalf("StartLog(Path only): %v", err)
		}
		transport.send("hello\n")
		awaitScriptLogFile(t, path, "hello\n")
		if err := host.StopLog(string(session.ID())); err != nil {
			t.Fatalf("StopLog: %v", err)
		}
		if got := readScriptLog(t, path); !strings.Contains(got, "hello") {
			t.Fatalf("log = %q, want hello", got)
		}
	})

	t.Run("documents default", func(t *testing.T) {
		if _, err := host.StartLog(string(session.ID()), ""); err != nil {
			t.Fatalf("StartLog(default): %v", err)
		}
		transport.send("world\n")
		var path string
		awaitScriptCondition(t, "the default log file under Documents", func() bool {
			matches, _ := filepath.Glob(filepath.Join(documents, "netcatty-script-*.log"))
			if len(matches) != 1 {
				return false
			}
			path = matches[0]
			data, err := os.ReadFile(path)
			return err == nil && strings.Contains(string(data), "world")
		})
		if err := host.StopLog(string(session.ID())); err != nil {
			t.Fatalf("StopLog: %v", err)
		}
		if got := readScriptLog(t, path); !strings.Contains(got, "world") {
			t.Fatalf("default log = %q, want world", got)
		}
	})
}

func awaitScriptLogFile(t *testing.T, path, want string) {
	t.Helper()
	awaitScriptCondition(t, "the log file to contain "+want, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && strings.Contains(string(data), want)
	})
}

// awaitScriptCondition polls a condition with a hard deadline. The poll cadence is
// not a settle delay: it waits for the observable condition and fails after 5s.
func awaitScriptCondition(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if ready() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func readScriptLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}
