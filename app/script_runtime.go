//go:build !ios && !android

package app

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"

	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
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

// appScriptHost gives the supervisor the Session capabilities the nct surface
// needs: writes, metadata reads, logging, and disconnect. Every effect happens
// here in the app, never in the untrusted worker.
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

// Metadata projects the live Session for nct.session's read-only getters.
func (h appScriptHost) Metadata(sessionID string) (nctruntime.SessionMetadata, error) {
	if h.sessions == nil {
		return nctruntime.SessionMetadata{}, fmt.Errorf("Session %q is not available.", sessionID)
	}
	description, ok := h.sessions.Describe(model.SessionID(sessionID))
	if !ok {
		return nctruntime.SessionMetadata{}, fmt.Errorf("Session %q is not available.", sessionID)
	}
	return nctruntime.SessionMetadata{
		Connected: description.Connected,
		Name:      description.Label,
		Hostname:  description.Hostname,
		Username:  description.Username,
	}, nil
}

// StartLog starts a raw Session log. With no path it mirrors the original's
// default under Documents; a supplied path is resolved against the process
// working directory and used verbatim.
func (h appScriptHost) StartLog(sessionID, path string) (string, error) {
	if h.sessions == nil {
		return "", fmt.Errorf("Session %q is not available.", sessionID)
	}
	if path == "" {
		defaultPath, err := defaultScriptLogPath()
		if err != nil {
			return "", err
		}
		path = defaultPath
	} else {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		path = absolute
	}
	if err := h.sessions.StartLogging(model.SessionID(sessionID), appsession.LogOptions{
		Path:   path,
		Format: domainterminal.LogFormatRaw,
	}); err != nil {
		return "", err
	}
	return path, nil
}

// StopLog stops this Session's log; a closed Session is already stopped.
func (h appScriptHost) StopLog(sessionID string) error {
	if h.sessions == nil {
		return nil
	}
	return h.sessions.StopLogging(model.SessionID(sessionID))
}

// Disconnect closes the Session through the shared service path, so the UI and
// MCP observe the same close as a user action.
func (h appScriptHost) Disconnect(sessionID string) error {
	if h.sessions == nil {
		return fmt.Errorf("Session %q is not available.", sessionID)
	}
	_, err := h.sessions.Close(model.SessionID(sessionID))
	return err
}

// defaultScriptLogPath is the original runtime's no-argument startLog target:
// a timestamped file in the platform's Documents known folder. MyGo resolves
// relocated and OneDrive Documents locations, which a home-relative path does
// not.
func defaultScriptLogPath() (string, error) {
	documents, err := mygo.App.Path(mygo.PathDocuments)
	if err != nil {
		return "", fmt.Errorf("locate Documents: %w", err)
	}
	return filepath.Join(documents,
		"netcatty-script-"+time.Now().Format("2006-01-02T15-04-05")+".log"), nil
}
