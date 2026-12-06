package state

import (
	"testing"
	"time"

	domainvault "github.com/mslxl/natcatty/domain/vault"
)

func TestOpenHostWithStartupSendsTheExactChunksAfterAttaching(t *testing.T) {
	graph := newTestGraph(t)
	host := domainvault.Host{
		ID: "host-1", Label: "web", Hostname: "example.com", Port: 22,
		Username: "root", Protocol: domainvault.ProtocolSSH,
	}
	startup := StartupInput{
		Chunks: [][]byte{[]byte("echo one\r"), []byte("echo two\r")},
		Delay:  time.Millisecond,
	}
	if err := graph.state.OpenHostWithStartup(host, startup); err != nil {
		t.Fatalf("OpenHostWithStartup: %v", err)
	}
	waitFor(t, "the SSH tab", func() bool {
		graph.state.Flush()
		return tabAttached(graph.state, 0)
	})
	waitFor(t, "the startup input", func() bool {
		graph.factory.transport.mu.Lock()
		defer graph.factory.transport.mu.Unlock()
		return string(graph.factory.transport.input) == "echo one\recho two\r"
	})
	if graph.state.Problem() != "" {
		t.Fatalf("problem = %q after a successful startup delivery", graph.state.Problem())
	}
}

func TestStartupDeliveryFailureIsAnnouncedAsNews(t *testing.T) {
	graph := newTestGraph(t)
	// A Session that is already gone cannot take its startup input; the shell
	// must treat that like a failed dial instead of losing the failure.
	graph.state.deliverStartup("missing", StartupInput{Chunks: [][]byte{[]byte("echo hi\r")}})
	waitFor(t, "the startup delivery failure", func() bool {
		graph.state.Flush()
		return graph.state.Problem() != ""
	})
	if _, ok := graph.state.TakeProblemToast(); !ok {
		t.Fatal("the startup delivery failure was not queued as a toast")
	}
}

func TestStartupInputEmpty(t *testing.T) {
	if !(StartupInput{}).Empty() {
		t.Fatal("an input with no chunks is not empty")
	}
	if (StartupInput{Chunks: [][]byte{{'x'}}}).Empty() {
		t.Fatal("an input with a chunk reports empty")
	}
}

func TestFocusedHostIDReportsOnlySSHSessions(t *testing.T) {
	graph := newTestGraph(t)
	if err := graph.state.NewTab(); err != nil {
		t.Fatal(err)
	}
	if hostID, ok := graph.state.FocusedHostID(); ok || hostID != "" {
		t.Fatalf("local Session reported Host %q, %v", hostID, ok)
	}
	if err := graph.state.OpenHost(domainvault.Host{
		ID: "host-1", Label: "web", Hostname: "example.com", Port: 22,
		Username: "root", Protocol: domainvault.ProtocolSSH,
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the SSH tab", func() bool {
		graph.state.Flush()
		return tabAttached(graph.state, 1) && graph.state.ActiveTab() == 1
	})
	if hostID, ok := graph.state.FocusedHostID(); !ok || hostID != "host-1" {
		t.Fatalf("FocusedHostID = %q, %v; want host-1", hostID, ok)
	}
}
