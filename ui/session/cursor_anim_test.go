package sessionui

// The observer replaces the appview flow with a native view. These checks make
// sure the flow's cursor animation does not keep a stale move, or its VFX, for
// the grid to resume with.

import "testing"

func TestObserverDropsFlowCursorAnimation(t *testing.T) {
	surface, transport := newScriptedSurface(t)
	transport.emit("owner line\r\n")
	tester := surfaceTester(surface)
	tester.Frame()
	waitScreenContains(t, surface, "owner line")
	tester.Frame()

	if err := surface.OpenObserver(); err != nil {
		t.Fatalf("Opening the observer: %v", err)
	}
	tester.Frame()
	if !surface.Observing() {
		t.Fatalf("the observer did not open: %v", tester.Texts())
	}
	if surface.flowAnim.State != nil {
		t.Fatal("the flow kept its cursor animation state while the observer drew the screen")
	}
	if !surface.flowAnim.Snap {
		t.Fatal("returning to the live grid would not snap the cursor animation")
	}

	surface.CloseObserver()
	tester.Frame()
	if surface.Observing() {
		t.Fatal("the observer stayed open after Close")
	}
	if surface.flowAnim.State == nil {
		t.Fatal("the live grid did not rebuild its cursor animation")
	}
}
