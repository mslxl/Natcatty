package session

import (
	"context"
	"testing"
	"time"
)

// A rich Live region writes one repaint frame as a single write; the PTY
// delivers it in reads of about a kilobyte. Handing each read to the view
// painted the region after the erase prefix and before its rows, which showed
// as bars flickering at the refresh rate.
func TestTerminalConnDeliversARepaintBurstTogether(t *testing.T) {
	factory := &fakeFactory{transport: newFakeTransport()}
	service := newTestService(factory)
	session, err := service.Open(context.Background(), StartSpec{Kind: KindLocal})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	view, err := session.AttachView()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = view.Close() })

	frame := "\r\x1b[2K\x1b[1A\x1b[2Kfirst task 1/4\n\r\x1b[2Ksecond task 2/4\r"
	const chunk = 8
	go func() {
		for i := 0; i < len(frame); i += chunk {
			end := i + chunk
			if end > len(frame) {
				end = len(frame)
			}
			factory.transport.send(frame[i:end])
		}
	}()

	buffer := make([]byte, 64<<10)
	n, err := view.Read(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(buffer[:n]); got != frame {
		t.Fatalf("one read = %q, want the whole frame %q", got, frame)
	}
}

// Coalescing must not hold a lone write for longer than one window: the shell
// echo of a keystroke is a burst of one.
func TestTerminalConnReturnsALoneWritePromptly(t *testing.T) {
	factory := &fakeFactory{transport: newFakeTransport()}
	service := newTestService(factory)
	session, err := service.Open(context.Background(), StartSpec{Kind: KindLocal})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })

	factory.transport.send("x")
	start := time.Now()
	buffer := make([]byte, 64)
	n, err := session.TerminalConn().Read(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(buffer[:n]); got != "x" {
		t.Fatalf("read = %q, want %q", got, "x")
	}
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("a lone write took %v, want it returned without a long wait", took)
	}
}
