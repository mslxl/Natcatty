package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/mslxl/natcatty/internal/nct/dialog"
)

// DialogHost is the optional part of the Host contract ticket 13 adds: the
// app presents a validated nct.dialog request with a native desktop dialog.
// A Host that does not implement it has no window, so every dialog returns the
// upstream no-renderer default without blocking.
type DialogHost interface {
	ShowDialog(ctx context.Context, request dialog.Request) (dialog.Answer, error)
}

func (r *Runtime) dialogHost() (DialogHost, bool) {
	host, ok := r.host.(DialogHost)
	return host, ok
}

// dialogCall answers one worker dialog request. The request is validated
// before the host is consulted, the answer is awaited with the upstream 120 s
// timeout, and a stop settles the pending request with its default.
func (r *Runtime) dialogCall(run *Run, method string, params json.RawMessage) (any, error) {
	value, err := dialogValue(method, params)
	if err != nil {
		return nil, err
	}
	request, err := dialog.Decode(method, value)
	if err != nil {
		return nil, err
	}
	host, ok := r.dialogHost()
	if !ok {
		return dialog.DefaultResult(request), nil
	}

	// A child context lets the host drop the native window when the run stops
	// or the dialog times out; the host's own waiting must not outlive it.
	ctx, cancel := context.WithCancel(r.runContext(run))
	defer cancel()

	// The timer and settlement exist before the host is called, so a fake
	// clock advanced as soon as the request is visible always fires it.
	timer := r.clock.NewTimer(dialog.Timeout)
	defer timer.Stop()

	// A stop resolves the pending dialog to its default rather than rejecting
	// it, matching upstream. The buffered channel makes a late settlement
	// harmless.
	settled := make(chan struct{}, 1)
	var once sync.Once
	r.RegisterPendingSettlement(run.ID, func() {
		once.Do(func() { settled <- struct{}{} })
	})

	type outcome struct {
		answer dialog.Answer
		err    error
	}
	answers := make(chan outcome, 1)
	go func() {
		answer, err := host.ShowDialog(ctx, request)
		answers <- outcome{answer: answer, err: err}
	}()

	select {
	case result := <-answers:
		if errors.Is(result.err, dialog.ErrNoWindow) {
			return dialog.DefaultResult(request), nil
		}
		if result.err != nil {
			// The host drops its window when the run stops and reports the
			// cancellation; that is a stop default, not a script failure.
			if ctx.Err() != nil {
				return dialog.StopResult(request), nil
			}
			return nil, result.err
		}
		return dialog.Resolve(request, result.answer)
	case <-settled:
		return dialog.StopResult(request), nil
	case <-timer.C():
		return nil, errors.New(dialog.TimeoutMessage)
	case <-ctx.Done():
		// Stop or Close: the pending dialog is settled to its default. Return
		// that default so the call never hangs even if the settlement races.
		return dialog.StopResult(request), nil
	}
}

// dialogValue unwraps the worker's generic {"value":"..."} host-call frame.
// The engine serialises dialog arguments as a JSON string through that string
// channel, so the app parses the nested JSON in dialog.Decode.
func dialogValue(method string, params json.RawMessage) (string, error) {
	var wrapper struct {
		Value *string `json:"value"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &wrapper); err != nil {
			return "", fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
	}
	if wrapper.Value == nil {
		return "", fmt.Errorf("nct: %s requires arguments", method)
	}
	return *wrapper.Value, nil
}
