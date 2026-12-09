//go:build !ios && !android

package app

import (
	"context"
	"fmt"

	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

// scriptRuntime is the single seam between External MCP and script execution.
// Contract tests replace it with a controllable fake; the app wires the real
// supervisor in internal/nct/runtime. Submit snapshots the source, so the
// adapter never re-reads the Vault for a queued or running run.
type scriptRuntime interface {
	Submit(context.Context, nctruntime.SubmitRequest) (nctruntime.Run, error)
	Stop(string) error
	Pause(string) error
	Resume(string) error
	Wait(context.Context, string) (nctruntime.Run, error)
	Lookup(string) (nctruntime.Run, bool)
	Runs(string) []nctruntime.Run
	SessionClosed(string)
	SessionOutput(string, []byte)
}

// appScriptHost gives the supervisor the only Session capability the minimal
// nct surface needs: writing bytes into a live terminal Session.
type appScriptHost struct {
	sessions *appsession.Service
}

// Write queues data for one Session. SendInput is non-blocking; a missing or
// saturated Session is reported as a failed delivery so the script can fail.
func (h appScriptHost) Write(sessionID string, data []byte) error {
	if h.sessions == nil {
		return fmt.Errorf("Session %q is not available.", sessionID)
	}
	result := h.sessions.SendInput([]model.SessionID{model.SessionID(sessionID)}, data)
	if !result.Complete() {
		return fmt.Errorf("Session %q is not accepting input.", sessionID)
	}
	return nil
}
