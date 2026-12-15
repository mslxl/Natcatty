package plugin

import "testing"

func TestVaultSectionRequiresASingletonGlobalPageView(t *testing.T) {
	view := validView()
	view.Placements = []Placement{PlacementPage}
	manifest := manifestWithView(view)
	manifest.Contributions.VaultSections = []VaultSection{{
		ID: "counter", View: "counter", Title: "Counter", Order: 650,
	}}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("valid section: %v", err)
	}
	if got := manifest.Contributions.VaultSections[0].EffectiveOrder(); got != 650 {
		t.Fatalf("effective order = %d", got)
	}

	view.Instances = InstanceMulti
	manifest = manifestWithView(view)
	manifest.Contributions.VaultSections = []VaultSection{{
		ID: "counter", View: "counter", Title: "Counter",
	}}
	if err := manifest.Validate(); err == nil {
		t.Fatal("multi-instance section-backed view validated")
	}

	view = validView()
	view.Placements = []Placement{PlacementPage}
	view.Home.Order = 1
	manifest = manifestWithView(view)
	manifest.Contributions.VaultSections = []VaultSection{{
		ID: "counter", View: "counter", Title: "Counter",
	}}
	if err := manifest.Validate(); err == nil {
		t.Fatal("section-backed view with home metadata validated")
	}
}
