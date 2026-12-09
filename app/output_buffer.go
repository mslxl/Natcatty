//go:build !ios && !android

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	nctdialog "github.com/mslxl/natcatty/internal/nct/dialog"
	nctscreen "github.com/mslxl/natcatty/internal/nct/screen"
)

// scriptDialogPresenter is the native dialog surface the screen host shares
// with the runtime. The shell's ScriptDialogHost implements it; tests inject a
// fake.
type scriptDialogPresenter interface {
	ShowDialog(ctx context.Context, request nctdialog.Request) (nctdialog.Answer, error)
}

// scriptScreenHost is the app's implementation of the runtime's screen host:
// it owns one bounded output buffer per Session, feeds it from the Session's
// decoded output, and seeds it from the visible screen at run start. The
// buffer is independent of the terminal's scrollback.
//
// It embeds appScriptHost, so the same value also serves the ticket-09 Write
// capability.
type scriptScreenHost struct {
	appScriptHost
	screens *nctscreen.Manager
	dialogs scriptDialogPresenter

	mu            sync.Mutex
	subscriptions map[model.SessionID]func()
}

func newScriptScreenHost(sessions *appsession.Service,
	dialogs scriptDialogPresenter) *scriptScreenHost {
	host := &scriptScreenHost{
		appScriptHost: appScriptHost{sessions: sessions},
		dialogs:       dialogs,
		subscriptions: map[model.SessionID]func(){},
	}
	host.screens = nctscreen.NewManager(nil, host.waitTimeoutDialog)
	return host
}

// waitTimeoutDialog bridges a timed-out wait to the same native dialog host as
// nct.dialog. A missing host or window takes upstream's Abort default;
// dismissing the prompt fails the run with "Dialog cancelled".
func (h *scriptScreenHost) waitTimeoutDialog(ctx context.Context,
	label string, timeout time.Duration) (nctscreen.Action, error) {
	if h.dialogs == nil {
		return nctscreen.ActionAbort, nil
	}
	answer, err := h.dialogs.ShowDialog(ctx, nctdialog.Request{
		Kind:    nctdialog.KindWaitTimeout,
		Message: fmt.Sprintf("Timed out waiting for \"%s\" after %dms", label, timeout.Milliseconds()),
	})
	if errors.Is(err, nctdialog.ErrNoWindow) {
		return nctscreen.ActionAbort, nil
	}
	if err != nil {
		return nctscreen.ActionAbort, err
	}
	if answer.Canceled {
		return nctscreen.ActionAbort, errors.New(nctdialog.CancelledMessage)
	}
	switch answer.Text {
	case "retry":
		return nctscreen.ActionRetry, nil
	case "skip":
		return nctscreen.ActionSkip, nil
	default:
		return nctscreen.ActionAbort, nil
	}
}

// ShowDialog presents an nct.dialog request with a native desktop dialog. A
// host without a window reports ErrNoWindow, which the runtime turns into the
// upstream no-renderer defaults.
func (h *scriptScreenHost) ShowDialog(ctx context.Context,
	request nctdialog.Request) (nctdialog.Answer, error) {
	if h.dialogs == nil {
		return nctdialog.Answer{}, nctdialog.ErrNoWindow
	}
	return h.dialogs.ShowDialog(ctx, request)
}

// ensure subscribes once per Session. A placeholder keeps concurrent callers
// from installing two listeners; SubscribeOutput is cheap and does not
// consume the terminal stream.
func (h *scriptScreenHost) ensure(sessionID string) {
	if h.sessions == nil {
		return
	}
	id := model.SessionID(sessionID)
	h.mu.Lock()
	if _, exists := h.subscriptions[id]; exists {
		h.mu.Unlock()
		return
	}
	h.subscriptions[id] = func() {}
	h.mu.Unlock()

	unsubscribe, ok := h.sessions.SubscribeOutput(id, func(data []byte) {
		h.screens.Append(sessionID, data)
	})
	h.mu.Lock()
	if ok {
		h.subscriptions[id] = unsubscribe
	} else {
		delete(h.subscriptions, id)
	}
	h.mu.Unlock()
}

// BeginRun starts a run's screen state. The buffer keeps output captured
// since the subscription began; the visible viewport is layered on top as
// unconsumed seed, so login output already on screen stays waitable.
func (h *scriptScreenHost) BeginRun(sessionID string) (nctscreen.State, error) {
	h.ensure(sessionID)
	buffer := h.screens.Buffer(sessionID)
	syncStart := buffer.Text()
	snapshot, ok := h.screenSnapshot(sessionID)
	seedText, state := seedViewport(snapshot, ok)
	current := buffer.Text()
	trailing := ""
	if strings.HasPrefix(current, syncStart) {
		trailing = current[len(syncStart):]
	}
	buffer.Seed(seedText, trailing, syncStart)
	return state, nil
}

// OutputLength reports the buffer size before a sendLine write.
func (h *scriptScreenHost) OutputLength(sessionID string) int {
	return h.screens.Buffer(sessionID).Len()
}

// InvalidateStartupSeed consumes the pre-send screen.
func (h *scriptScreenHost) InvalidateStartupSeed(sessionID string) {
	h.screens.Buffer(sessionID).InvalidateStartupSeed()
}

// ConsumeThroughAbsolute consumes output up to a pre-send length.
func (h *scriptScreenHost) ConsumeThroughAbsolute(sessionID string, absolute int) {
	h.screens.Buffer(sessionID).ConsumeThroughAbsolute(absolute)
}

// Wait runs one wait against the Session buffer. The Manager owns the timeout
// seam and asks waitTimeoutDialog, which uses the same native dialog host as
// nct.dialog.
func (h *scriptScreenHost) Wait(ctx context.Context, sessionID string,
	request nctscreen.WaitRequest) (nctscreen.WaitResult, error) {
	return h.screens.Wait(ctx, sessionID, request)
}

// GetText reads the current replayable screen without consuming live output.
// When the replay is empty it falls back to the output buffer, matching the
// upstream getText fallback.
func (h *scriptScreenHost) GetText(sessionID string, startRow, endRow int) (nctscreen.Text, error) {
	snapshot, ok := h.screenSnapshot(sessionID)
	if !ok {
		return nctscreen.Text{
			Text: h.screens.Buffer(sessionID).Text(),
			Rows: 24, Cols: 80,
		}, nil
	}
	lines := appsession.TerminalLines(snapshot.Text)
	if len(lines) == 0 {
		return nctscreen.Text{
			Text: h.screens.Buffer(sessionID).Text(),
			Rows: snapshot.Rows, Cols: snapshot.Cols,
		}, nil
	}
	text := sliceScreenLines(lines, startRow, endRow)
	return nctscreen.Text{
		Text:       text,
		Rows:       snapshot.Rows,
		Cols:       snapshot.Cols,
		CurrentRow: len(lines) - 1,
	}, nil
}

// CloseSession settles pending waits and drops the Session's buffer.
func (h *scriptScreenHost) CloseSession(sessionID string) {
	id := model.SessionID(sessionID)
	h.mu.Lock()
	unsubscribe := h.subscriptions[id]
	delete(h.subscriptions, id)
	h.mu.Unlock()
	if unsubscribe != nil {
		unsubscribe()
	}
	h.screens.Remove(sessionID)
}

func (h *scriptScreenHost) screenSnapshot(sessionID string) (appsession.ScreenTextSnapshot, bool) {
	if h.sessions == nil {
		return appsession.ScreenTextSnapshot{}, false
	}
	return h.sessions.ScreenText(model.SessionID(sessionID))
}

// sliceScreenLines returns the inclusive row window, clamping to the screen and
// treating a negative endRow as "through the last row".
func sliceScreenLines(lines []string, startRow, endRow int) string {
	start := max(0, startRow)
	end := len(lines) - 1
	if endRow >= 0 && endRow < end {
		end = endRow
	}
	if start >= len(lines) || start > end {
		return ""
	}
	return strings.Join(lines[start:end+1], "\n")
}

// seedViewport turns a screen snapshot into the last visible rows, matching
// the original's viewport seeding rather than the whole scrollback.
func seedViewport(snapshot appsession.ScreenTextSnapshot, ok bool) (string, nctscreen.State) {
	if !ok {
		return "", nctscreen.State{Rows: 24, Cols: 80}
	}
	lines := appsession.TerminalLines(snapshot.Text)
	currentRow := 0
	if len(lines) > 0 {
		currentRow = len(lines) - 1
	}
	if snapshot.Rows > 0 && len(lines) > snapshot.Rows {
		lines = lines[len(lines)-snapshot.Rows:]
	}
	return strings.Join(lines, "\n"), nctscreen.State{
		Rows: snapshot.Rows, Cols: snapshot.Cols, CurrentRow: currentRow,
	}
}
