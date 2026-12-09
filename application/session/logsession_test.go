package session

import (
	"context"
	"path/filepath"
	"testing"

	domainterminal "github.com/mslxl/natcatty/domain/terminal"
)

// TestStartLoggingByIDWithPathOnlyCreatesAndWrites proves the Service-level
// path nct.session.startLog uses: an exact Path with no Directory still
// creates the file and streams raw bytes into it.
func TestStartLoggingByIDWithPathOnlyCreatesAndWrites(t *testing.T) {
	transport := newFakeTransport()
	service := newTestService(&fakeFactory{transport: transport})
	session, err := service.Open(context.Background(), StartSpec{
		Kind: KindLocal, Command: []string{"sh"}, Cols: 80, Rows: 24,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(service.CloseAll)

	path := filepath.Join(t.TempDir(), "nested", "script.log")
	if err := service.StartLogging(session.id, LogOptions{
		Path: path, Format: domainterminal.LogFormatRaw,
	}); err != nil {
		t.Fatalf("StartLogging(Path only): %v", err)
	}
	session.writeLog([]byte("hello\n"))
	if err := service.StopLogging(session.id); err != nil {
		t.Fatalf("StopLogging: %v", err)
	}
	if got := readLog(t, path); got != "hello\n" {
		t.Fatalf("log = %q, want hello\\n", got)
	}
}
