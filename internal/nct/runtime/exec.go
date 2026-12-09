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

// hostCall is the untrusted-worker allow-list. Only the ticket-09 nct surface
// can reach the app: two Session writes and two log methods.
func (r *Runtime) hostCall(run *Run, method string, params json.RawMessage) (any, error) {
	switch method {
	case "screen.send", "screen.sendLine", "log", "console.log":
	default:
		return nil, fmt.Errorf("nct: method %q is not allowed", method)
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
	case "log", "console.log":
		// Logging is not gated by pause, matching upstream: a paused script
		// keeps producing its run log.
		r.recordLog(run.ID, payload.Value)
		return map[string]any{"ok": true}, nil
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
