package shell

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/domain/model"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// newHostToolbarState builds a shell whose Session surfaces are inert and
// whose Host actions come from the test resolver.
func newHostToolbarState(t *testing.T,
	actions func(model.HostID) []state.HostAction) *state.State {
	t.Helper()
	service := appsession.NewService(&fakeFactory{transport: newFakeTransport()})
	t.Cleanup(service.CloseAll)
	return state.NewState(
		state.WithSessions(service, func(*appsession.Session) (state.Surface, error) {
			return fakeSurface{}, nil
		}),
		state.WithHostActions(actions),
	)
}

// openToolbarHost opens a Host Tab through the ordinary shell path and waits
// for the off-thread dial to attach it.
func openToolbarHost(t *testing.T, shellState *state.State, host domainvault.Host) {
	t.Helper()
	before := shellState.TabCount()
	if err := shellState.OpenHost(host); err != nil {
		t.Fatalf("OpenHost %q: %v", host.Label, err)
	}
	for index := 0; index < 500 && shellState.TabCount() == before; index++ {
		shellState.Flush()
		time.Sleep(time.Millisecond)
	}
	shellState.Flush()
	if shellState.TabCount() == before {
		t.Fatalf("the Host Tab for %q did not open", host.Label)
	}
}

// TestHostToolbarListsOnlyTheActiveHostsActions proves the toolbar follows the
// active Host Tab: each Host sees its own actions, and a local Tab sees none.
func TestHostToolbarListsOnlyTheActiveHostsActions(t *testing.T) {
	shellState := newHostToolbarState(t, func(id model.HostID) []state.HostAction {
		switch id {
		case "host-1":
			return []state.HostAction{{ID: "deploy", Label: "Deploy", Enabled: true}}
		case "host-2":
			return []state.HostAction{{ID: "inspect", Label: "Inspect", Enabled: true}}
		}
		return nil
	})
	openToolbarHost(t, shellState, domainvault.Host{
		ID: "host-1", Label: "Prod", Protocol: domainvault.ProtocolSSH,
	})
	tt := ui.NewTester(View(shellState), 1100, 720)
	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("Deploy") {
		t.Fatalf("host-1 toolbar lacks Deploy: %v", tt.Texts())
	}
	if tt.HasText("Inspect") {
		t.Fatalf("host-1 toolbar shows host-2's action: %v", tt.Texts())
	}

	openToolbarHost(t, shellState, domainvault.Host{
		ID: "host-2", Label: "Stage", Protocol: domainvault.ProtocolSSH,
	})
	tt.Frame()
	if !tt.HasText("Inspect") {
		t.Fatalf("host-2 toolbar lacks Inspect: %v", tt.Texts())
	}
	if tt.HasText("Deploy") {
		t.Fatalf("host-2 toolbar shows host-1's action: %v", tt.Texts())
	}

	// A local Tab has no Host, so the Host toolbar disappears with it.
	if err := shellState.NewTab(); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Deploy") || tt.HasText("Inspect") {
		t.Fatalf("local Tab keeps Host actions: %v", tt.Texts())
	}
}

// TestHostToolbarRoutesEnabledActionsOnly clicks an enabled and a disabled
// action. Only the enabled target runs, through the same Run the contribution
// resolved, and an unknown icon falls back instead of panicking.
func TestHostToolbarRoutesEnabledActionsOnly(t *testing.T) {
	var calls []string
	shellState := newHostToolbarState(t, func(id model.HostID) []state.HostAction {
		if id != "host-1" {
			return nil
		}
		return []state.HostAction{
			{ID: "run", Label: "Run task", Icon: icons.Terminal, Enabled: true,
				Run: func() { calls = append(calls, "run") }},
			{ID: "off", Label: "Unavailable task", Icon: "not-a-bundled-icon",
				Enabled: false, Run: func() { calls = append(calls, "off") }},
		}
	})
	openToolbarHost(t, shellState, domainvault.Host{
		ID: "host-1", Label: "Prod", Protocol: domainvault.ProtocolSSH,
	})
	tt := ui.NewTester(View(shellState), 1100, 720)
	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("Run task") || !tt.HasText("Unavailable task") {
		t.Fatalf("toolbar does not list both actions: %v", tt.Texts())
	}
	if err := tt.Click("Unavailable task"); err != nil {
		t.Fatalf("click disabled action: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("disabled action ran: %v", calls)
	}
	if err := tt.Click("Run task"); err != nil {
		t.Fatalf("click enabled action: %v", err)
	}
	if len(calls) != 1 || calls[0] != "run" {
		t.Fatalf("enabled action calls = %v, want [run]", calls)
	}
}

// TestHostToolbarIconFallbackRendersDeclaredIcon proves the toolbar draws the
// declared icon and falls back for an empty or unknown name: the declared
// icon changes the rendered pixels, the fallbacks do not panic and match each
// other.
func TestHostToolbarIconFallbackRendersDeclaredIcon(t *testing.T) {
	render := func(svg *ui.SVG) *image.RGBA {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Fill().Background(ui.Color{A: 255}).Children(func() {
				ui.Icon(c, svg).Size(24, 24).
					TextColor(ui.Color{R: 255, G: 255, B: 255, A: 255})
			})
		}, 24, 24)
		tt.Frame()
		return tt.Image()
	}
	declared := render(hostActionIcon(icons.Terminal))
	empty := render(hostActionIcon(""))
	unknown := render(hostActionIcon("not-a-bundled-icon"))
	if bytes.Equal(declared.Pix, empty.Pix) {
		t.Fatal("the declared icon did not reach the rendered toolbar")
	}
	if !bytes.Equal(empty.Pix, unknown.Pix) {
		t.Fatal("an unknown icon does not use the same fallback as an empty icon")
	}
}
