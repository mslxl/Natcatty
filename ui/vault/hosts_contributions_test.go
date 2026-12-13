package vault

import (
	"testing"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/locales"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
)

// TestContributedActionsRunForTheHostTheyAreShownOn proves the Vault renders
// the action labels a resolver returns for one Host and routes the click with
// that same Host, never a stale or page-wide selection.
func TestContributedActionsRunForTheHostTheyAreShownOn(t *testing.T) {
	m := locales.In("en")
	repo := &fakeHosts{items: []domainvault.Host{
		layoutHost("db", "db-host"),
		layoutHost("web", "web-host"),
	}}
	state := vaultstate.NewState(repo)
	if err := state.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	layout := domainpreferences.Defaults().Layout
	var ran []string
	view := View(state,
		WithLayout(func() domainpreferences.Layout { return layout },
			func(change func(*domainpreferences.Layout)) { change(&layout) }),
		WithHostActions(func(host domainvault.Host) []HostContribution {
			return []HostContribution{{
				ID: "open", Label: "Open " + host.Label, Icon: "external-link", Enabled: true,
				Run: func() { ran = append(ran, string(host.ID)) },
			}}
		}),
	)
	tt := ui.NewTester(view, 1000, 700)
	if err := tt.Click(m.VaultItemActions("web-host")); err != nil {
		t.Fatalf("open the web Host menu: %v", err)
	}
	tt.Frame()
	if menu := tt.Menu(); len(menu) == 0 || menu[len(menu)-1] != "Open web-host" {
		t.Fatalf("web Host menu = %q", menu)
	}
	if err := tt.ChooseMenuItem("Open web-host"); err != nil {
		t.Fatalf("choose the web action: %v", err)
	}
	if len(ran) != 1 || ran[0] != "web" {
		t.Fatalf("runs = %v, want web", ran)
	}

	if err := tt.Click(m.VaultItemActions("db-host")); err != nil {
		t.Fatalf("open the db Host menu: %v", err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Open db-host"); err != nil {
		t.Fatalf("choose the db action: %v", err)
	}
	if len(ran) != 2 || ran[0] != "web" || ran[1] != "db" {
		t.Fatalf("runs = %v, want web then db", ran)
	}
}

// TestContributedItemsRenderUnderTheirHostAndRouteClicks proves a Host child
// is drawn only in the tree, under the Host it belongs to, and that a
// disabled child never runs.
func TestContributedItemsRenderUnderTheirHostAndRouteClicks(t *testing.T) {
	repo := &fakeHosts{items: []domainvault.Host{
		layoutHost("db", "db-host"),
		layoutHost("web", "web-host"),
	}}
	state := vaultstate.NewState(repo)
	if err := state.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	layout := domainpreferences.Defaults().Layout
	layout.HostViewMode = domainpreferences.HostViewTree
	var ran []string
	view := View(state,
		WithLayout(func() domainpreferences.Layout { return layout },
			func(change func(*domainpreferences.Layout)) { change(&layout) }),
		WithHostItems(func(host domainvault.Host) []HostContribution {
			return []HostContribution{
				{ID: "details", Label: "Details " + host.Label, Icon: "info",
					Enabled: true,
					Run:     func() { ran = append(ran, string(host.ID)) }},
				{ID: "locked", Label: "Locked " + host.Label, Enabled: false,
					Run: func() { ran = append(ran, "locked-"+string(host.ID)) }},
			}
		}),
	)
	tt := ui.NewTester(view, 1000, 700)
	for _, want := range []string{
		"db-host", "Details db-host", "Locked db-host",
		"web-host", "Details web-host", "Locked web-host",
	} {
		if !tt.HasText(want) {
			t.Fatalf("tree is missing %q, texts %q", want, tt.Texts())
		}
	}
	// Each child is drawn between its own Host row and the next Host.
	dbRow := textIndex(tt, "db-host")
	dbChild := textIndex(tt, "Details db-host")
	webRow := textIndex(tt, "web-host")
	webChild := textIndex(tt, "Details web-host")
	if !(dbRow < dbChild && dbChild < webRow && webRow < webChild) {
		t.Fatalf("tree order db=%d db-child=%d web=%d web-child=%d, texts %q",
			dbRow, dbChild, webRow, webChild, tt.Texts())
	}

	if err := tt.Click("Details web-host"); err != nil {
		t.Fatalf("click the web child: %v", err)
	}
	if len(ran) != 1 || ran[0] != "web" {
		t.Fatalf("runs after the web child = %v", ran)
	}
	if err := tt.Click("Details db-host"); err != nil {
		t.Fatalf("click the db child: %v", err)
	}
	if len(ran) != 2 || ran[1] != "db" {
		t.Fatalf("runs after the db child = %v", ran)
	}
	if err := tt.Click("Locked web-host"); err != nil {
		t.Fatalf("click the disabled child: %v", err)
	}
	if len(ran) != 2 {
		t.Fatalf("a disabled child ran: %v", ran)
	}

	// The list and card views do not draw children; the tree is their only
	// Host-child surface.
	layout.HostViewMode = domainpreferences.HostViewList
	tt = ui.NewTester(view, 1000, 700)
	if tt.HasText("Details web-host") {
		t.Fatalf("list view drew a Host child, texts %q", tt.Texts())
	}
}
