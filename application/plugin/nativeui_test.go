package plugin_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

func dispatchUI(t *testing.T, fixture *serviceFixture, method uint32, request []byte) []byte {
	t.Helper()
	return fixture.session.Dispatcher().Call(context.Background(),
		appplugin.AbiServiceCall(appplugin.ServiceUI, method, request))
}

func decodeUIStatus(t *testing.T, payload []byte) domainnativeui.StatusResponse {
	t.Helper()
	response, err := domainnativeui.DecodeStatus(payload)
	if err != nil {
		t.Fatalf("DecodeStatus: %v", err)
	}
	return response
}

// uiCounterTree builds the guest half of the sample counter view: a column
// with a status text, an input, and a button.
func uiCounterTree() domainnativeui.Batch {
	return domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops: []domainnativeui.Op{
			{Kind: domainnativeui.OpCreate, ID: 1, NodeKind: domainnativeui.NodeContainer},
			{Kind: domainnativeui.OpCreate, ID: 2, NodeKind: domainnativeui.NodeText},
			{Kind: domainnativeui.OpCreate, ID: 3, NodeKind: domainnativeui.NodeInput},
			{Kind: domainnativeui.OpCreate, ID: 4, NodeKind: domainnativeui.NodeButton},
			{Kind: domainnativeui.OpSetProp, Node: domainnativeui.IDFromNode(1), Prop: domainnativeui.PropLayout, Value: domainnativeui.IntValue(int64(domainnativeui.LayoutColumn))},
			{Kind: domainnativeui.OpSetText, Node: domainnativeui.IDFromNode(2), Text: "Count: 0"},
			{Kind: domainnativeui.OpSetProp, Node: domainnativeui.IDFromNode(3), Prop: domainnativeui.PropLabel, Value: domainnativeui.StringValue("Name")},
			{Kind: domainnativeui.OpSetProp, Node: domainnativeui.IDFromNode(4), Prop: domainnativeui.PropLabel, Value: domainnativeui.StringValue("Increment")},
			{Kind: domainnativeui.OpSetChildren, Node: domainnativeui.IDFromNode(1),
				Children: []domainnativeui.NodeRef{
					domainnativeui.IDFromNode(2),
					domainnativeui.IDFromNode(3),
					domainnativeui.IDFromNode(4),
				}},
		},
	}
}

func TestNativeUIServiceAppliesBatchesAndRejectsInvalidOnes(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})

	response := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	if response.Status != domainnativeui.StatusOK || response.Revision != 1 {
		t.Fatalf("apply = %+v", response)
	}
	if len(response.Created) != 4 {
		t.Fatalf("created = %+v", response.Created)
	}
	ui := fixture.session.NativeUI()
	if got := ui.Tree().Nodes[2].Text; got != "Count: 0" {
		t.Fatalf("text = %q", got)
	}
	var buttonHandle uint64
	var textHandle uint64
	for _, created := range response.Created {
		switch created.ID {
		case 4:
			buttonHandle = created.Handle
		case 2:
			textHandle = created.Handle
		}
	}

	// A batch that sets a text-only node's intrusive property is rejected and
	// leaves the previous tree and handles intact.
	invalid := domainnativeui.Batch{Ops: []domainnativeui.Op{
		{Kind: domainnativeui.OpSetText, Node: domainnativeui.HandleFromNode(textHandle), Text: "Count: 1"},
		{Kind: domainnativeui.OpSetProp, Node: domainnativeui.HandleFromNode(textHandle),
			Prop: domainnativeui.PropSelected, Value: domainnativeui.IntValue(1)},
	}}
	rejected := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(invalid)))
	if rejected.Status != domainnativeui.StatusInvalid {
		t.Fatalf("invalid batch status = %v", rejected.Status)
	}
	if ui.Revision() != 1 || ui.Tree().Nodes[2].Text != "Count: 0" {
		t.Fatalf("rejected batch changed the tree: revision %d text %q",
			ui.Revision(), ui.Tree().Nodes[2].Text)
	}

	// The button handle still works, and a fabricated handle is stale.
	valid := domainnativeui.Batch{Ops: []domainnativeui.Op{
		{Kind: domainnativeui.OpSetText, Node: domainnativeui.IDFromNode(2), Text: "Count: 1"},
	}}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(valid))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("second apply = %+v", got)
	}
	stale := domainnativeui.Batch{Ops: []domainnativeui.Op{
		{Kind: domainnativeui.OpSetProp, Node: domainnativeui.HandleFromNode(0x1deadbeef),
			Prop: domainnativeui.PropLabel, Value: domainnativeui.StringValue("x")},
	}}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(stale))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("stale apply = %+v", got)
	}

	// Destroying the button releases its node handle.
	destroy := domainnativeui.Batch{Ops: []domainnativeui.Op{
		{Kind: domainnativeui.OpDestroy, Node: domainnativeui.HandleFromNode(buttonHandle)},
	}}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(destroy))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("destroy = %+v", got)
	}
	if _, ok := ui.NodeHandle(4); ok {
		t.Fatal("destroyed node still has a live handle")
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(domainnativeui.Batch{Ops: []domainnativeui.Op{
			{Kind: domainnativeui.OpSetProp, Node: domainnativeui.HandleFromNode(buttonHandle),
				Prop: domainnativeui.PropLabel, Value: domainnativeui.StringValue("x")},
		}}))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("destroyed handle = %+v", got)
	}

	// The view-management methods are served; this fixture has no View host,
	// so a valid request reports unavailable, a malformed one is invalid, and
	// unknown method ids are invalid rather than silently accepted.
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodOpenView, nil)); got.Status != domainnativeui.StatusInvalid {
		t.Fatalf("malformed open_view = %+v", got)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodOpenView,
		domainnativeui.EncodeViewOpenRequest(domainnativeui.ViewOpenRequest{
			ViewID: "plugin.acme.view.counter", Placement: "pane",
		}))); got.Status != domainnativeui.StatusUnavailable {
		t.Fatalf("open_view without a host = %+v", got)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodAttach,
		domainnativeui.EncodeViewControlRequest("missing"))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("attach unknown handle = %+v", got)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture, 99, nil)); got.Status != domainnativeui.StatusInvalid {
		t.Fatalf("unknown method = %+v", got)
	}
}

func TestNativeUIDeniedWithoutThePermission(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	response := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	if response.Status != domainnativeui.StatusDenied {
		t.Fatalf("status = %v, want denied", response.Status)
	}
	if fixture.session.NativeUI().Tree().Len() != 0 {
		t.Fatal("a denied apply built a tree")
	}
	if len(fixture.audit.events) == 0 {
		t.Fatal("denial was not audited")
	}
}

func TestNativeUIListenersFilterCoalesceAndPoll(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	applied := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	ui := fixture.session.NativeUI()
	var inputHandle, textHandle uint64
	for _, created := range applied.Created {
		switch created.ID {
		case 3:
			inputHandle = created.Handle
		case 2:
			textHandle = created.Handle
		}
	}

	listen := func(node uint64, kind domainnativeui.EventKind) uint64 {
		t.Helper()
		payload := domainnativeui.EncodeListenRequest(domainnativeui.ListenRequest{
			Node: domainnativeui.HandleFromNode(node), Event: kind,
		})
		response, err := domainnativeui.DecodeListenResponse(
			dispatchUI(t, fixture, domainpluginabi.UiMethodListen, payload))
		if err != nil {
			t.Fatalf("DecodeListenResponse: %v", err)
		}
		if response.Status != domainnativeui.StatusOK {
			t.Fatalf("listen = %+v", response)
		}
		return response.Listener
	}
	inputListener := listen(inputHandle, domainnativeui.EventInput)
	listen(textHandle, domainnativeui.EventClick)

	if !ui.EnqueueNode(3, domainnativeui.Event{Kind: domainnativeui.EventInput, Text: "a"}) {
		t.Fatal("input event was not queued")
	}
	if !ui.EnqueueNode(3, domainnativeui.Event{Kind: domainnativeui.EventInput, Text: "ab"}) {
		t.Fatal("coalesced input event was not queued")
	}
	// No listener for this node and kind: the host drops it immediately.
	if ui.EnqueueNode(3, domainnativeui.Event{Kind: domainnativeui.EventHover}) {
		t.Fatal("event without a listener was queued")
	}
	if !ui.EnqueueNode(2, domainnativeui.Event{Kind: domainnativeui.EventClick}) {
		t.Fatal("click event was not queued")
	}

	events, err := domainnativeui.DecodePollResponse(
		dispatchUI(t, fixture, domainpluginabi.UiMethodPoll, domainnativeui.EncodePollRequest(0)))
	if err != nil {
		t.Fatalf("DecodePollResponse: %v", err)
	}
	if events.Status != domainnativeui.StatusOK || len(events.Events) != 2 {
		t.Fatalf("poll = %+v", events)
	}
	if events.Events[0].Kind != domainnativeui.EventInput || events.Events[0].Text != "ab" {
		t.Fatalf("coalesced event = %+v", events.Events[0])
	}
	if events.Events[0].Node != domainnativeui.HandleFromNode(inputHandle) {
		t.Fatalf("event node = %#x, want input handle %#x", uint64(events.Events[0].Node), inputHandle)
	}
	if events.Events[1].Kind != domainnativeui.EventClick ||
		events.Events[1].Node != domainnativeui.HandleFromNode(textHandle) {
		t.Fatalf("second event = %+v", events.Events[1])
	}

	// Unlisten releases the handle; a second unlisten is stale.
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodUnlisten, domainnativeui.EncodeUnlistenRequest(inputListener))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("unlisten = %+v", got)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodUnlisten, domainnativeui.EncodeUnlistenRequest(inputListener))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("second unlisten = %+v", got)
	}
}

// A drag, drop, or resize event names the other node in Related, and the guest
// only ever sees a generation-tagged handle there, never a raw guest id.
func TestNativeUIEventRelatedNodeIsAGenerationTaggedHandle(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	applied := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	ui := fixture.session.NativeUI()
	handles := make(map[domainnativeui.NodeID]uint64)
	for _, created := range applied.Created {
		handles[created.ID] = created.Handle
	}
	listenPayload := domainnativeui.EncodeListenRequest(domainnativeui.ListenRequest{
		Node:  domainnativeui.HandleFromNode(handles[3]),
		Event: domainnativeui.EventDrop,
	})
	listen, err := domainnativeui.DecodeListenResponse(
		dispatchUI(t, fixture, domainpluginabi.UiMethodListen, listenPayload))
	if err != nil {
		t.Fatalf("DecodeListenResponse: %v", err)
	}
	if listen.Status != domainnativeui.StatusOK {
		t.Fatalf("listen = %+v", listen)
	}

	// A raw guest id, a live handle, and a missing node are all normalized.
	for _, related := range []domainnativeui.NodeRef{
		domainnativeui.IDFromNode(2),
		domainnativeui.HandleFromNode(handles[2]),
		domainnativeui.IDFromNode(99),
	} {
		if !ui.EnqueueNode(3, domainnativeui.Event{Kind: domainnativeui.EventDrop, Related: related}) {
			t.Fatalf("drop with related %#x was not queued", uint64(related))
		}
	}
	events, err := domainnativeui.DecodePollResponse(
		dispatchUI(t, fixture, domainpluginabi.UiMethodPoll, domainnativeui.EncodePollRequest(0)))
	if err != nil {
		t.Fatalf("DecodePollResponse: %v", err)
	}
	if events.Status != domainnativeui.StatusOK || len(events.Events) != 3 {
		t.Fatalf("poll = %+v", events)
	}
	want := domainnativeui.HandleFromNode(handles[2])
	for i, event := range events.Events {
		if event.Kind != domainnativeui.EventDrop {
			t.Fatalf("event %d = %+v", i, event)
		}
		if i < 2 && event.Related != want {
			t.Fatalf("event %d related = %#x, want %#x", i, uint64(event.Related), uint64(want))
		}
		if i == 2 && event.Related != 0 {
			t.Fatalf("drop from a missing node related = %#x, want zero", uint64(event.Related))
		}
	}
}

func TestNativeUIPollDrainsLargeEventsAcrossBoundedResponses(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	ui := fixture.session.NativeUI()
	if _, err := ui.Listen(0, domainnativeui.EventWebview); err != nil {
		t.Fatalf("listen for webview events: %v", err)
	}

	const eventCount = 5
	texts := make([]string, eventCount)
	for i := range texts {
		texts[i] = strings.Repeat(string(rune('a'+i)), 60<<10)
		if !ui.Enqueue(domainnativeui.Event{Kind: domainnativeui.EventWebview, Text: texts[i]}) {
			t.Fatalf("webview event %d was not queued", i)
		}
	}

	var delivered []domainnativeui.Event
	polls := 0
	for len(delivered) < eventCount {
		polls++
		if polls > eventCount {
			t.Fatalf("poll made no progress: %d events delivered", len(delivered))
		}
		payload := dispatchUI(t, fixture, domainpluginabi.UiMethodPoll,
			domainnativeui.EncodePollRequest(0))
		if len(payload) > domainnativeui.PollResponseBudgetBytes {
			t.Fatalf("poll %d response is %d bytes, budget is %d", polls, len(payload),
				domainnativeui.PollResponseBudgetBytes)
		}
		response, err := domainnativeui.DecodePollResponse(payload)
		if err != nil {
			t.Fatalf("DecodePollResponse: %v", err)
		}
		if response.Status != domainnativeui.StatusOK || len(response.Events) == 0 {
			t.Fatalf("poll %d = %+v", polls, response)
		}
		delivered = append(delivered, response.Events...)
	}
	if polls < 2 {
		t.Fatalf("five 60 KiB events drained in %d poll, want several", polls)
	}
	if len(delivered) != eventCount {
		t.Fatalf("delivered %d events, want %d", len(delivered), eventCount)
	}
	for i, event := range delivered {
		if event.Kind != domainnativeui.EventWebview || event.Text != texts[i] {
			t.Fatalf("event %d = kind %v text %d bytes, want kind webview text %d bytes",
				i, event.Kind, len(event.Text), len(texts[i]))
		}
	}
	if ui.PendingEvents() != 0 {
		t.Fatalf("%d events still pending", ui.PendingEvents())
	}
	empty, err := domainnativeui.DecodePollResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodPoll, domainnativeui.EncodePollRequest(0)))
	if err != nil || empty.Status != domainnativeui.StatusOK || len(empty.Events) != 0 {
		t.Fatalf("final poll = %+v, %v", empty, err)
	}
}

func TestNativeUIPollReturns1024TinyEventsInOneResponse(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	ui := fixture.session.NativeUI()
	if _, err := ui.Listen(0, domainnativeui.EventWebview); err != nil {
		t.Fatalf("listen for webview events: %v", err)
	}
	for i := 0; i < domainnativeui.MaxQueuedEvents; i++ {
		if !ui.Enqueue(domainnativeui.Event{
			Kind: domainnativeui.EventWebview, Text: string(rune('a' + i%26)),
		}) {
			t.Fatalf("webview event %d was not queued", i)
		}
	}
	payload := dispatchUI(t, fixture, domainpluginabi.UiMethodPoll,
		domainnativeui.EncodePollRequest(0))
	if len(payload) > domainnativeui.PollResponseBudgetBytes {
		t.Fatalf("poll response is %d bytes, budget is %d", len(payload),
			domainnativeui.PollResponseBudgetBytes)
	}
	response, err := domainnativeui.DecodePollResponse(payload)
	if err != nil {
		t.Fatalf("DecodePollResponse: %v", err)
	}
	if response.Status != domainnativeui.StatusOK ||
		len(response.Events) != domainnativeui.MaxQueuedEvents {
		t.Fatalf("poll returned status %v and %d events, want %d",
			response.Status, len(response.Events), domainnativeui.MaxQueuedEvents)
	}
	for i, event := range response.Events {
		if event.Kind != domainnativeui.EventWebview || event.Text != string(rune('a'+i%26)) {
			t.Fatalf("event %d = %+v", i, event)
		}
	}
	if ui.PendingEvents() != 0 {
		t.Fatalf("%d events still pending", ui.PendingEvents())
	}
}

func TestNativeUIPollReturnsATypedLimitWithoutDrainingAnOversizedEvent(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	ui := fixture.session.NativeUI()
	if _, err := ui.Listen(0, domainnativeui.EventWebview); err != nil {
		t.Fatalf("listen for webview events: %v", err)
	}
	if !ui.Enqueue(domainnativeui.Event{
		Kind: domainnativeui.EventWebview, Text: strings.Repeat("x", domainnativeui.MaxPollResponseBytes),
	}) {
		t.Fatal("oversized webview event was not queued")
	}
	response, err := domainnativeui.DecodePollResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodPoll, domainnativeui.EncodePollRequest(0)))
	if err != nil {
		t.Fatalf("DecodePollResponse: %v", err)
	}
	if response.Status != domainnativeui.StatusLimit || len(response.Events) != 0 {
		t.Fatalf("poll = %+v, want a typed limit with no events", response)
	}
	if ui.PendingEvents() != 1 {
		t.Fatalf("%d events pending, want the oversized event preserved", ui.PendingEvents())
	}
}

func TestNativeUIFocusKeyboardAndEnvironment(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	applied := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	ui := fixture.session.NativeUI()
	var inputHandle, buttonHandle uint64
	for _, created := range applied.Created {
		switch created.ID {
		case 3:
			inputHandle = created.Handle
		case 4:
			buttonHandle = created.Handle
		}
	}
	for _, registration := range []struct {
		node uint64
		kind domainnativeui.EventKind
	}{
		{inputHandle, domainnativeui.EventFocus},
		{inputHandle, domainnativeui.EventBlur},
		{inputHandle, domainnativeui.EventKeyDown},
		{buttonHandle, domainnativeui.EventFocus},
	} {
		payload := domainnativeui.EncodeListenRequest(domainnativeui.ListenRequest{
			Node: domainnativeui.HandleFromNode(registration.node), Event: registration.kind,
		})
		response, err := domainnativeui.DecodeListenResponse(
			dispatchUI(t, fixture, domainpluginabi.UiMethodListen, payload))
		if err != nil || response.Status != domainnativeui.StatusOK {
			t.Fatalf("listen = %+v, %v", response, err)
		}
	}

	if order := ui.FocusOrder(); len(order) != 2 || order[0] != 3 || order[1] != 4 {
		t.Fatalf("focus order = %v", order)
	}
	if !ui.SetFocus(3) {
		t.Fatal("SetFocus(input) failed")
	}
	if ui.Focus() != 3 {
		t.Fatalf("focus = %d", ui.Focus())
	}

	ui.SetEnvironment(appplugin.UIEnvironment{
		Locale: "en-US", Direction: appplugin.UIDirectionLTR,
		Shortcuts: []domainnativeui.Shortcut{{Mods: domainnativeui.ModMeta, Key: domainnativeui.KeyS, Command: "save"}},
	})
	if command, delivered := ui.Key(domainnativeui.ModMeta, domainnativeui.KeyS, true); command != "save" || delivered {
		t.Fatalf("host shortcut route = %q delivered=%v", command, delivered)
	}
	if command, delivered := ui.Key(0, domainnativeui.KeyA, true); command != "" || !delivered {
		t.Fatalf("plain key route = %q delivered=%v", command, delivered)
	}

	// A node that captures keys keeps them even for a host shortcut.
	if _, err := ui.Apply(domainnativeui.Batch{Ops: []domainnativeui.Op{
		{Kind: domainnativeui.OpSetProp, Node: domainnativeui.HandleFromNode(inputHandle),
			Prop: domainnativeui.PropKeyCapture, Value: domainnativeui.BoolValue(true)},
	}}); err != nil {
		t.Fatalf("set key capture: %v", err)
	}
	if command, delivered := ui.Key(domainnativeui.ModMeta, domainnativeui.KeyS, true); command != "" || !delivered {
		t.Fatalf("captured shortcut = %q delivered=%v", command, delivered)
	}

	// Focus traversal queues blur and focus for registered listeners.
	if !ui.SetFocus(4) {
		t.Fatal("SetFocus(button) failed")
	}
	events, err := domainnativeui.DecodePollResponse(
		dispatchUI(t, fixture, domainpluginabi.UiMethodPoll, domainnativeui.EncodePollRequest(0)))
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	kinds := make([]domainnativeui.EventKind, 0, len(events.Events))
	for _, event := range events.Events {
		kinds = append(kinds, event.Kind)
	}
	want := []domainnativeui.EventKind{
		domainnativeui.EventFocus,
		domainnativeui.EventKeyDown,
		domainnativeui.EventKeyDown,
		domainnativeui.EventBlur,
		domainnativeui.EventFocus,
	}
	if len(kinds) != len(want) {
		t.Fatalf("event kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("event kinds = %v, want %v", kinds, want)
		}
	}
}

func TestNativeUIUnloadAndRevocationClearTheHandleTable(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits())
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	applied := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	ui := fixture.session.NativeUI()
	inputHandle := uint64(0)
	for _, created := range applied.Created {
		if created.ID == 3 {
			inputHandle = created.Handle
		}
	}
	if _, ok := ui.NodeHandle(3); !ok {
		t.Fatal("node handle was not issued")
	}

	// Revoking the permission advances the epoch and closes the view.
	fixture.authority.Revoke(appplugin.SubjectForRef(fixture.ref), domainplugin.PermissionUINative)
	if !ui.Closed() {
		t.Fatal("revocation did not close the native ui session")
	}
	if _, ok := ui.NodeHandle(3); ok {
		t.Fatal("revoked view kept a node handle")
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(domainnativeui.Batch{Ops: []domainnativeui.Op{
			{Kind: domainnativeui.OpSetText, Node: domainnativeui.HandleFromNode(inputHandle), Text: "x"},
		}}))); got.Status != domainnativeui.StatusDenied {
		t.Fatalf("apply after revocation = %+v", got)
	}

	// A fresh session unloads cleanly as well.
	fresh := newServiceFixture(t, defaultServiceLimits())
	fresh.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	decodeUIStatus(t, dispatchUI(t, fresh,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree())))
	freshSession := fresh.session.NativeUI()
	fresh.host.Close(fresh.fiber)
	if !freshSession.Closed() {
		t.Fatal("host Close did not close the native ui session")
	}
	if freshSession.Tree() != nil {
		t.Fatal("closed session kept a tree")
	}
}

// fakeViewHost records the shell View port calls and issues stable handles.
type fakeViewHost struct {
	opens        []appplugin.ViewOpenRequest
	openCallers  []appplugin.PluginRef
	displayed    []string
	displayCalls []appplugin.PluginRef
	closed       []string
	closeCallers []appplugin.PluginRef
	focused      []string
	focusCallers []appplugin.PluginRef
	openErr      error
	closeErr     error
	focusErr     error
	// states is the per-instance restore state the fake shell keeps.
	states      map[string][]byte
	stateReads  []string
	stateWrites []fakeViewStateWrite
	stateErr    error
}

// fakeViewStateWrite is one recorded ui.state_write call.
type fakeViewStateWrite struct {
	handle string
	state  []byte
}

func (h *fakeViewHost) ViewState(caller appplugin.PluginRef, instanceID string) ([]byte, error) {
	h.stateReads = append(h.stateReads, instanceID)
	if h.stateErr != nil {
		return nil, h.stateErr
	}
	return append([]byte(nil), h.states[instanceID]...), nil
}

func (h *fakeViewHost) SetViewState(caller appplugin.PluginRef,
	instanceID string, state []byte) error {
	h.stateWrites = append(h.stateWrites, fakeViewStateWrite{
		handle: instanceID, state: append([]byte(nil), state...),
	})
	if h.stateErr != nil {
		return h.stateErr
	}
	if h.states == nil {
		h.states = map[string][]byte{}
	}
	h.states[instanceID] = append([]byte(nil), state...)
	return nil
}

func (h *fakeViewHost) OpenView(caller appplugin.PluginRef,
	request appplugin.ViewOpenRequest) (appplugin.ViewContext, error) {
	h.opens = append(h.opens, request)
	h.openCallers = append(h.openCallers, caller)
	if h.openErr != nil {
		return appplugin.ViewContext{}, h.openErr
	}
	handle := request.InstanceID
	if handle == "" {
		handle = "view-" + string(rune('0'+len(h.opens)))
	}
	return appplugin.ViewContext{
		Handle: handle, Kind: domainplugin.ViewContextHost,
		ContextKey: "host-1", HostID: "host-1", HostLabel: "Host One",
	}, nil
}

func (h *fakeViewHost) ViewDisplay(caller appplugin.PluginRef,
	instanceID string) (appplugin.ViewContext, error) {
	h.displayed = append(h.displayed, instanceID)
	h.displayCalls = append(h.displayCalls, caller)
	return appplugin.ViewContext{
		Handle: instanceID, Kind: domainplugin.ViewContextHost,
		ContextKey: "host-1", HostID: "host-1", HostLabel: "Host One",
	}, nil
}

func (h *fakeViewHost) CloseView(caller appplugin.PluginRef, instanceID string) error {
	h.closed = append(h.closed, instanceID)
	h.closeCallers = append(h.closeCallers, caller)
	return h.closeErr
}

func (h *fakeViewHost) FocusView(caller appplugin.PluginRef, instanceID string) error {
	h.focused = append(h.focused, instanceID)
	h.focusCallers = append(h.focusCallers, caller)
	return h.focusErr
}

func newViewSessionFixture(t *testing.T) (*serviceFixture, *fakeViewHost) {
	t.Helper()
	viewHost := &fakeViewHost{}
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.ViewHost = viewHost
	})
	fixture.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	return fixture, viewHost
}

func openUIView(t *testing.T, fixture *serviceFixture, method uint32,
	request domainnativeui.ViewOpenRequest) domainnativeui.ViewResponse {
	t.Helper()
	response, err := domainnativeui.DecodeViewResponse(
		dispatchUI(t, fixture, method, domainnativeui.EncodeViewOpenRequest(request)))
	if err != nil {
		t.Fatalf("DecodeViewResponse: %v", err)
	}
	return response
}

// openUIViewStatus reads the binary status envelope a failed open or restore
// returns instead of a ViewResponse.
func openUIViewStatus(t *testing.T, fixture *serviceFixture, method uint32,
	request domainnativeui.ViewOpenRequest) domainnativeui.Status {
	t.Helper()
	return decodeUIStatus(t, dispatchUI(t, fixture, method,
		domainnativeui.EncodeViewOpenRequest(request))).Status
}

// secondViewTree is a two-node tree applied to a second instance session.
func secondViewTree() domainnativeui.Batch {
	return domainnativeui.Batch{
		Root: domainnativeui.IDFromNode(1),
		Ops: []domainnativeui.Op{
			{Kind: domainnativeui.OpCreate, ID: 1, NodeKind: domainnativeui.NodeContainer},
			{Kind: domainnativeui.OpCreate, ID: 2, NodeKind: domainnativeui.NodeText},
			{Kind: domainnativeui.OpSetText, Node: domainnativeui.IDFromNode(2), Text: "second"},
			{Kind: domainnativeui.OpSetChildren, Node: domainnativeui.IDFromNode(1),
				Children: []domainnativeui.NodeRef{domainnativeui.IDFromNode(2)}},
		},
	}
}

// TestNativeUIViewSessionsArePerInstance proves every View Instance owns its
// own retained tree, apply targets only the attached session, and ui.attach
// switches between them without copying nodes.
func TestNativeUIViewSessionsArePerInstance(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)

	first := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "counter", Placement: "pane",
	})
	if first.Status != domainnativeui.StatusOK || first.Handle != "view-1" ||
		first.ContextKey != "host-1" || first.HostLabel != "Host One" {
		t.Fatalf("first open_view = %+v", first)
	}
	// The guest names a manifest-local id; dispatch qualifies it with the
	// calling plugin before the host View port sees it.
	if got := viewHost.opens[0].ViewID; got != domainplugin.QualifiedViewID(
		fixture.ref.ID, "counter") {
		t.Fatalf("host open ViewID = %q, want the caller-qualified id", got)
	}
	if fixture.session.AttachedUI() != first.Handle {
		t.Fatalf("attached = %q after open_view", fixture.session.AttachedUI())
	}
	firstSession, ok := fixture.session.NativeUIFor(first.Handle)
	if !ok || firstSession != fixture.session.NativeUI() {
		t.Fatal("the first View did not adopt the default session")
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree()))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("apply to the first instance = %+v", got)
	}
	if got := firstSession.Tree().Len(); got != 4 {
		t.Fatalf("first instance tree = %d nodes, want 4", got)
	}

	second := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "counter", Placement: "pane", Mode: "new-instance",
	})
	if second.Status != domainnativeui.StatusOK || second.Handle != "view-2" ||
		second.Handle == first.Handle {
		t.Fatalf("second open_view = %+v", second)
	}
	if fixture.session.AttachedUI() != second.Handle {
		t.Fatalf("attached = %q after the second open_view", fixture.session.AttachedUI())
	}
	secondSession, ok := fixture.session.NativeUIFor(second.Handle)
	if !ok || secondSession == firstSession {
		t.Fatal("the second View did not get its own session")
	}
	if got := secondSession.Tree().Len(); got != 0 {
		t.Fatalf("the second instance started with %d nodes", got)
	}

	// Apply targets only the attached session.
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(secondViewTree()))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("apply to the second instance = %+v", got)
	}
	if got := secondSession.Tree().Len(); got != 2 {
		t.Fatalf("second instance tree = %d nodes, want 2", got)
	}
	if got := firstSession.Tree().Len(); got != 4 {
		t.Fatalf("the first instance tree changed to %d nodes", got)
	}

	// Attaching the first instance routes subsequent applies back to it and
	// reports the Host display data the shell derived.
	attachResponse, err := domainnativeui.DecodeViewAttachResponse(dispatchUI(t, fixture,
		domainpluginabi.UiMethodAttach, domainnativeui.EncodeViewControlRequest(first.Handle)))
	if err != nil {
		t.Fatalf("DecodeViewAttachResponse: %v", err)
	}
	if attachResponse.Status != domainnativeui.StatusOK ||
		attachResponse.Handle != first.Handle ||
		attachResponse.ContextKey != "host-1" ||
		attachResponse.HostLabel != "Host One" {
		t.Fatalf("attach first = %+v", attachResponse)
	}
	if len(viewHost.displayed) != 1 || viewHost.displayed[0] != first.Handle {
		t.Fatalf("host displays = %v", viewHost.displayed)
	}
	if fixture.session.AttachedUI() != first.Handle {
		t.Fatalf("attached = %q after attach", fixture.session.AttachedUI())
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodApply,
		domainnativeui.EncodeBatch(domainnativeui.Batch{Ops: []domainnativeui.Op{{
			Kind: domainnativeui.OpSetText, Node: domainnativeui.IDFromNode(2), Text: "Count: 1",
		}}}))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("apply to the first instance = %+v", got)
	}
	if got := firstSession.Tree().Nodes[2].Text; got != "Count: 1" {
		t.Fatalf("first instance text = %q", got)
	}
	if got := secondSession.Tree().Nodes[2].Text; got != "second" {
		t.Fatalf("second instance text = %q", got)
	}
	if len(viewHost.opens) != 2 {
		t.Fatalf("host opens = %d, want 2", len(viewHost.opens))
	}
}

// TestNativeUIContextDescribesTheAttachedSession proves ui.context reports the
// context the host recorded for the session the guest attached: local before
// any View is attached, the Host id and label for a host-scoped View, and
// local again after a close forgets the instance.
func TestNativeUIContextDescribesTheAttachedSession(t *testing.T) {
	fixture, _ := newViewSessionFixture(t)
	readContext := func() domainnativeui.UIContextResponse {
		t.Helper()
		response, err := domainnativeui.DecodeUIContextResponse(
			dispatchUI(t, fixture, domainpluginabi.UiMethodContext, nil))
		if err != nil {
			t.Fatalf("DecodeUIContextResponse: %v", err)
		}
		if response.Status != domainnativeui.StatusOK {
			t.Fatalf("ui.context status = %+v", response.StatusResponse)
		}
		return response
	}

	local := readContext()
	if local.Kind != domainnativeui.UIContextLocal || local.HostID != "" || local.HostLabel != "" ||
		local.Handle != "" {
		t.Fatalf("context before attach = %+v", local)
	}

	first := openUIView(t, fixture, domainpluginabi.UiMethodOpenView,
		domainnativeui.ViewOpenRequest{ViewID: "plugin.acme.view.counter", Placement: "pane"})
	host := readContext()
	if host.Kind != domainnativeui.UIContextHost || host.HostID != "host-1" ||
		host.HostLabel != "Host One" || host.Handle != first.Handle {
		t.Fatalf("host context = %+v", host)
	}

	second := openUIView(t, fixture, domainpluginabi.UiMethodOpenView,
		domainnativeui.ViewOpenRequest{
			ViewID: "plugin.acme.view.counter", Placement: "pane", Mode: "new-instance",
		})
	if second.Handle == first.Handle {
		t.Fatal("the second View reused the first handle")
	}
	if got := readContext(); got.HostID != "host-1" {
		t.Fatalf("second View context = %+v", got)
	}

	// Closing forgets the recorded context; the default session is local.
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest(second.Handle))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("close second = %+v", got)
	}
	afterClose := readContext()
	if afterClose.Kind != domainnativeui.UIContextLocal || afterClose.HostID != "" {
		t.Fatalf("context after close = %+v", afterClose)
	}
}

// TestNativeUIContextRequiresTheUIGrant proves ui.context is gated like the
// rest of the native UI pipeline instead of leaking Host metadata.
func TestNativeUIContextRequiresTheUIGrant(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.ViewHost = &fakeViewHost{}
	})
	got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodContext, nil))
	if got.Status != domainnativeui.StatusDenied {
		t.Fatalf("ui.context without a grant = %+v", got)
	}
}

// TestNativeUIViewStateReadsAndWritesTheAttachedInstance proves ui.state_read
// and ui.state_write address only the attached instance of the caller: state
// written for one View never leaks into another, an expired handle is stale,
// and ui.state_read reflects what the shell stored.
func TestNativeUIViewStateReadsAndWritesTheAttachedInstance(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)

	first := openUIView(t, fixture, domainpluginabi.UiMethodOpenView,
		domainnativeui.ViewOpenRequest{ViewID: "plugin.acme.view.counter", Placement: "pane"})
	second := openUIView(t, fixture, domainpluginabi.UiMethodOpenView,
		domainnativeui.ViewOpenRequest{
			ViewID: "plugin.acme.view.counter", Placement: "pane", Mode: "new-instance",
		})

	write := func(handle, value string) domainnativeui.Status {
		t.Helper()
		if !fixture.session.AttachUI(handle) {
			t.Fatalf("attach %q failed", handle)
		}
		return decodeUIStatus(t, dispatchUI(t, fixture,
			domainpluginabi.UiMethodStateWrite,
			domainnativeui.EncodeUIViewStateWriteRequest([]byte(value)))).Status
	}
	read := func(handle string) (string, domainnativeui.Status) {
		t.Helper()
		if !fixture.session.AttachUI(handle) {
			t.Fatalf("attach %q failed", handle)
		}
		response, err := domainnativeui.DecodeUIViewStateResponse(
			dispatchUI(t, fixture, domainpluginabi.UiMethodStateRead, nil))
		if err != nil {
			t.Fatalf("DecodeUIViewStateResponse: %v", err)
		}
		return string(response.State), response.Status
	}

	if got := write(first.Handle, "first-state"); got != domainnativeui.StatusOK {
		t.Fatalf("state_write first = %v", got)
	}
	if got := write(second.Handle, "second-state"); got != domainnativeui.StatusOK {
		t.Fatalf("state_write second = %v", got)
	}

	checks := []struct {
		name   string
		handle string
		want   string
	}{
		{name: "first instance keeps its state", handle: first.Handle, want: "first-state"},
		{name: "second instance keeps its own state", handle: second.Handle, want: "second-state"},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			state, status := read(check.handle)
			if status != domainnativeui.StatusOK || state != check.want {
				t.Fatalf("state_read = %q, %v", state, status)
			}
		})
	}

	if got := viewHost.stateWrites; len(got) != 2 ||
		got[0].handle != first.Handle || got[1].handle != second.Handle {
		t.Fatalf("state writes = %+v", got)
	}

	// With no attached instance the read and write are stale-handle refusals
	// rather than accidental writes to the default session.
	fixture.session.AttachUI("")
	if response, err := domainnativeui.DecodeUIViewStateResponse(
		dispatchUI(t, fixture, domainpluginabi.UiMethodStateRead, nil)); err != nil ||
		response.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("state_read without attach = %+v, %v", response, err)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodStateWrite,
		domainnativeui.EncodeUIViewStateWriteRequest([]byte("orphan")))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("state_write without attach = %+v", got)
	}
}

// TestNativeUIViewStateRequiresTheUIGrant proves the state methods are gated
// like the rest of the native UI pipeline.
func TestNativeUIViewStateRequiresTheUIGrant(t *testing.T) {
	fixture := newServiceFixture(t, defaultServiceLimits(), func(deps *appplugin.ServiceDeps) {
		deps.ViewHost = &fakeViewHost{}
	})
	for _, method := range []uint32{
		domainpluginabi.UiMethodStateRead,
		domainpluginabi.UiMethodStateWrite,
	} {
		var request []byte
		if method == domainpluginabi.UiMethodStateWrite {
			request = domainnativeui.EncodeUIViewStateWriteRequest([]byte("state"))
		}
		got := decodeUIStatus(t, dispatchUI(t, fixture, method, request))
		if got.Status != domainnativeui.StatusDenied {
			t.Fatalf("ui method %d without a grant = %+v", method, got)
		}
	}
}

// TestNativeUIViewStateLimitIsVisible proves the exact cap is accepted and one
// byte over is refused with the protocol's limit status before it reaches the
// shell, so a guest cannot rely on partial storage.
func TestNativeUIViewStateLimitIsVisible(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)
	openUIView(t, fixture, domainpluginabi.UiMethodOpenView,
		domainnativeui.ViewOpenRequest{ViewID: "plugin.acme.view.counter", Placement: "pane"})
	limit := make([]byte, domainnativeui.MaxViewStateBytes)
	got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodStateWrite,
		domainnativeui.EncodeUIViewStateWriteRequest(limit)))
	if got.Status != domainnativeui.StatusOK {
		t.Fatalf("max-size state_write = %+v", got)
	}
	if len(viewHost.stateWrites) != 1 || len(viewHost.stateWrites[0].state) != len(limit) {
		t.Fatalf("max-size write reached the shell as %+v", viewHost.stateWrites)
	}
	oversized := make([]byte, domainnativeui.MaxViewStateBytes+1)
	got = decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodStateWrite,
		domainnativeui.EncodeUIViewStateWriteRequest(oversized)))
	if got.Status != domainnativeui.StatusLimit {
		t.Fatalf("oversized state_write = %+v", got)
	}
	if len(viewHost.stateWrites) != 1 {
		t.Fatalf("oversized write reached the shell: %+v", viewHost.stateWrites)
	}
}

// TestNativeUIAttachResponseUsesOneEnvelopeLayout proves a successful attach
// always starts with the same status envelope, whether or not the host wires a
// View surface. A host without one still returns a decodeable attach response,
// with the handle and empty Host display data.
func TestNativeUIAttachResponseUsesOneEnvelopeLayout(t *testing.T) {
	withHost, _ := newViewSessionFixture(t)
	handle := openUIView(t, withHost, domainpluginabi.UiMethodOpenView,
		domainnativeui.ViewOpenRequest{
			ViewID: "plugin.acme.view.counter", Placement: "pane",
		}).Handle
	withHostPayload := dispatchUI(t, withHost, domainpluginabi.UiMethodAttach,
		domainnativeui.EncodeViewControlRequest(handle))

	noHost := newServiceFixture(t, defaultServiceLimits())
	noHost.grant(domainplugin.PermissionUINative, domainplugin.Scope{})
	const localHandle = "view-local"
	if _, ok := noHost.session.NativeUIFor(localHandle); !ok {
		t.Fatal("the session-local View did not open")
	}
	noHostPayload := dispatchUI(t, noHost, domainpluginabi.UiMethodAttach,
		domainnativeui.EncodeViewControlRequest(localHandle))

	// Both responses begin with the exact 1.19 status envelope bytes.
	prefix := domainnativeui.EncodeStatus(domainnativeui.StatusResponse{
		Status: domainnativeui.StatusOK,
	})
	if !bytes.HasPrefix(withHostPayload, prefix) ||
		!bytes.HasPrefix(noHostPayload, prefix) {
		t.Fatalf("attach prefixes = %x / %x, want %x",
			withHostPayload, noHostPayload, prefix)
	}
	withHostAttach, err := domainnativeui.DecodeViewAttachResponse(withHostPayload)
	if err != nil {
		t.Fatalf("DecodeViewAttachResponse with Host: %v", err)
	}
	noHostAttach, err := domainnativeui.DecodeViewAttachResponse(noHostPayload)
	if err != nil {
		t.Fatalf("DecodeViewAttachResponse without Host: %v", err)
	}
	if withHostAttach.Status != domainnativeui.StatusOK ||
		withHostAttach.Revision != 0 || len(withHostAttach.Created) != 0 ||
		withHostAttach.Handle != handle ||
		withHostAttach.ContextKey != "host-1" ||
		withHostAttach.HostLabel != "Host One" {
		t.Fatalf("attach with Host = %+v", withHostAttach)
	}
	if noHostAttach.Status != domainnativeui.StatusOK ||
		noHostAttach.Revision != 0 || len(noHostAttach.Created) != 0 ||
		noHostAttach.Handle != localHandle ||
		noHostAttach.ContextKey != "" || noHostAttach.HostLabel != "" {
		t.Fatalf("attach without Host = %+v", noHostAttach)
	}
}

// TestNativeUITheFirstViewAdoptsTheStartupTree proves a single-View plugin
// that never attaches keeps the tree it applied before open_view, while a
// later View starts empty.
func TestNativeUITheFirstViewAdoptsTheStartupTree(t *testing.T) {
	fixture, _ := newViewSessionFixture(t)
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree()))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("startup apply = %+v", got)
	}
	first := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	})
	firstSession, ok := fixture.session.NativeUIFor(first.Handle)
	if !ok || firstSession.Tree().Len() != 4 {
		t.Fatalf("the first View lost the startup tree: %d nodes", firstSession.Tree().Len())
	}
	second := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	})
	secondSession, ok := fixture.session.NativeUIFor(second.Handle)
	if !ok || secondSession == firstSession {
		t.Fatal("the second View reused the adopted session")
	}
	if got := secondSession.Tree().Len(); got != 0 {
		t.Fatalf("the second View inherited %d nodes", got)
	}
}

// TestNativeUIClosingTheAdoptedViewResetsTheDefaultSession proves closing the
// View that owned the default session leaves an empty, usable tree for the
// next View and for calls made without an attachment.
func TestNativeUIClosingTheAdoptedViewResetsTheDefaultSession(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)
	first := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	})
	adopted := fixture.session.NativeUI()
	if got := decodeUIStatus(t, dispatchUI(t, fixture,
		domainpluginabi.UiMethodApply, domainnativeui.EncodeBatch(uiCounterTree()))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("apply = %+v", got)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest(first.Handle))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("close = %+v", got)
	}
	if len(viewHost.closed) != 1 || viewHost.closed[0] != first.Handle {
		t.Fatalf("host closes = %v", viewHost.closed)
	}
	if adopted.Closed() {
		t.Fatal("closing a View closed the plugin's default session")
	}
	if fixture.session.AttachedUI() != "" {
		t.Fatalf("attached = %q after closing the attached View", fixture.session.AttachedUI())
	}
	fresh := fixture.session.NativeUI()
	if fresh != adopted {
		t.Fatal("the default session was replaced instead of reset")
	}
	if tree := fresh.Tree(); tree == nil || tree.Len() != 0 {
		t.Fatalf("the reset default session has %+v", tree)
	}
	// A later View adopts the reset default session and starts empty.
	second := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	})
	secondSession, ok := fixture.session.NativeUIFor(second.Handle)
	if !ok || secondSession != fixture.session.NativeUI() {
		t.Fatal("the next View did not adopt the reset default session")
	}
	if got := secondSession.Tree().Len(); got != 0 {
		t.Fatalf("the next View inherited %d nodes", got)
	}
}

// TestNativeUIAViewRequestCannotChooseTheInstancePolicy proves the guest can
// only name a declared open mode: a policy-like mode is rejected, and restore
// carries its stable instance id and state to the host unchanged.
func TestNativeUIAViewRequestCannotChooseTheInstancePolicy(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)

	invalid := openUIViewStatus(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane", Mode: "singleton",
	})
	if invalid != domainnativeui.StatusInvalid {
		t.Fatalf("policy-like mode status = %v, want invalid", invalid)
	}
	if len(viewHost.opens) != 0 {
		t.Fatalf("an invalid request reached the host: %+v", viewHost.opens)
	}
	if got := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane", Mode: "new-instance",
	}); got.Status != domainnativeui.StatusOK {
		t.Fatalf("new-instance open = %+v", got)
	}
	restored := openUIView(t, fixture, domainpluginabi.UiMethodRestore, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "page", Mode: "focus-existing",
		ContextKey: "global", InstanceID: "vi-restored", State: []byte("saved"),
	})
	if restored.Status != domainnativeui.StatusOK || restored.Handle != "vi-restored" ||
		restored.ContextKey != "host-1" || restored.HostLabel != "Host One" {
		t.Fatalf("restore = %+v", restored)
	}
	if len(viewHost.opens) != 2 {
		t.Fatalf("host opens = %d, want 2", len(viewHost.opens))
	}
	if got := viewHost.opens[0]; got.Mode != "new-instance" || got.InstanceID != "" {
		t.Fatalf("first host request = %+v", got)
	}
	if got := viewHost.opens[1]; got.Mode != "focus-existing" || got.InstanceID != "vi-restored" ||
		string(got.State) != "saved" || got.ContextKey != "global" {
		t.Fatalf("restore host request = %+v", got)
	}

	// A host failure surfaces as the matching binary status.
	viewHost.openErr = appplugin.ErrViewHostUnavailable
	if got := openUIViewStatus(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	}); got != domainnativeui.StatusUnavailable {
		t.Fatalf("unavailable host status = %v", got)
	}
	viewHost.openErr = errors.New("boom")
	if got := openUIViewStatus(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	}); got != domainnativeui.StatusInvalid {
		t.Fatalf("host rejection status = %v", got)
	}
}

// TestNativeUIViewControlsDriveTheHostPort proves focus, attach, and close
// reach the shell port and that an unknown handle is stale rather than
// silently accepted.
func TestNativeUIViewControlsDriveTheHostPort(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)
	first := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	})
	second := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	})

	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodFocus,
		domainnativeui.EncodeViewControlRequest(first.Handle))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("focus first = %+v", got)
	}
	if len(viewHost.focused) != 1 || viewHost.focused[0] != first.Handle {
		t.Fatalf("host focuses = %v", viewHost.focused)
	}
	if fixture.session.AttachedUI() != first.Handle {
		t.Fatalf("attached = %q after focus", fixture.session.AttachedUI())
	}

	// The fake host accepts the unknown handle, but no session exists for it,
	// so the guest sees a stale handle and the attachment is unchanged.
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodFocus,
		domainnativeui.EncodeViewControlRequest("missing"))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("focus unknown = %+v", got)
	}
	if fixture.session.AttachedUI() != first.Handle {
		t.Fatalf("attached = %q after a rejected focus", fixture.session.AttachedUI())
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodAttach,
		domainnativeui.EncodeViewControlRequest("missing"))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("attach unknown = %+v", got)
	}

	// A host close failure is reported and keeps the session attached.
	viewHost.closeErr = appplugin.ErrViewTargetUnavailable
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest(second.Handle))); got.Status != domainnativeui.StatusUnavailable {
		t.Fatalf("close unavailable = %+v", got)
	}
	if fixture.session.AttachedUI() != first.Handle {
		t.Fatalf("attached = %q after a rejected close", fixture.session.AttachedUI())
	}
	viewHost.closeErr = nil
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest(second.Handle))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("close second = %+v", got)
	}
	if len(viewHost.closed) != 2 || viewHost.closed[1] != second.Handle {
		t.Fatalf("host closes = %v", viewHost.closed)
	}

	// Every host call carries the guest plugin identity, so the host can refuse
	// another plugin's Views.
	for _, caller := range append(append([]appplugin.PluginRef(nil), viewHost.openCallers...), viewHost.closeCallers...) {
		if caller != fixture.ref {
			t.Fatalf("host caller = %+v, want %+v", caller, fixture.ref)
		}
	}
	for _, caller := range viewHost.focusCallers {
		if caller != fixture.ref {
			t.Fatalf("host focus caller = %+v, want %+v", caller, fixture.ref)
		}
	}
}

// TestNativeUIAttachRejectsAnotherPluginsHandle proves the per-instance UI
// sessions are plugin-local: a handle another plugin opened cannot be attached
// here, and the rejection is a stale handle rather than a hint that it exists.
func TestNativeUIAttachRejectsAnotherPluginsHandle(t *testing.T) {
	owner, _ := newViewSessionFixture(t)
	other, _ := newViewSessionFixture(t)
	handle := openUIView(t, owner, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	}).Handle

	if got := decodeUIStatus(t, dispatchUI(t, other, domainpluginabi.UiMethodAttach,
		domainnativeui.EncodeViewControlRequest(handle))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("cross-plugin attach = %+v", got)
	}
	if other.session.AttachedUI() != "" {
		t.Fatalf("a foreign handle attached: %q", other.session.AttachedUI())
	}
	// The owner still holds the instance.
	ownerAttach, err := domainnativeui.DecodeViewAttachResponse(dispatchUI(t, owner,
		domainpluginabi.UiMethodAttach, domainnativeui.EncodeViewControlRequest(handle)))
	if err != nil {
		t.Fatalf("DecodeViewAttachResponse: %v", err)
	}
	if ownerAttach.Status != domainnativeui.StatusOK {
		t.Fatalf("owner attach = %+v", ownerAttach)
	}
	if owner.session.AttachedUI() != handle {
		t.Fatalf("owner attached = %q", owner.session.AttachedUI())
	}
}

// TestNativeUIHostRefusalIsStale proves a host that refuses a foreign or
// unknown View target surfaces as a stale handle, never as an existence hint.
func TestNativeUIHostRefusalIsStale(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)
	handle := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	}).Handle

	viewHost.focusErr = appplugin.ErrViewTargetUnknown
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodFocus,
		domainnativeui.EncodeViewControlRequest(handle))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("refused focus = %+v", got)
	}
	viewHost.closeErr = appplugin.ErrViewTargetUnknown
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest(handle))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("refused close = %+v", got)
	}
	if fixture.session.AttachedUI() != handle {
		t.Fatalf("a refused close detached %q", fixture.session.AttachedUI())
	}
}

// TestNativeUIShellCloseMakesAttachStaleAndCloseANoOp proves the UI-initiated
// close path: after the shell closes the View, attach is stale and the guest's
// late close succeeds as a no-op instead of failing.
func TestNativeUIShellCloseMakesAttachStaleAndCloseANoOp(t *testing.T) {
	fixture, viewHost := newViewSessionFixture(t)
	handle := openUIView(t, fixture, domainpluginabi.UiMethodOpenView, domainnativeui.ViewOpenRequest{
		ViewID: "plugin.acme.view.counter", Placement: "pane",
	}).Handle

	// The shell's surface Close runs the service close path.
	fixture.session.CloseUIView(handle)
	if !fixture.session.UIViewClosed(handle) || fixture.session.AttachedUI() != "" {
		t.Fatalf("shell close left attached=%q closed=%v",
			fixture.session.AttachedUI(), fixture.session.UIViewClosed(handle))
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodAttach,
		domainnativeui.EncodeViewControlRequest(handle))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("attach after shell close = %+v", got)
	}
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodFocus,
		domainnativeui.EncodeViewControlRequest(handle))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("focus after shell close = %+v", got)
	}

	// The shell already closed the instance, so its port reports the target as
	// unknown. The guest's close is a clean no-op.
	viewHost.closeErr = appplugin.ErrViewTargetUnknown
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest(handle))); got.Status != domainnativeui.StatusOK {
		t.Fatalf("late guest close = %+v, want a no-op", got)
	}
	// A handle this plugin never had stays stale even with the same host error.
	if got := decodeUIStatus(t, dispatchUI(t, fixture, domainpluginabi.UiMethodClose,
		domainnativeui.EncodeViewControlRequest("never-opened"))); got.Status != domainnativeui.StatusStaleHandle {
		t.Fatalf("unknown close = %+v", got)
	}
}
