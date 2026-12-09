package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/mslxl/natcatty/internal/nct/worker"
)

// execute runs one active run on its own worker process. The caller launches
// it in a goroutine; finish publishes the terminal state and starts the next
// queued run.
func (r *Runtime) execute(run *Run) {
	r.mu.Lock()
	if run.stopped || run.Status != StatusRunning {
		r.mu.Unlock()
		return
	}
	ctx := run.ctx
	r.mu.Unlock()

	status, message := r.runWorker(ctx, run)
	r.finish(run, status, message)
}

// runWorker starts the re-executed app in hidden worker mode, hands it the
// source snapshot, and answers its nct host calls until the run finishes or the
// process dies.
func (r *Runtime) runWorker(ctx context.Context, run *Run) (Status, string) {
	command, err := worker.Command(ctx)
	if err != nil {
		return StatusFailed, err.Error()
	}
	stdin, err := command.StdinPipe()
	if err != nil {
		return StatusFailed, err.Error()
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return StatusFailed, err.Error()
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return StatusFailed, err.Error()
	}
	defer func() {
		_ = stdin.Close()
		_ = command.Wait()
	}()

	encoder := json.NewEncoder(stdin)
	// Host calls are answered concurrently: a send blocked by pause must not
	// hold up a log or any other nct call the script issued alongside it. The
	// encoder is shared, so writes are serialized.
	var encodeMu sync.Mutex
	encode := func(value any) error {
		encodeMu.Lock()
		defer encodeMu.Unlock()
		return encoder.Encode(value)
	}
	request := map[string]any{
		"id":     run.ID,
		"method": "run",
		"params": map[string]string{
			"source":   run.Source,
			"language": run.Language,
		},
	}
	if err := encode(request); err != nil {
		return StatusFailed, err.Error()
	}

	decoder := json.NewDecoder(stdout)
	for {
		var frame struct {
			ID     json.RawMessage  `json:"id,omitempty"`
			Method string           `json:"method,omitempty"`
			Params json.RawMessage  `json:"params,omitempty"`
			Result json.RawMessage  `json:"result,omitempty"`
			Error  *worker.RPCError `json:"error,omitempty"`
		}
		if err := decoder.Decode(&frame); err != nil {
			if r.stopped(run) {
				return StatusFailed, "Stopped by user"
			}
			return StatusFailed, "Script worker exited unexpectedly."
		}
		if frame.Method == "" {
			if frame.Error != nil {
				return StatusFailed, frame.Error.Message
			}
			return StatusCompleted, ""
		}

		go func(id json.RawMessage, method string, params json.RawMessage) {
			reply := map[string]any{"id": id}
			result, callErr := r.hostCall(run, method, params)
			if callErr != nil {
				reply["error"] = &worker.RPCError{
					Code: worker.CodeExecution, Message: callErr.Error(),
				}
			} else {
				reply["result"] = result
			}
			// A closed stdin means the run ended; the decode loop reports it.
			_ = encode(reply)
		}(frame.ID, frame.Method, frame.Params)
	}
}

// hostCall is the untrusted-worker allow-list. It is the app's enforcement
// point for observer mode: the five write methods are rejected before any
// Session effect, while reads, logging, progress, and stopLog keep working.
func (r *Runtime) hostCall(run *Run, method string, params json.RawMessage) (any, error) {
	switch method {
	case "screen.send", "screen.sendLine", "screen.clear",
		"session.metadata", "session.startLog", "session.stopLog", "session.disconnect",
		"progress.start", "progress.set", "progress.step", "progress.done",
		"log", "console.log":
	default:
		return nil, fmt.Errorf("nct: method %q is not allowed", method)
	}
	if run.Observer && observerBlocked(method) {
		return nil, fmt.Errorf(
			"Observer mode: %s is disabled. Switch to Confirm or Auto mode.", method)
	}

	var payload struct {
		Value string `json:"value"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &payload); err != nil {
			return nil, fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
	}

	switch method {
	case "log":
		// Logging is not gated by pause, matching upstream: a paused script
		// keeps producing its run log. nct.log advances the step index;
		// console.log only writes a log line.
		r.recordLog(run.ID, payload.Value, true)
		return map[string]any{"ok": true}, nil
	case "console.log":
		r.recordLog(run.ID, payload.Value, false)
		return map[string]any{"ok": true}, nil
	case "progress.start", "progress.set", "progress.step", "progress.done":
		if err := r.applyProgress(run.ID, method, payload.Value); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "session.metadata":
		return r.sessionMetadata(run.SessionID, payload.Value)
	case "session.startLog":
		return r.startSessionLog(run.SessionID, payload.Value)
	case "session.stopLog":
		return r.stopSessionLog(run.SessionID)
	case "session.disconnect":
		return r.disconnectSession(run.SessionID)
	case "screen.clear":
		return r.writeSession(run, []byte("\x1b[2J\x1b[H"))
	case "screen.sendLine":
		if err := r.waitIfPaused(run); err != nil {
			return nil, err
		}
		return r.writeSession(run, append([]byte(payload.Value), '\r'))
	default: // screen.send
		if err := r.waitIfPaused(run); err != nil {
			return nil, err
		}
		return r.writeSession(run, []byte(payload.Value))
	}
}

// observerBlocked lists the nct methods observer mode denies. stopLog is not
// one of them: turning a log off does not write to the Session.
func observerBlocked(method string) bool {
	switch method {
	case "screen.send", "screen.sendLine", "screen.clear",
		"session.startLog", "session.disconnect":
		return true
	}
	return false
}

// applyProgress updates the run record from nct.progress. The JavaScript side
// JSON-encodes the arguments.
func (r *Runtime) applyProgress(runID, method, value string) error {
	var update struct {
		Label   string `json:"label"`
		Total   int    `json:"total"`
		Current int    `json:"current"`
		Detail  string `json:"detail"`
	}
	if value != "" {
		if err := json.Unmarshal([]byte(value), &update); err != nil {
			return fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[runID]
	if run == nil {
		return fmt.Errorf("nct: script run was not found")
	}
	switch method {
	case "progress.start":
		run.ProgressMode = "determinate"
		run.ProgressLabel = update.Label
		run.ProgressTotal = update.Total
		run.TotalSteps = update.Total
		run.ProgressCurrent = 0
		run.StepIndex = 0
		run.ActivityLabel = ""
	case "progress.set":
		run.ProgressCurrent = update.Current
		run.StepIndex = update.Current
		if update.Detail != "" {
			run.ActivityLabel = update.Detail
		}
	case "progress.step":
		run.ProgressCurrent++
		run.StepIndex++
		if update.Detail != "" {
			run.ActivityLabel = update.Detail
		}
	case "progress.done":
		if run.ProgressMode == "determinate" {
			run.ProgressCurrent = run.ProgressTotal
			run.StepIndex = run.ProgressTotal
		}
	}
	return nil
}

func (r *Runtime) sessionMetadata(sessionID, field string) (any, error) {
	host, ok := r.host.(MetadataHost)
	if !ok {
		return nil, errors.New("nct: Session metadata is not available")
	}
	metadata, err := host.Metadata(sessionID)
	if err != nil {
		return nil, err
	}
	switch field {
	case "connected":
		return metadata.Connected, nil
	case "name":
		return metadata.Name, nil
	case "hostname":
		return metadata.Hostname, nil
	case "username":
		return metadata.Username, nil
	default:
		return nil, fmt.Errorf("nct: unknown Session metadata %q", field)
	}
}

func (r *Runtime) startSessionLog(sessionID, path string) (any, error) {
	host, ok := r.host.(LogHost)
	if !ok {
		return nil, errors.New("nct: Session logging is not available")
	}
	if _, err := host.StartLog(sessionID, path); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (r *Runtime) stopSessionLog(sessionID string) (any, error) {
	host, ok := r.host.(LogHost)
	if !ok {
		return nil, errors.New("nct: Session logging is not available")
	}
	if err := host.StopLog(sessionID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (r *Runtime) disconnectSession(sessionID string) (any, error) {
	host, ok := r.host.(DisconnectHost)
	if !ok {
		return nil, errors.New("nct: Session disconnect is not available")
	}
	if err := host.Disconnect(sessionID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (r *Runtime) writeSession(run *Run, data []byte) (any, error) {
	r.mu.Lock()
	inactive := run.stopped || run.Status == StatusFailed || run.Status == StatusCompleted
	sessionID := run.SessionID
	r.mu.Unlock()
	if inactive {
		return nil, errRunInactive
	}
	if r.host == nil {
		return nil, errors.New("nct: no Session host is available")
	}
	if err := r.host.Write(sessionID, data); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}
