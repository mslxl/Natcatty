package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/mslxl/natcatty/internal/nct/screen"
)

// ScreenHost is the optional part of the Host contract ticket 12 adds: the
// app owns the per-Session output buffer and the current screen. A Host that
// does not implement it still runs the ticket-09 send/log surface; screen
// reads and waits then fail with a clear error.
//
// The runtime keeps the Host interface limited to Write so existing fakes
// stay valid, and discovers this richer surface by type assertion.
type ScreenHost interface {
	// BeginRun starts a run's screen session: it subscribes to the Session's
	// output and seeds the buffer from the current viewport, returning the
	// screen state the script should see.
	BeginRun(sessionID string) (screen.State, error)
	// OutputLength returns the buffer's current byte length so sendLine can
	// consume only output that predates its input.
	OutputLength(sessionID string) int
	// InvalidateStartupSeed consumes the pre-send screen.
	InvalidateStartupSeed(sessionID string)
	// ConsumeThroughAbsolute marks output through absolute as seen.
	ConsumeThroughAbsolute(sessionID string, absolute int)
	// Wait runs one fresh-output wait against the Session buffer.
	Wait(ctx context.Context, sessionID string, request screen.WaitRequest) (screen.WaitResult, error)
	// GetText reads the current screen, with an inclusive row window.
	GetText(sessionID string, startRow, endRow int) (screen.Text, error)
	// CloseSession settles pending waits and forgets the Session buffer.
	CloseSession(sessionID string)
}

func (r *Runtime) screenHost() (ScreenHost, bool) {
	host, ok := r.host.(ScreenHost)
	return host, ok
}

// screenCall answers one worker screen request. Wait results travel back as a
// JSON string so the engine prelude can parse the value without a new frame
// type; the same is true for getText and its refreshed screen metrics.
func (r *Runtime) screenCall(run *Run, method string, params json.RawMessage) (any, error) {
	host, ok := r.screenHost()
	if !ok {
		return nil, fmt.Errorf("nct: screen operations are unavailable")
	}
	params, err := screenParams(method, params)
	if err != nil {
		return nil, err
	}
	if method == "screen.getText" {
		return getTextCall(host, run, params)
	}
	request, err := decodeWaitRequest(method, params)
	if err != nil {
		return nil, err
	}
	result, err := host.Wait(r.runContext(run), run.SessionID, request)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"value": result.Value,
		"index": result.Index,
	})
	if err != nil {
		return nil, err
	}
	return string(payload), nil
}

func (r *Runtime) runContext(run *Run) context.Context {
	r.mu.Lock()
	ctx := run.ctx
	r.mu.Unlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// screenParams unwraps the worker's generic {"value":"..."} host-call frame.
// The engine sends structured screen arguments as a JSON string through that
// string channel, so the app parses the nested JSON here.
func screenParams(method string, params json.RawMessage) (json.RawMessage, error) {
	var wrapper struct {
		Value *string `json:"value"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &wrapper); err != nil {
			return nil, fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
	}
	if wrapper.Value == nil {
		return nil, fmt.Errorf("nct: %s requires arguments", method)
	}
	value := strings.TrimSpace(*wrapper.Value)
	if value == "" {
		return json.RawMessage("{}"), nil
	}
	if !json.Valid([]byte(value)) {
		return nil, fmt.Errorf("nct: invalid %s params", method)
	}
	return json.RawMessage(value), nil
}

func getTextCall(host ScreenHost, run *Run, params json.RawMessage) (any, error) {
	var request struct {
		StartRow *float64 `json:"startRow"`
		EndRow   *float64 `json:"endRow"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &request); err != nil {
			return nil, fmt.Errorf("nct: invalid screen.getText params: %w", err)
		}
	}
	startRow := 0
	if request.StartRow != nil {
		startRow = int(*request.StartRow)
	}
	endRow := -1
	if request.EndRow != nil {
		endRow = int(*request.EndRow)
	}
	text, err := host.GetText(run.SessionID, startRow, endRow)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"text":       text.Text,
		"rows":       text.Rows,
		"cols":       text.Cols,
		"currentRow": text.CurrentRow,
	})
	if err != nil {
		return nil, err
	}
	return string(payload), nil
}

type wirePattern struct {
	Type   string `json:"type"`
	Value  string `json:"value"`
	Source string `json:"source"`
	Flags  string `json:"flags"`
}

type waitWireRequest struct {
	Pattern   *wirePattern  `json:"pattern"`
	Patterns  []wirePattern `json:"patterns"`
	TimeoutMs *float64      `json:"timeoutMs"`
}

func decodeWaitRequest(method string, params json.RawMessage) (screen.WaitRequest, error) {
	var wire waitWireRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &wire); err != nil {
			return screen.WaitRequest{}, fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
	}
	request := screen.WaitRequest{Timeout: 30 * time.Second}
	if wire.TimeoutMs != nil {
		milliseconds := *wire.TimeoutMs
		if milliseconds < 0 {
			milliseconds = 0
		}
		request.Timeout = time.Duration(milliseconds) * time.Millisecond
	}
	switch method {
	case "screen.waitFor":
		if wire.Pattern == nil {
			return screen.WaitRequest{}, fmt.Errorf("nct: screen.waitFor requires a pattern")
		}
		pattern, err := waitForPattern(*wire.Pattern)
		if err != nil {
			return screen.WaitRequest{}, err
		}
		request.Kind = screen.WaitFor
		request.Pattern = pattern
		request.Label = patternLabel(pattern)
	case "screen.waitForText":
		if wire.Pattern == nil || wire.Pattern.Type != "string" {
			return screen.WaitRequest{}, fmt.Errorf("nct: waitForText pattern must be a string")
		}
		request.Kind = screen.WaitForText
		request.Pattern = screen.Pattern{Mode: screen.MatchLiteralEnd, Source: wire.Pattern.Value}
		request.Label = wire.Pattern.Value
	case "screen.waitForRegex":
		if wire.Pattern == nil {
			return screen.WaitRequest{}, fmt.Errorf("nct: screen.waitForRegex requires a pattern")
		}
		pattern, err := regexPattern(*wire.Pattern)
		if err != nil {
			return screen.WaitRequest{}, err
		}
		request.Kind = screen.WaitForRegex
		request.Pattern = pattern
		request.Label = pattern.Source
	case "screen.waitForAny":
		if len(wire.Patterns) == 0 {
			return screen.WaitRequest{}, fmt.Errorf("nct: waitForAny requires a non-empty patterns array")
		}
		patterns := make([]screen.Pattern, len(wire.Patterns))
		labels := make([]string, len(wire.Patterns))
		for index, wire := range wire.Patterns {
			pattern, err := anyPattern(wire)
			if err != nil {
				return screen.WaitRequest{}, err
			}
			patterns[index] = pattern
			labels[index] = patternLabel(pattern)
		}
		request.Kind = screen.WaitForAny
		request.Patterns = patterns
		request.Label = strings.Join(labels, " | ")
	case "screen.waitForPrompt":
		request.Kind = screen.WaitForPrompt
		request.Label = "shell prompt"
		if wire.TimeoutMs == nil {
			request.Timeout = 60 * time.Second
		}
	default:
		return screen.WaitRequest{}, fmt.Errorf("nct: method %q is not a wait", method)
	}
	return request, nil
}

// waitForPattern mirrors compilePattern: a RegExp object is a regex and uses
// start-based freshness; a string is literal unless it is /regex/flags.
func waitForPattern(wire wirePattern) (screen.Pattern, error) {
	if wire.Type == "regex" {
		return screen.Pattern{Mode: screen.MatchRegexStart, Source: wire.Source, Flags: wire.Flags}, nil
	}
	if source, flags, ok := parseSlashPattern(wire.Value); ok {
		return screen.Pattern{Mode: screen.MatchRegexEnd, Source: source, Flags: flags}, nil
	}
	return screen.Pattern{Mode: screen.MatchLiteralEnd, Source: wire.Value}, nil
}

// regexPattern mirrors compileRegexPattern: a string pattern gets dotAll.
func regexPattern(wire wirePattern) (screen.Pattern, error) {
	if wire.Type == "regex" {
		return screen.Pattern{Mode: screen.MatchRegexStart, Source: wire.Source, Flags: wire.Flags}, nil
	}
	if source, flags, ok := parseSlashPattern(wire.Value); ok {
		return screen.Pattern{Mode: screen.MatchRegexStart, Source: source, Flags: dotAll(flags)}, nil
	}
	return screen.Pattern{Mode: screen.MatchRegexStart, Source: wire.Value, Flags: "s"}, nil
}

// anyPattern is the compilePattern path waitForAny uses for every element.
func anyPattern(wire wirePattern) (screen.Pattern, error) {
	if wire.Type == "regex" {
		return screen.Pattern{Mode: screen.MatchRegexEnd, Source: wire.Source, Flags: wire.Flags}, nil
	}
	if source, flags, ok := parseSlashPattern(wire.Value); ok {
		return screen.Pattern{Mode: screen.MatchRegexEnd, Source: source, Flags: flags}, nil
	}
	return screen.Pattern{Mode: screen.MatchLiteralEnd, Source: wire.Value}, nil
}

// parseSlashPattern reads the upstream /source/flags string form. The source
// may contain slashes; the last slash whose suffix is all flag characters
// terminates it.
func parseSlashPattern(value string) (string, string, bool) {
	if len(value) < 3 || value[0] != '/' {
		return "", "", false
	}
	index := strings.LastIndexByte(value, '/')
	if index <= 0 {
		return "", "", false
	}
	for _, flag := range value[index+1:] {
		if !strings.ContainsRune("gimsuy", flag) {
			return "", "", false
		}
	}
	return value[1:index], value[index+1:], true
}

func dotAll(flags string) string {
	if strings.ContainsRune(flags, 's') {
		return flags
	}
	return flags + "s"
}

func patternLabel(pattern screen.Pattern) string {
	if pattern.Mode == screen.MatchLiteralEnd {
		return pattern.Source
	}
	return pattern.Source
}
