package vault

import (
	"testing"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/vault/section"
)

func TestHostAppearanceEditsADraftAndUsesTheDetectedIcon(t *testing.T) {
	m := locales.In("en")
	state, hosts, _, _, _, tester := newProductionEntityView(t, 720, 650)
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tester.Frame()
	}
	if !state.BeginEdit("host-1") {
		t.Fatal("Host editor did not open")
	}
	tester.Frame()
	if tester.HasText("Detect after first connection") {
		t.Fatal("the Host header still shows the detection prompt")
	}
	click(m.VaultHostIconSectionTitle())
	click(m.VaultHostIconSearch())
	tester.Type("ubuntu")
	tester.Frame()
	click("Ubuntu")
	if preview := state.HostAvatarPreview(); preview.Distro != "ubuntu" {
		t.Fatalf("manual avatar preview = %+v", preview)
	}
	click(m.VaultHostIconColorFollow())
	click(m.VaultHostIconColorManual())
	click(m.VaultHostIconColorRed())
	click(m.VaultHostIconColorCustom())
	click(m.VaultHostIconColorHex())
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("#318275")
	tester.Frame()
	if preview := state.HostAvatarPreview(); preview.ColorHex != "#318275" {
		t.Fatalf("custom color preview = %+v", preview)
	}
	host, _ := hosts.find("host-1")
	if host.ManualDistro != "" || host.IconColorCustom != "" {
		t.Fatalf("the picker wrote its draft to the Vault: %+v", host.AvatarAppearance())
	}
	host.Distro = "debian"
	hosts.replace(host)
	state.InvalidateLists()
	tester.Frame()
	if preview := state.HostAvatarPreview(); preview.Distro != "ubuntu" {
		t.Fatalf("detection replaced the manual preview: %+v", preview)
	}
	click(m.VaultHostDistroModeAuto())
	if preview := state.HostAvatarPreview(); preview.Distro != "debian" || preview.ColorHex != "#318275" {
		t.Fatalf("automatic preview did not pick up detection and keep the manual color: %+v", preview)
	}
	click(m.VaultHostIconClose())
	click(m.VaultHostSave())
	host, _ = hosts.find("host-1")
	if host.DistroMode != domainvault.DistroModeAuto || host.Distro != "debian" || host.IconColorCustom != "#318275" {
		t.Fatalf("saved appearance = %+v", host.AvatarAppearance())
	}
	if !state.BeginEdit(host.ID) {
		t.Fatal("the saved Host could not be reopened")
	}
	tester.Frame()
	if preview := state.HostAvatarPreview(); preview.Distro != "debian" {
		t.Fatalf("the Host did not reopen with its detected icon: %+v", preview)
	}
}

func TestHostEditorResizePersistsAcrossAddAndEdit(t *testing.T) {
	m := locales.In("en")
	layout := domainpreferences.Defaults().Layout
	state, _, _, _, _, tester := newProductionEntityViewWith(t, 1400, 800,
		WithSection(func() section.Section { return section.Hosts }),
		WithLayout(func() domainpreferences.Layout { return layout }, func(change func(*domainpreferences.Layout)) { change(&layout) }))
	checkHostsPage := func() {
		t.Helper()
		if _, ok := tester.Find(m.VaultHostListTitle(1)); !ok {
			t.Fatal("the Hosts list is missing beside the editor")
		}
		hostname, ok := tester.Find(m.VaultHostHostname())
		if !ok {
			t.Fatal("the hostname field is missing")
		}
		for _, label := range []string{m.VaultHostGroup(), m.VaultHostTags()} {
			field, ok := tester.Find(label)
			if !ok || field.Y >= hostname.Y {
				t.Fatalf("%q should appear above the hostname", label)
			}
		}
		if _, ok := tester.Find(m.VaultHostEditorNotesAndStartup()); !ok {
			t.Fatal("the Notes & Startup Command section is missing")
		}
		for _, title := range []string{m.VaultKeyListTitle(0), m.VaultProxyListTitle(0), m.VaultNoteListTitle(0)} {
			if _, ok := tester.Find(title); ok {
				t.Fatalf("the editor shows a different Vault page: %q", title)
			}
		}
	}
	state.BeginCreate()
	tester.Frame()
	checkHostsPage()
	divider, ok := tester.Find(m.VaultHostEditorResize())
	if !ok {
		t.Fatal("missing the split panel's resize handle")
	}
	x, y := divider.X+divider.W/2, divider.Y+divider.H/2
	tester.Press(x, y)
	tester.Frame()
	tester.Move(x-72, y)
	tester.Frame()
	tester.Release(x-72, y)
	tester.Frame()
	if layout.HostEditorWidth < defaultSideEditorWidth+60 {
		t.Fatalf("drag did not persist the new width: %d", layout.HostEditorWidth)
	}
	state.CancelEdit()
	tester.Frame()
	state.BeginEdit("host-1")
	tester.Frame()
	checkHostsPage()
	resized, ok := tester.Find(m.VaultHostEditorResize())
	if !ok || resized.X >= divider.X-60 {
		t.Fatalf("Edit did not reuse the resized panel: original %+v, reopened %+v", divider, resized)
	}
}
