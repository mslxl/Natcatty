package hostform

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
)

const (
	categoryBrand = 1
	categoryType  = 2
)

// Header puts the live appearance preview beside the Host name. The editor
// uses the same draft and picker on desktop and phone.
func Header(c *ui.Context, s *vaultstate.State, phone bool) {
	m := locales.In(c.Locale())
	form := s.Form()
	picker := s.HostAppearancePicker()
	preview := s.HostAvatarPreview()
	kind := kit.HostAvatarKind(domainvault.Host{
		Protocol:  domainvault.Protocol(form.Protocol),
		Transport: domainvault.Transport(form.Transport),
	})
	seed := form.Label
	if seed == "" {
		seed = form.Hostname
	}
	title := m.VaultHostIconSectionTitle()
	tooltip := title
	if automaticIcon(form) && preview.Distro != "" {
		tooltip = m.VaultHostIconDetected(icons.DistroLabel(preview.Distro))
	}
	var toggle bool
	header := ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Shrink(0).Children(func() {
		t := c.Theme()
		avatar := ui.ButtonBase(c).Size(52, 52).Shrink(0).Center().Cursor(ui.CursorPointer).
			Radius(kit.M(c).Radius.Card).Label(title).Tooltip(tooltip)
		if avatar.Hovered() || avatar.Focused() {
			avatar.Background(t.Accent.Alpha(0.12))
		}
		if avatar.Focused() {
			avatar.Border(1, t.Accent)
		}
		avatar.Children(func() {
			kit.HostAvatar(c, preview.Distro, preview.IconID, preview.ColorHex, kind, seed, 40)
		})
		toggle = avatar.Clicked()
		ui.Field(c, m.VaultHostLabel(), func() {
			ui.TextInput(c, &form.Label).FillWidth()
		}).Grow(1).MinWidth(0)
	})
	if toggle {
		if picker.Open {
			picker.Open = false
		} else {
			*picker = vaultstate.HostAppearancePicker{Open: true, ColorText: form.IconColorCustom}
		}
		c.Invalidate()
	}
	if !picker.Open {
		return
	}
	_, height := c.Size()
	listHeight := min(float32(202), max(float32(72), height*0.32))
	if phone {
		ui.DialogBase(c, &picker.Open, func(backdrop, panel ui.Element) {
			top, right, bottom, left := c.SafeArea()
			backdrop.Justify(ui.End).Padding(top, right, bottom, left).Background(ui.RGBA(0, 0, 0, 0.42))
			panel.Width(420).MaxWidthPercent(100).MaxHeightPercent(92).
				Radius(16, 16, 0, 0).Background(c.Theme().Surface).Clip().Label(title)
			ui.Scroll(c).FillWidth().Shrink(1).Children(func() {
				controls(c, s, m, kind, seed, listHeight)
			})
		})
		return
	}
	anchor := header.Bounds()
	room := max(anchor.Y, height-anchor.Y-anchor.H)
	popoverHeight := max(float32(140), room-16)
	controlsHeight := float32(172)
	if form.IconColorMode == domainvault.HostIconColorManual {
		controlsHeight = 284
	}
	listHeight = min(listHeight, max(float32(54), popoverHeight-controlsHeight))
	kit.Popover(c, kit.PopoverPanel, header, &picker.Open, func() {
		ui.Scroll(c).Width(344).MaxHeight(popoverHeight).Children(func() {
			controls(c, s, m, kind, seed, listHeight)
		})
	})
}

// GroupAndTags keeps the Host's organization fields together near its name.
func GroupAndTags(c *ui.Context, s *vaultstate.State, m locales.Messages) {
	form := s.Form()
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Start).Children(func() {
		kit.FormRow(c, m.VaultHostGroup(), func() {
			kit.ComboBoxField(c.Key("host-group"), &form.Group, "prod/web", s.GroupPaths())
		}).Description(m.VaultHostGroupHint()).Basis(0).Grow(1).MinWidth(0)
		kit.FormRow(c, m.VaultHostTags(), func() {
			ui.TextInput(c, &form.Tags).Placeholder("prod, web").FillWidth()
		}).Description(m.VaultHostTagsHint()).Basis(0).Grow(1).MinWidth(0)
	})
}

func automaticIcon(form *vaultstate.Form) bool {
	return form.DistroMode != domainvault.DistroModeManual && form.IconMode != domainvault.HostIconModeCustom
}

func controls(c *ui.Context, s *vaultstate.State, m locales.Messages, kind kit.AvatarKind, seed string, listHeight float32) {
	form := s.Form()
	picker := s.HostAppearancePicker()
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(10).Padding(12).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, m.VaultHostIconSectionTitle()).FontWeight(600).Grow(1)
			if kit.IconButton(c, icons.X, m.VaultHostIconClose()).Clicked() {
				picker.Open = false
				c.Invalidate()
			}
		})
		if iconRow(c.Key("automatic"), domainvault.HostAvatarAppearance{Distro: s.HostDetectedDistro()},
			kind, m.VaultHostDistroModeAuto(), seed, automaticIcon(form)) {
			form.DistroMode = domainvault.DistroModeAuto
			form.IconMode = ""
			form.IconID = ""
			c.Invalidate()
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.SearchField(c, &picker.Query).Placeholder(m.VaultHostIconSearch()).
				Label(m.VaultHostIconSearch()).Grow(1).MinWidth(0)
			categories := []string{m.VaultHostIconFilterAll(), m.VaultHostIconTabBrand(), m.VaultHostIconTabType()}
			current := categories[picker.Category]
			if ui.Select(c, &current, categories).Width(96).Label(m.VaultHostIconFilter()).Changed() {
				for index, category := range categories {
					if current == category {
						picker.Category = index
						break
					}
				}
				c.Invalidate()
			}
		})
		ui.Scroll(c.Key(fmt.Sprint(picker.Category))).FillWidth().Height(listHeight).Children(func() {
			iconChoices(c, s, m)
		})
		ui.Box(c).FillWidth().Height(1).Background(t.Border)
		colorChoices(c, s, m)
	})
}

func iconChoices(c *ui.Context, s *vaultstate.State, m locales.Messages) {
	form := s.Form()
	picker := s.HostAppearancePicker()
	query := strings.ToLower(strings.TrimSpace(picker.Query))
	matches := func(id, label string) bool {
		return strings.Contains(id, query) || strings.Contains(strings.ToLower(label), query)
	}
	manual := !automaticIcon(form)
	custom := form.IconMode == domainvault.HostIconModeCustom
	found := false
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		if picker.Category != categoryType {
			for _, id := range icons.DistroIDs() {
				label := icons.DistroLabel(id)
				if !matches(id, label) {
					continue
				}
				if !found {
					iconGroup(c, m.VaultHostIconTabBrand())
					found = true
				}
				if iconRow(c.Key("brand-"+id), domainvault.HostAvatarAppearance{Distro: id},
					kit.AvatarServer, label, label, manual && !custom && form.ManualDistro == id) {
					form.DistroMode = domainvault.DistroModeManual
					form.ManualDistro = id
					form.IconMode = ""
					form.IconID = ""
					c.Invalidate()
				}
			}
		}
		typesFound := false
		if picker.Category != categoryBrand {
			for _, id := range domainvault.HostIconIDs() {
				label := hostIconOptionLabel(m, id)
				if !matches(id, label) {
					continue
				}
				if !typesFound {
					iconGroup(c, m.VaultHostIconTabType())
					typesFound = true
				}
				appearance := domainvault.HostAvatarAppearance{IconID: id, ColorHex: domainvault.HostIconDefaultColorHex(id)}
				if iconRow(c.Key("type-"+id), appearance, kit.AvatarServer, label, label, custom && form.IconID == id) {
					form.DistroMode = domainvault.DistroModeManual
					form.IconMode = domainvault.HostIconModeCustom
					form.IconID = id
					c.Invalidate()
				}
			}
		}
		if !found && !typesFound {
			iconGroup(c, m.VaultHostIconNoMatches())
		}
	})
}

func iconGroup(c *ui.Context, label string) {
	ui.Text(c, label).Padding(4, 8).FontSize(kit.M(c).Font.Footnote).
		FontWeight(600).TextColor(c.Theme().TextMuted)
}

func iconRow(c *ui.Context, appearance domainvault.HostAvatarAppearance, kind kit.AvatarKind, label, seed string, selected bool) bool {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Height(36).Padding(0, 8).Gap(8).
		Radius(kit.M(c).Radius.Control).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Label(label)
	switch {
	case selected:
		row.Background(t.Accent.Alpha(0.12))
	case row.Hovered() || row.Focused():
		row.Background(kit.Subtle(t))
	}
	row.Children(func() {
		kit.HostAvatar(c, appearance.Distro, appearance.IconID, appearance.ColorHex, kind, seed, 24)
		ui.Text(c, label).SingleLine().Grow(1).MinWidth(0).TextColor(t.Text)
		if selected {
			ui.Icon(c, icons.Lucide(icons.Check)).Size(13, 13).TextColor(t.Accent)
		}
	})
	return row.Clicked()
}

func colorChoices(c *ui.Context, s *vaultstate.State, m locales.Messages) {
	form := s.Form()
	picker := s.HostAppearancePicker()
	manual := form.IconColorMode == domainvault.HostIconColorManual
	auto := m.VaultHostIconColorFollow()
	manualLabel := m.VaultHostIconColorManual()
	mode := auto
	if manual {
		mode = manualLabel
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, m.VaultHostIconColorLabel()).FontWeight(600).Grow(1).MinWidth(0)
		if ui.Select(c, &mode, []string{auto, manualLabel}).Width(154).Changed() {
			if mode == auto {
				form.IconColorMode = domainvault.HostIconColorAuto
				form.IconColor, form.IconColorCustom = "", ""
			} else {
				form.IconColorMode = domainvault.HostIconColorManual
				form.IconColor = domainvault.DefaultHostIconColorID()
			}
			picker.ColorText = ""
			c.Invalidate()
		}
	})
	if !manual {
		return
	}
	t := c.Theme()
	ui.Grid(c).Width(282).Columns(8).Gap(6).Children(func() {
		for _, color := range domainvault.HostIconColors() {
			label := hostIconColorLabel(m, color.ID)
			selected := form.IconColor == color.ID && form.IconColorCustom == ""
			swatch := ui.ButtonBase(c.Key(color.ID)).Size(30, 30).Radius(8).Border(1, t.Border).
				Background(ui.Hex(color.Hex)).Center().Cursor(ui.CursorPointer).Label(label).Tooltip(label)
			if swatch.Focused() || swatch.Hovered() {
				swatch.Border(2, t.Text)
			}
			if selected {
				swatch.Children(func() {
					ui.Icon(c, icons.Lucide(icons.Check)).Size(16, 16).TextColor(ui.Hex("#ffffff"))
				})
			}
			if swatch.Clicked() {
				form.IconColor = color.ID
				form.IconColorCustom = ""
				picker.ColorText = ""
				c.Invalidate()
			}
		}
	})
	if form.IconColorCustom == "" {
		if kit.SecondaryButton(c, "", m.VaultHostIconColorCustom()).Clicked() {
			hex, ok := domainvault.HostIconColorHex(form.IconColor)
			if !ok {
				hex, _ = domainvault.HostIconColorHex(domainvault.DefaultHostIconColorID())
			}
			form.IconColor = ""
			form.IconColorCustom = hex
			picker.ColorText = hex
			c.Invalidate()
		}
		return
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		color := ui.Hex(form.IconColorCustom)
		if ui.ColorWell(c, &color).Label(m.VaultHostIconColorCustom()).Changed() {
			picker.ColorText = fmt.Sprintf("#%02X%02X%02X", color.R, color.G, color.B)
			form.IconColorCustom = picker.ColorText
			c.Invalidate()
		}
		if ui.TextInput(c, &picker.ColorText).Placeholder("#2563EB").
			Label(m.VaultHostIconColorHex()).Grow(1).MinWidth(0).Changed() {
			if value := strings.TrimSpace(picker.ColorText); domainvault.ValidHostIconCustomColor(value) {
				form.IconColorCustom = value
			}
			c.Invalidate()
		}
	})
	if !domainvault.ValidHostIconCustomColor(picker.ColorText) {
		ui.Text(c, m.VaultHostIconColorHexHint()).TextColor(t.Danger).FontSize(kit.M(c).Font.Footnote)
	}
}

func hostIconOptionLabel(m locales.Messages, id string) string {
	switch id {
	case "server":
		return m.VaultHostIconOptionServer()
	case "terminal":
		return m.VaultHostIconOptionTerminal()
	case "database":
		return m.VaultHostIconOptionDatabase()
	case "cloud":
		return m.VaultHostIconOptionCloud()
	case "router":
		return m.VaultHostIconOptionRouter()
	case "shield":
		return m.VaultHostIconOptionShield()
	case "code":
		return m.VaultHostIconOptionCode()
	case "box":
		return m.VaultHostIconOptionBox()
	case "globe":
		return m.VaultHostIconOptionGlobe()
	case "cpu":
		return m.VaultHostIconOptionCpu()
	case "hard-drive":
		return m.VaultHostIconOptionHardDrive()
	case "network":
		return m.VaultHostIconOptionNetwork()
	case "wifi":
		return m.VaultHostIconOptionWifi()
	case "lock":
		return m.VaultHostIconOptionLock()
	case "key":
		return m.VaultHostIconOptionKey()
	case "monitor":
		return m.VaultHostIconOptionMonitor()
	case "container":
		return m.VaultHostIconOptionContainer()
	case "activity":
		return m.VaultHostIconOptionActivity()
	case "zap":
		return m.VaultHostIconOptionZap()
	case "server-cog":
		return m.VaultHostIconOptionServerCog()
	default:
		return id
	}
}

func hostIconColorLabel(m locales.Messages, id string) string {
	switch id {
	case "blue":
		return m.VaultHostIconColorBlue()
	case "green":
		return m.VaultHostIconColorGreen()
	case "red":
		return m.VaultHostIconColorRed()
	case "amber":
		return m.VaultHostIconColorAmber()
	case "purple":
		return m.VaultHostIconColorPurple()
	case "cyan":
		return m.VaultHostIconColorCyan()
	case "orange":
		return m.VaultHostIconColorOrange()
	case "slate":
		return m.VaultHostIconColorSlate()
	case "violet":
		return m.VaultHostIconColorViolet()
	case "pink":
		return m.VaultHostIconColorPink()
	case "rose":
		return m.VaultHostIconColorRose()
	case "lime":
		return m.VaultHostIconColorLime()
	case "teal":
		return m.VaultHostIconColorTeal()
	case "sky":
		return m.VaultHostIconColorSky()
	case "indigo":
		return m.VaultHostIconColorIndigo()
	case "zinc":
		return m.VaultHostIconColorZinc()
	default:
		return id
	}
}
