//go:build !ios && !android

package app

import (
	"context"
	"testing"
	"time"

	appmcp "github.com/mslxl/natcatty/application/mcp"
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	nctruntime "github.com/mslxl/natcatty/internal/nct/runtime"
)

type fakeOutputTriggerClock struct {
	now    time.Time
	timers []*fakeOutputTriggerTimer
}

func newFakeOutputTriggerClock() *fakeOutputTriggerClock {
	return &fakeOutputTriggerClock{now: time.Unix(5000, 0)}
}

func (c *fakeOutputTriggerClock) Now() time.Time { return c.now }

func (c *fakeOutputTriggerClock) AfterFunc(d time.Duration, fn func()) outputTriggerTimer {
	timer := &fakeOutputTriggerTimer{fire: fn, due: c.now.Add(d)}
	c.timers = append(c.timers, timer)
	return timer
}

// Advance moves the fake clock and fires every timer whose deadline has
// arrived. Timers scheduled by a fired callback wait for the next advance.
func (c *fakeOutputTriggerClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
	timers := c.timers
	c.timers = nil
	for _, timer := range timers {
		if !timer.stopped && !timer.due.After(c.now) {
			timer.fire()
			continue
		}
		c.timers = append(c.timers, timer)
	}
}

type fakeOutputTriggerTimer struct {
	fire    func()
	due     time.Time
	stopped bool
}

func (t *fakeOutputTriggerTimer) Stop() { t.stopped = true }

type fakeOutputTriggerVault struct {
	scripts []domainvault.Snippet
	hosts   []domainvault.Host
	err     error
}

func (v *fakeOutputTriggerVault) ListScripts(context.Context) ([]domainvault.Snippet, error) {
	return v.scripts, v.err
}

func (v *fakeOutputTriggerVault) List(context.Context) ([]domainvault.Host, error) {
	return v.hosts, v.err
}

type fakeOutputTriggerSessions struct {
	descriptions map[model.SessionID]appsession.SessionDescription
}

func (s *fakeOutputTriggerSessions) Describe(id model.SessionID) (appsession.SessionDescription, bool) {
	description, ok := s.descriptions[id]
	return description, ok
}

type fakeOutputTriggerRuntime struct {
	requests []nctruntime.SubmitRequest
	active   []nctruntime.Run
}

func (r *fakeOutputTriggerRuntime) Submit(_ context.Context,
	request nctruntime.SubmitRequest) (nctruntime.Run, error) {
	r.requests = append(r.requests, request)
	return nctruntime.Run{
		ID:        "run-" + request.ScriptID,
		ScriptID:  request.ScriptID,
		SessionID: request.SessionID,
		Status:    nctruntime.StatusRunning,
	}, nil
}

func (r *fakeOutputTriggerRuntime) Stop(string) error            { return nil }
func (r *fakeOutputTriggerRuntime) Pause(string) error           { return nil }
func (r *fakeOutputTriggerRuntime) Resume(string) error          { return nil }
func (r *fakeOutputTriggerRuntime) SessionClosed(string)         {}
func (r *fakeOutputTriggerRuntime) SessionOutput(string, []byte) {}

func (r *fakeOutputTriggerRuntime) Wait(_ context.Context, _ string) (nctruntime.Run, error) {
	return nctruntime.Run{}, nil
}

func (r *fakeOutputTriggerRuntime) Lookup(string) (nctruntime.Run, bool) {
	return nctruntime.Run{}, false
}

func (r *fakeOutputTriggerRuntime) Runs(string) []nctruntime.Run { return r.active }

func triggerTestScript(id, pattern string) domainvault.Snippet {
	return domainvault.Snippet{
		ID:              id,
		Label:           id,
		Command:         "nct.log('fired')",
		Kind:            domainvault.SnippetKindScript,
		Language:        domainvault.ScriptLanguageJavaScript,
		Trigger:         domainvault.ScriptTriggerOnOutput,
		TriggerPattern:  pattern,
		TargetsAllHosts: true,
	}
}

type triggerTestGraph struct {
	coordinator *outputTriggerCoordinator
	clock       *fakeOutputTriggerClock
	runtime     *fakeOutputTriggerRuntime
	vault       *fakeOutputTriggerVault
}

func newTriggerTestGraph(t *testing.T, scripts []domainvault.Snippet,
	mode appmcp.Mode) *triggerTestGraph {
	t.Helper()
	clock := newFakeOutputTriggerClock()
	runtime := &fakeOutputTriggerRuntime{}
	vault := &fakeOutputTriggerVault{
		scripts: scripts,
		hosts:   []domainvault.Host{{ID: "host-1", Group: "prod"}},
	}
	sessions := &fakeOutputTriggerSessions{descriptions: map[model.SessionID]appsession.SessionDescription{
		"session-1": {ID: "session-1", HostID: "host-1"},
	}}
	coordinator := newOutputTriggerCoordinator(context.Background(), sessions, vault,
		runtime, func() appmcp.Mode { return mode }, clock)
	return &triggerTestGraph{coordinator: coordinator, clock: clock, runtime: runtime, vault: vault}
}

func TestOutputTriggerLaunchesOncePerFreshMatch(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)

	graph.coordinator.ObserveOutput("session-1", []byte("READY\n"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("requests = %d; want one", len(graph.runtime.requests))
	}
	request := graph.runtime.requests[0]
	if request.ScriptID != "script-1" || request.SessionID != "session-1" ||
		request.HostID != "host-1" || request.ScriptLabel != "script-1" ||
		request.Source == "" || request.Language != "javascript" {
		t.Fatalf("request = %#v", request)
	}

	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("a second deferral re-fired: requests = %d", len(graph.runtime.requests))
	}

	graph.coordinator.ObserveOutput("session-1", []byte("READY\n"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 2 {
		t.Fatalf("fresh occurrence requests = %d; want two", len(graph.runtime.requests))
	}
}

func TestOutputTriggerDefersScanning(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)

	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	if len(graph.runtime.requests) != 0 {
		t.Fatal("scanning happened inline rather than after the deferral")
	}
	graph.clock.Advance(outputTriggerDefer - time.Millisecond)
	if len(graph.runtime.requests) != 0 {
		t.Fatal("the deferral fired early")
	}
	graph.clock.Advance(time.Millisecond)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("requests after deferral = %d; want one", len(graph.runtime.requests))
	}
}

func TestOutputTriggerStripsLocalKeystrokeEcho(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)

	graph.coordinator.NoteInput("session-1", []byte("READY\r"))
	graph.coordinator.ObserveOutput("session-1", []byte("READY\r\n"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 0 {
		t.Fatalf("keystroke echo launched %d runs", len(graph.runtime.requests))
	}

	graph.coordinator.ObserveOutput("session-1", []byte("READY\n"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("server output requests = %d; want one", len(graph.runtime.requests))
	}
}

func TestOutputTriggerSuppressesAlternateScreen(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)

	graph.coordinator.ObserveOutput("session-1", []byte("\x1b[?1049hREADY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 0 {
		t.Fatalf("alternate-screen output launched %d runs", len(graph.runtime.requests))
	}

	graph.coordinator.ObserveOutput("session-1", []byte("\x1b[?1049l"))
	graph.clock.Advance(outputTriggerDefer)
	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("post-exit requests = %d; want one", len(graph.runtime.requests))
	}
}

func TestOutputTriggerSkipsWhileRunActive(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)
	graph.runtime.active = []nctruntime.Run{{ID: "manual", Status: nctruntime.StatusRunning}}

	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 0 {
		t.Fatalf("an active run did not suppress the trigger: %d", len(graph.runtime.requests))
	}

	graph.runtime.active = nil
	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("after the run ended requests = %d; want one", len(graph.runtime.requests))
	}
}

func TestOutputTriggerLaunchesAtMostOnePerBurst(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)

	graph.coordinator.ObserveOutput("session-1", []byte("READY READY READY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 1 {
		t.Fatalf("repeated matches launched %d runs; want one", len(graph.runtime.requests))
	}
}

func TestOutputTriggerRespectsHostScope(t *testing.T) {
	other := triggerTestScript("script-others", "READY")
	other.TargetsAllHosts = false
	other.Targets = []model.HostID{"host-2"}
	graph := newTriggerTestGraph(t, []domainvault.Snippet{other}, appmcp.ModeConfirm)

	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 0 {
		t.Fatalf("out-of-scope script launched %d runs", len(graph.runtime.requests))
	}
}

func TestOutputTriggerIgnoresNonOutputScripts(t *testing.T) {
	manual := triggerTestScript("script-manual", "READY")
	manual.Trigger = domainvault.ScriptTriggerManual
	inConnect := triggerTestScript("script-connect", "READY")
	inConnect.Trigger = domainvault.ScriptTriggerOnConnect
	broken := triggerTestScript("script-broken", "[unclosed")
	python := triggerTestScript("script-python", "READY")
	python.Language = domainvault.ScriptLanguagePython

	graph := newTriggerTestGraph(t, []domainvault.Snippet{manual, inConnect, broken, python},
		appmcp.ModeConfirm)
	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 0 {
		t.Fatalf("non-onOutput scripts launched %d runs", len(graph.runtime.requests))
	}
}

func TestOutputTriggerUsesStoredPermissionMode(t *testing.T) {
	for _, test := range []struct {
		name     string
		mode     appmcp.Mode
		observer bool
	}{
		{name: "observer", mode: appmcp.ModeObserver, observer: true},
		{name: "confirm", mode: appmcp.ModeConfirm, observer: false},
		{name: "auto", mode: appmcp.ModeAuto, observer: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			graph := newTriggerTestGraph(t, []domainvault.Snippet{
				triggerTestScript("script-1", "READY"),
			}, test.mode)
			graph.coordinator.ObserveOutput("session-1", []byte("READY"))
			graph.clock.Advance(outputTriggerDefer)
			if len(graph.runtime.requests) != 1 {
				t.Fatalf("requests = %d; want one", len(graph.runtime.requests))
			}
			if got := graph.runtime.requests[0].Observer; got != test.observer {
				t.Fatalf("Observer = %v; want %v", got, test.observer)
			}
		})
	}
}

func TestOutputTriggerSessionClosedDropsState(t *testing.T) {
	graph := newTriggerTestGraph(t, []domainvault.Snippet{
		triggerTestScript("script-1", "READY"),
	}, appmcp.ModeConfirm)
	graph.coordinator.ObserveOutput("session-1", []byte("READY"))
	graph.coordinator.SessionClosed("session-1")
	graph.clock.Advance(outputTriggerDefer)
	if len(graph.runtime.requests) != 0 {
		t.Fatalf("closed Session still launched %d runs", len(graph.runtime.requests))
	}
}
