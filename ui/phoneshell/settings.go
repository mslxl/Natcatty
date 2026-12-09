package phoneshell

import (
	"fmt"
	"math"
	"slices"

	"github.com/egoist/mygo/ui"

	domaintheme "github.com/mslxl/natcatty/domain/model/theme"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
	"github.com/mslxl/natcatty/ui/wallpaperui"
)

// SettingsService is the settings seam the phone pages edit. The shared
// preferences and terminal-settings services implement it through
// NewSettingsService, so the phone writes the same versioned documents the
// desktop reads: portable fields travel through Vault sync, while fields such
// as interface style and app icon stay on the phone and are stripped by
// domainpreferences.Portable.
type SettingsService interface {
	Preferences() domainpreferences.Settings
	UpdatePreferences(change func(*domainpreferences.Settings)) error
	Terminal() domainterminal.Settings
	UpdateTerminal(change func(*domainterminal.Settings)) error
}

// settingsPages owns the Settings section's forms. Every control writes
// through the service on the click that changes it, so the value is persisted
// and published before the next frame draws.
type settingsPages struct {
	service     SettingsService
	history     HistorySyncService
	sync        VaultSyncService
	syncForm    vaultSyncDraft
	historyForm historyDraft
	problem     string
	// shortcuts is the shared keyboard-binding service. Nil hides the
	// Shortcuts controls with a stated reason instead of writing a document
	// nobody reads.
	shortcuts ShortcutService
	// shortcutSelected names the binding whose editor is open, and
	// shortcutChord is its draft. recording makes the chord field capture the
	// next key press through an external keyboard.
	shortcutSelected string
	shortcutChord    string
	recording        bool
	// onAppearanceChange re-styles live terminals after a successful
	// Appearance write. Nil is only for a build whose Shell did not install
	// the hook; a newly built terminal still reads the new value.
	onAppearanceChange func()
	// proxyProfiles lists the Vault's Proxy Profiles for the Transport page's
	// app-wide default. Nil means none are selectable, which is also the
	// state before the Vault has loaded.
	proxyProfiles func() []domainvault.ProxyProfile
	// wallpaper edits the app-wide Wallpaper block from the Appearance page.
	// Nil hides the section.
	wallpaper wallpaper.Controller
}

func newSettingsPages() *settingsPages { return &settingsPages{} }

func (p *settingsPages) draw(c *ui.Context, page page) {
	width, _ := c.Size()
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Width(width).Padding(16).Gap(14).Children(func() {
			if p.service == nil {
				kit.Notice(c, icons.TriangleAlert, c.Theme().Danger,
					"Settings are not available on this device.", nil)
				return
			}
			if p.problem != "" {
				kit.Notice(c, icons.TriangleAlert, c.Theme().Danger, p.problem, nil)
			}
			switch page.path {
			case "/appearance":
				p.appearance(c)
			case "/terminal":
				p.terminal(c)
			case "/transport":
				p.transport(c)
			case "/input":
				p.input(c)
			case "/shortcuts":
				p.shortcutsPage(c)
			case "/security":
				p.security(c)
			case "/history":
				p.historySync(c)
			case "/vault-sync":
				p.vaultSync(c)
			}
		})
	})
}

func (p *settingsPages) appearance(c *ui.Context) {
	appearance := p.service.Preferences().Appearance
	p.choices(c, "Theme", []choice{
		pick("System", appearance.ThemeMode == domainpreferences.ThemeSystem, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.ThemeMode = domainpreferences.ThemeSystem
			})
		}),
		pick("Light", appearance.ThemeMode == domainpreferences.ThemeLight, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.ThemeMode = domainpreferences.ThemeLight
			})
		}),
		pick("Dark", appearance.ThemeMode == domainpreferences.ThemeDark, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.ThemeMode = domainpreferences.ThemeDark
			})
		}),
	})
	kit.EmptyHint(c, "Interface style and app icon stay on this phone.")
	p.choices(c, "Interface style", []choice{
		pick("Classic", appearance.InterfaceStyle == domainpreferences.InterfaceClassic, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.InterfaceStyle = domainpreferences.InterfaceClassic
			})
		}),
		pick("macOS", appearance.InterfaceStyle == domainpreferences.InterfaceMacOS, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.InterfaceStyle = domainpreferences.InterfaceMacOS
			})
		}),
	})
	iconChoices := make([]choice, 0, len(domaintheme.IconVariants()))
	for _, variant := range domaintheme.IconVariants() {
		variant := variant
		chosen := appearance.AppIcon == variant.ID ||
			(appearance.AppIcon == "" && variant.ID == domaintheme.DefaultIconVariant)
		iconChoices = append(iconChoices, pick(variant.Name, chosen, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.AppIcon = variant.ID
			})
		}))
	}
	p.choices(c, "App icon", iconChoices)
	p.stepper(c, "Terminal font size", int(appearance.TerminalFontSize),
		int(domainpreferences.MinTerminalFontSize), int(domainpreferences.MaxTerminalFontSize), 1,
		func(value int) {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.TerminalFontSize = float64(value)
			})
		})
	p.toggle(c, "Ligatures", !appearance.TerminalFontLigaturesOff, func(on bool) {
		p.updatePreferences(func(s *domainpreferences.Settings) {
			s.Appearance.TerminalFontLigaturesOff = !on
		})
	})
	p.choices(c, "Cursor", []choice{
		pick("Block", appearance.TerminalCursorStyle == domainpreferences.CursorBlock, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.TerminalCursorStyle = domainpreferences.CursorBlock
			})
		}),
		pick("Bar", appearance.TerminalCursorStyle == domainpreferences.CursorBar, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.TerminalCursorStyle = domainpreferences.CursorBar
			})
		}),
		pick("Underline", appearance.TerminalCursorStyle == domainpreferences.CursorUnderline, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.TerminalCursorStyle = domainpreferences.CursorUnderline
			})
		}),
	})

	// Cursor animation. It has its own switch and is not gated by the global
	// Motion master, so it stays here beside the cursor shape.
	cursor := appearance.Motion.TerminalCursor
	p.toggle(c, "Animate the cursor", cursor.Enabled, func(on bool) {
		p.updatePreferences(func(s *domainpreferences.Settings) {
			s.Appearance.Motion.TerminalCursor.Enabled = on
		})
	})
	lengthMillis := int(math.Round(cursor.Length * 1000))
	p.stepper(c, "Cursor animation length (ms)", lengthMillis, 50, 1000, 50, func(value int) {
		p.updatePreferences(func(s *domainpreferences.Settings) {
			s.Appearance.Motion.TerminalCursor.Length = float64(value) / 1000
		})
	})
	p.choices(c, "Cursor trail", []choice{
		pick("None", cursor.TrailSize == 0, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.Motion.TerminalCursor.TrailSize = 0
			})
		}),
		pick("Subtle", cursor.TrailSize == 0.5, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.Motion.TerminalCursor.TrailSize = 0.5
			})
		}),
		pick("Max", cursor.TrailSize == 1, func() {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.Motion.TerminalCursor.TrailSize = 1
			})
		}),
	})
	for _, mode := range domainpreferences.CursorVfxModes() {
		mode := mode
		on := slices.Contains(cursor.VfxModes, mode)
		p.toggle(c, phoneCursorVfxLabel(mode), on, func(on bool) {
			p.updatePreferences(func(s *domainpreferences.Settings) {
				s.Appearance.Motion.TerminalCursor.VfxModes =
					domainpreferences.WithCursorVfx(s.Appearance.Motion.TerminalCursor.VfxModes, mode, on)
			})
		})
	}
	p.wallpaperSection(c)
}

// phoneCursorVfxLabel names a cursor effect. The effect identifiers are
// proper names, so the phone page uses them as written.
func phoneCursorVfxLabel(mode string) string {
	switch mode {
	case domainpreferences.CursorVfxRailgun:
		return "Railgun"
	case domainpreferences.CursorVfxTorpedo:
		return "Torpedo"
	case domainpreferences.CursorVfxPixiedust:
		return "Pixiedust"
	case domainpreferences.CursorVfxSonicboom:
		return "Sonicboom"
	case domainpreferences.CursorVfxRipple:
		return "Ripple"
	case domainpreferences.CursorVfxWireframe:
		return "Wireframe"
	default:
		return mode
	}
}

// wallpaperSection is the same Wallpaper controls the desktop Settings uses,
// stacked on the phone page. It edits the app-wide block; the page itself
// stays opaque, so the composite thumbnail is its only preview. High Contrast
// keeps the values visible but disables the edits, exactly as on desktop.
func (p *settingsPages) wallpaperSection(c *ui.Context) {
	if p.wallpaper == nil {
		return
	}
	m := locales.In(c.Locale())
	t := c.Theme()
	ui.Text(c, m.SettingsWallpaperTitle()).FontSize(13).FontWeight(600).TextColor(t.Text)
	ui.Text(c, m.SettingsWallpaperDescription()).FontSize(12).TextColor(t.TextMuted)
	highContrast := c.Preferences().HighContrast
	if highContrast {
		ui.Text(c, m.SettingsWallpaperHighContrast()).FontSize(12).TextColor(t.TextMuted)
	}
	controls := ui.Column(c).Children(func() {
		wallpaperui.Controls(c, p.wallpaper, wallpaperui.Options{})
	})
	controls.Disabled(highContrast)
}

func (p *settingsPages) terminal(c *ui.Context) {
	settings := p.service.Terminal()
	p.choices(c, "Remote clipboard", []choice{
		pick("Off", settings.OSC52 == domainterminal.ClipboardOff, func() {
			p.updateTerminal(func(s *domainterminal.Settings) { s.OSC52 = domainterminal.ClipboardOff })
		}),
		pick("Write only", settings.OSC52 == domainterminal.ClipboardWriteOnly, func() {
			p.updateTerminal(func(s *domainterminal.Settings) { s.OSC52 = domainterminal.ClipboardWriteOnly })
		}),
		pick("Read and write", settings.OSC52 == domainterminal.ClipboardReadWrite, func() {
			p.updateTerminal(func(s *domainterminal.Settings) { s.OSC52 = domainterminal.ClipboardReadWrite })
		}),
		pick("Ask first", settings.OSC52 == domainterminal.ClipboardPrompt, func() {
			p.updateTerminal(func(s *domainterminal.Settings) { s.OSC52 = domainterminal.ClipboardPrompt })
		}),
	})
}

// input holds the options the phone's own paste path enforces. They live on
// this page rather than Terminal because they govern typing into the
// terminal, and because the phone consumes them: the Paste control reads them
// on every tap. The desktop's autocomplete controls are deliberately absent —
// the phone terminal has no suggestion surface, so a control that wrote a
// document nobody reads would be a lie.
func (p *settingsPages) input(c *ui.Context) {
	settings := p.service.Terminal()
	p.toggle(c, "Paste protection", settings.PasteProtection, func(on bool) {
		p.updateTerminal(func(s *domainterminal.Settings) { s.PasteProtection = on })
	})
	p.stepper(c, "Paste warning after lines", settings.PasteMinLines, 2, 50, 1, func(value int) {
		p.updateTerminal(func(s *domainterminal.Settings) { s.PasteMinLines = value })
	})
}

func (p *settingsPages) security(c *ui.Context) {
	security := p.service.Preferences().Security
	p.toggle(c, "Confirm destructive actions", security.ConfirmDestructive, func(on bool) {
		p.updatePreferences(func(s *domainpreferences.Settings) { s.Security.ConfirmDestructive = on })
	})
	p.toggle(c, "Confirm closing sessions", security.ConfirmCloseSessions, func(on bool) {
		p.updatePreferences(func(s *domainpreferences.Settings) { s.Security.ConfirmCloseSessions = on })
	})
}

// choice is one value of a labeled group.
type choice struct {
	label  string
	chosen bool
	pick   func()
}

func pick(label string, chosen bool, apply func()) choice {
	return choice{label: label, chosen: chosen, pick: apply}
}

// choices draws a labeled group of buttons. The chosen value is the accent
// button; a tap writes the new value at once. The accessible label carries
// the group name, so "Dark" under Theme and under App icon stay distinct.
func (p *settingsPages) choices(c *ui.Context, title string, values []choice) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(t.Text)
		ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
			for _, value := range values {
				value := value
				var button ui.Element
				if value.chosen {
					button = kit.PrimaryButton(c, "", value.label)
				} else {
					button = kit.SecondaryButton(c, "", value.label)
				}
				button = button.Label(title + ": " + value.label)
				if button.Clicked() {
					value.pick()
				}
			}
		})
	})
}

// toggle draws a settings row that flips on a tap. The whole row is the
// target, so a phone tap on the label is enough; the state is spelled out as
// well as colored, which is what a tester and a screen reader both read.
func (p *settingsPages) toggle(c *ui.Context, label string, on bool, set func(bool)) {
	t := c.Theme()
	row := ui.ButtonBase(c).FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center).
		Background(t.Surface).Radius(12).Label(label)
	row.Children(func() {
		ui.Text(c, label).Grow(1).MinWidth(0).TextColor(t.Text)
		if on {
			ui.Text(c, "On").FontSize(13).TextColor(t.Accent)
		} else {
			ui.Text(c, "Off").FontSize(13).TextColor(t.TextMuted)
		}
	})
	if row.Clicked() {
		set(!on)
	}
}

// stepper draws a titled integer with decrease and increase buttons.
func (p *settingsPages) stepper(c *ui.Context, title string, value, min, max, step int, set func(int)) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf("%s: %d", title, value)).Grow(1).MinWidth(0).TextColor(t.Text)
		if kit.IconButton(c, icons.Minus, "Decrease "+title).Clicked() && value-step >= min {
			set(value - step)
		}
		if kit.IconButton(c, icons.Plus, "Increase "+title).Clicked() && value+step <= max {
			set(value + step)
		}
	})
}

func (p *settingsPages) updatePreferences(change func(*domainpreferences.Settings)) {
	if err := p.service.UpdatePreferences(change); err != nil {
		p.problem = "Could not save the setting."
		return
	}
	p.problem = ""
	if p.onAppearanceChange != nil {
		p.onAppearanceChange()
	}
}

func (p *settingsPages) updateTerminal(change func(*domainterminal.Settings)) {
	if err := p.service.UpdateTerminal(change); err != nil {
		p.problem = "Could not save the setting."
		return
	}
	p.problem = ""
}
