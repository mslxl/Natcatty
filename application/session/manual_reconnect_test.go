package session

import (
	"context"
	"testing"
	"time"

	"github.com/mslxl/natcatty/domain/model"
)

// TestConnectHookReportsManualAndAutomaticReconnects proves the onConnect
// trigger signal: the initial open and a user-requested Reconnect are
// reported, and only the latter is manual. An automatic retry after a
// transport error clears the manual marker.
func TestConnectHookReportsManualAndAutomaticReconnects(t *testing.T) {
	first := newScriptedTransport()
	second := newScriptedTransport()
	third := newScriptedTransport()
	factory := &scriptedFactory{transports: []*scriptedTransport{first, second, third}}
	events := make(chan ConnectEvent, 16)
	service := NewService(factory,
		WithIDGenerator(func() model.SessionID { return "session-reconnect" }),
		WithConnectHook(func(event ConnectEvent) { events <- event }))
	t.Cleanup(service.CloseAll)

	session, err := service.Open(context.Background(), StartSpec{
		Kind: KindSSH, HostID: "host-1",
		Reconnect: &ReconnectPolicy{Delay: 50 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	initial := awaitConnectEvent(t, events)
	if initial.SessionID != session.ID() || initial.HostID != "host-1" || initial.ManualReconnect {
		t.Fatalf("initial connect event = %#v", initial)
	}

	if !session.ReconnectNow() {
		t.Fatal("ReconnectNow was refused")
	}
	if manual := awaitConnectEvent(t, events); !manual.ManualReconnect {
		t.Fatal("manual reconnect event was not marked manual")
	}

	// A dropped replacement transport is retried automatically, so the next
	// activation is not a fresh user action.
	second.fail(End{Reason: EndReasonError})
	if automatic := awaitConnectEvent(t, events); automatic.ManualReconnect {
		t.Fatal("automatic reconnect event was marked manual")
	}
}

func awaitConnectEvent(t *testing.T, events <-chan ConnectEvent) ConnectEvent {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a connect event")
		return ConnectEvent{}
	}
}
