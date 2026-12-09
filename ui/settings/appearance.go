package settings

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	domaintheme "github.com/mslxl/natcatty/domain/model/theme"
	domain "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// appearanceArea is the appearance form: window themes, accent, icon, opacity,
// and the terminal's color scheme. The window-theme catalogs open in a bounded
// popup, and the 184-scheme terminal list is the only inner scroll viewport,
// placed last so it cannot trap the wheel above the fields it follows.
func appearanceArea(c *ui.Context, state *PreferencesState, themes *ThemesState,
	wallpaperCtl wallpaper.Controller, wallpaperAspect func() float64,
	m locales.Messages, t *ui.Theme) {
	sectionBody(c, t, func() {
		if state == nil {
			return
		}
		settings := state.Settings()

		languagePicker(c, state, m)

		themeLabels := []string{m.SettingsThemeSystem(), m.SettingsThemeLight(), m.SettingsThemeDark()}
		themeModes := []domain.ThemeMode{domain.ThemeSystem, domain.ThemeLight, domain.ThemeDark}
		themeLabel := themeLabels[indexOfModes(themeModes, settings.Appearance.ThemeMode)]
		fieldRow(c, state, m, t, domain.FieldThemeMode, m.SettingsThemeMode(), func() {
			if ui.Select(c, &themeLabel, themeLabels).Width(180).Changed() {
				state.Update(func(s *domain.Settings) {
					s.Appearance.ThemeMode = themeModes[indexOf(themeLabels, themeLabel)]
				})
				c.Invalidate()
			}
		})

		interfaceStylePicker(c, state, m, t, settings.Appearance.InterfaceStyle)

		presetPicker(c, state, m, t, domain.FieldLightTheme, m.SettingsLightTheme(),
			domaintheme.LightPresets(), settings.Appearance.LightTheme, func(s *domain.Settings, id string) {
				s.Appearance.LightTheme = id
			})
		presetPicker(c, state, m, t, domain.FieldDarkTheme, m.SettingsDarkTheme(),
			domaintheme.DarkPresets(), settings.Appearance.DarkTheme, func(s *domain.Settings, id string) {
				s.Appearance.DarkTheme = id
			})

		accentPicker(c, state, m, t, settings)

		opacityPicker(c, state, m, t, settings)

		iconPicker(c, state, m, t, settings)

		fieldRow(c, state, m, t, domain.FieldUIFont, m.SettingsUIFont(), func() {
			if ui.TextInput(c, state.Field(domain.FieldUIFont)).Width(230).Changed() {
				state.Update(func(s *domain.Settings) {
					s.Appearance.UIFont = state.FieldValue(domain.FieldUIFont)
				})
				c.Invalidate()
			}
		})

		followAppToggle(c, state, m, t, settings)
		// As the original's, a terminal that follows the app has no scheme of
		// its own to pick.
		if !settings.Appearance.FollowAppTerminalTheme {
			terminalPicker(c, state, themes, m, t, settings)
		}

		terminalFontPicker(c, state, m, t, settings.Appearance.TerminalFontFamily)
		size := settings.Appearance.TerminalFontSize
		fieldRow(c, state, m, t, domain.FieldTerminalFontSize, m.SettingsTerminalFontSize(), func() {
			if ui.NumberInput(c, &size, domain.MinTerminalFontSize, domain.MaxTerminalFontSize, 1).Width(110).Changed() {
				state.Update(func(s *domain.Settings) { s.Appearance.TerminalFontSize = size })
				c.Invalidate()
			}
		})
		checkboxRow(c, state, m, domain.FieldTerminalFontLigatures,
			m.SettingsTerminalFontLigatures(), !settings.Appearance.TerminalFontLigaturesOff,
			func(s *domain.Settings, value bool) {
				s.Appearance.TerminalFontLigaturesOff = !value
			})

		cursorLabels := []string{
			m.SettingsTerminalCursorBlock(),
			m.SettingsTerminalCursorBar(),
			m.SettingsTerminalCursorUnderline(),
		}
		cursorStyles := []domain.CursorStyle{
			domain.CursorBlock,
			domain.CursorBar,
			domain.CursorUnderline,
		}
		cursorLabel := cursorLabels[0]
		for index, style := range cursorStyles {
			if style == settings.Appearance.TerminalCursorStyle {
				cursorLabel = cursorLabels[index]
				break
			}
		}
		fieldRow(c, state, m, t, domain.FieldTerminalCursorStyle, m.SettingsTerminalCursorStyle(), func() {
			if ui.Select(c, &cursorLabel, cursorLabels).Width(140).Changed() {
				state.Update(func(s *domain.Settings) {
					s.Appearance.TerminalCursorStyle = cursorStyles[indexOf(cursorLabels, cursorLabel)]
				})
				c.Invalidate()
			}
		})

		blink := !settings.Appearance.TerminalCursorSteady
		fieldRow(c, state, m, t, domain.FieldTerminalCursorBlink, m.SettingsTerminalCursorBlink(), func() {
			if ui.Checkbox(c, &blink, "").Changed() {
				state.Update(func(s *domain.Settings) { s.Appearance.TerminalCursorSteady = !blink })
				c.Invalidate()
			}
		})

		cursorMotion := settings.Appearance.Motion.TerminalCursor
		animated := cursorMotion.Enabled
		fieldRow(c, state, m, t, domain.FieldTerminalCursorAnimation, m.SettingsTerminalCursorAnimation(), func() {
			if ui.Checkbox(c, &animated, "").Changed() {
				state.Update(func(s *domain.Settings) {
					s.Appearance.Motion.TerminalCursor.Enabled = animated
				})
				c.Invalidate()
			}
		})

		// The slider works in milliseconds; the stored value is a snapped
		// fraction of a second, the precision Normalize also enforces.
		lengthMillis := math.Round(cursorMotion.Length * 1000)
		fieldRow(c, state, m, t, domain.FieldTerminalCursorAnimationLength,
			m.SettingsTerminalCursorAnimationLength(), func() {
				if ui.Slider(c, &lengthMillis, 16, 1000).Width(220).Changed() {
					millis := math.Round(lengthMillis/10) * 10
					state.Update(func(s *domain.Settings) {
						s.Appearance.Motion.TerminalCursor.Length = millis / 1000
					})
					c.Invalidate()
				}
				ui.Text(c, strconv.Itoa(int(math.Round(lengthMillis)))+" ms").
					Width(56).TextColor(t.TextMuted)
			})

		trailPercent := math.Round(cursorMotion.TrailSize * 100)
		fieldRow(c, state, m, t, domain.FieldTerminalCursorTrailSize,
			m.SettingsTerminalCursorTrailSize(), func() {
				if ui.Slider(c, &trailPercent, 0, 100).Width(220).Changed() {
					state.Update(func(s *domain.Settings) {
						s.Appearance.Motion.TerminalCursor.TrailSize = math.Round(trailPercent) / 100
					})
					c.Invalidate()
				}
				ui.Text(c, strconv.Itoa(int(math.Round(trailPercent)))+" %").
					Width(48).TextColor(t.TextMuted)
			})

		// Every effect shares one field, so the row has one reset for the set.
		fieldRow(c, state, m, t, domain.FieldTerminalCursorVfx, m.SettingsTerminalCursorVfx(), func() {
			ui.Row(c).Wrap().Gap(12).Children(func() {
				for _, mode := range domain.CursorVfxModes() {
					mode := mode
					enabled := slices.Contains(cursorMotion.VfxModes, mode)
					if ui.Checkbox(c, &enabled, cursorVfxLabel(m, mode)).Changed() {
						state.Update(func(s *domain.Settings) {
							s.Appearance.Motion.TerminalCursor.VfxModes =
								domain.WithCursorVfx(s.Appearance.Motion.TerminalCursor.VfxModes, mode, enabled)
						})
						c.Invalidate()
					}
				}
			})
		})

		motionSection(c, state, m, t, settings)

		wallpaperSection(c, wallpaperCtl, wallpaperAspect, m, t)

		groupReset(c, m, t, m.SettingsAppearanceTitle(), func() bool {
			return state.ResetGroup(domain.GroupAppearance)
		}, true)
		saveProblem(c, state, m, t)
	})
}

// cursorVfxLabel names a cursor effect. The effect identifiers are proper
// names, so every catalog spells them the same way.
func cursorVfxLabel(m locales.Messages, mode string) string {
	switch mode {
	case domain.CursorVfxRailgun:
		return m.SettingsTerminalCursorVfxRailgun()
	case domain.CursorVfxTorpedo:
		return m.SettingsTerminalCursorVfxTorpedo()
	case domain.CursorVfxPixiedust:
		return m.SettingsTerminalCursorVfxPixiedust()
	case domain.CursorVfxSonicboom:
		return m.SettingsTerminalCursorVfxSonicboom()
	case domain.CursorVfxRipple:
		return m.SettingsTerminalCursorVfxRipple()
	case domain.CursorVfxWireframe:
		return m.SettingsTerminalCursorVfxWireframe()
	default:
		return mode
	}
}

// presetPicker is one built-in window-theme catalog. The trigger previews the
// current theme with its own colors; the popup lists all 62 in a bounded
// scroll, so the catalog never stretches the form.
func presetPicker(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme,
	field domain.Field, label string, presets []domaintheme.Preset, selected string,
	assign func(*domain.Settings, string)) {
	fieldRow(c, state, m, t, field, label, func() {
		current := selected
		sel := ui.SelectBase(c, &current)
		preset, _ := findPreset(presets, selected)
		kit.PreviewTrigger(c, sel.Trigger, preset.Name,
			uitheme.PresetBackground(preset), uitheme.PresetForeground(preset))
		sel.Popup(func(panel ui.Element) {
			panel.Padding(4).Background(t.Surface).Border(1, t.Border)
			ui.Scroll(c).Height(260).Width(280).Children(func() {
				ui.Column(c).Gap(2).FillWidth().Children(func() {
					for _, option := range presets {
						option := option
						item := sel.Item(option.ID).Padding(4, 8).
							Background(uitheme.PresetBackground(option)).
							TextColor(uitheme.PresetForeground(option))
						if item.Highlighted() {
							item = item.Border(1, t.Accent)
						}
						item.Children(func() {
							ui.Text(c, option.Name).FontSize(kit.M(c).Font.Callout).
								TextColor(uitheme.PresetForeground(option))
						})
					}
				})
			})
		})
		if sel.Trigger.Changed() {
			state.Update(func(s *domain.Settings) { assign(s, current) })
			c.Invalidate()
		}
	})
}

// findPreset returns the preset with id from a light or dark catalog.
func findPreset(presets []domaintheme.Preset, id string) (domaintheme.Preset, bool) {
	for _, preset := range presets {
		if preset.ID == id {
			return preset, true
		}
	}
	return domaintheme.Preset{}, false
}

// accentPicker offers the original's eighteen presets and the free-form HSL
// token. A preset selects the custom-accent mode, because that is what the
// original did when a swatch was clicked.
func accentPicker(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme,
	settings domain.Settings) {
	accent := settings.Appearance.AccentMode == domain.AccentCustom
	checkboxRow(c, state, m, domain.FieldAccentMode, m.SettingsAccentMode(), accent,
		func(s *domain.Settings, value bool) {
			if value {
				s.Appearance.AccentMode = domain.AccentCustom
			} else {
				s.Appearance.AccentMode = domain.AccentTheme
			}
		})
	kit.FormRow(c, m.SettingsAccentPresets(), func() {
		ui.Row(c).Wrap().Gap(6).FillWidth().Children(func() {
			for _, preset := range domaintheme.Accents() {
				preset := preset
				selected := settings.Appearance.AccentMode == domain.AccentCustom &&
					strings.EqualFold(settings.Appearance.AccentColor, preset.HSL)
				if kit.Swatch(c, accentName(m, preset.Name), uitheme.AccentColor(preset.HSL),
					uitheme.AccentText(preset.HSL), selected).Clicked() {
					state.Update(func(s *domain.Settings) {
						s.Appearance.AccentMode = domain.AccentCustom
						s.Appearance.AccentColor = preset.HSL
					})
					c.Invalidate()
				}
			}
		})
	})
	fieldRow(c, state, m, t, domain.FieldAccentColor, m.SettingsAccentColor(), func() {
		if ui.TextInput(c, state.Field(domain.FieldAccentColor)).Width(230).Changed() {
			state.Update(func(s *domain.Settings) {
				s.Appearance.AccentColor = state.FieldValue(domain.FieldAccentColor)
			})
			c.Invalidate()
		}
	})
}

// opacityPicker pairs the continuous slider with the original's 100/85/70
// quick choices. The slider writes two decimal places, the precision the
// preference already stores.
func opacityPicker(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme,
	settings domain.Settings) {
	opacity := settings.Appearance.WindowOpacity
	fieldRow(c, state, m, t, domain.FieldWindowOpacity, m.SettingsWindowOpacity(), func() {
		if ui.Slider(c, &opacity, domain.MinWindowOpacity, 1).Width(220).Changed() {
			value := math.Round(opacity*100) / 100
			state.Update(func(s *domain.Settings) { s.Appearance.WindowOpacity = value })
			c.Invalidate()
		}
		ui.Text(c, m.SettingsWindowOpacityValue(strconv.Itoa(int(math.Round(opacity*100))))).
			Width(42).TextColor(t.TextMuted)
		for _, value := range []float64{1, 0.85, 0.7} {
			value := value
			wanted := int(math.Round(value * 100))
			button := ui.Button(c, m.SettingsWindowOpacityValue(strconv.Itoa(wanted))).FontSize(kit.M(c).Font.Caption)
			if math.Abs(opacity-value) < 0.001 {
				button = button.Background(t.Accent).TextColor(t.AccentText)
			}
			if button.Clicked() {
				state.Update(func(s *domain.Settings) { s.Appearance.WindowOpacity = value })
				c.Invalidate()
			}
		}
	})
}

// iconPicker shows the original's three icon groups, each variant as a tile
// with its artwork above its name. Without artwork the tiles show names only.
func iconPicker(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme,
	settings domain.Settings) {
	kit.FormRowDetail(c, m.SettingsAppIcon(), func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, iconVariantName(m, settings.Appearance.AppIcon)).
				FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
			resetField(c, state, m, domain.FieldAppIcon)
		})
	}, func() {
		ui.Column(c).Gap(6).FillWidth().Children(func() {
			for _, group := range domaintheme.IconGroupOrder() {
				ui.Text(c, iconGroupName(m, group)).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
				ui.Row(c).Wrap().Gap(6).FillWidth().Children(func() {
					for _, variant := range domaintheme.IconVariantsInGroup(group) {
						variant := variant
						if iconTile(c, t, iconVariantName(m, variant.ID), state.iconThumb(variant.ID),
							variant.ID == settings.Appearance.AppIcon).Clicked() {
							state.Update(func(s *domain.Settings) { s.Appearance.AppIcon = variant.ID })
							c.Invalidate()
						}
					}
				})
			}
		})
	})
}

// iconTile is one app-icon choice: its artwork and its name, with an accent
// ring when chosen, shaded on hover as a ListRow.
func iconTile(c *ui.Context, t *ui.Theme, name string, thumb *ui.Bitmap, chosen bool) ui.Element {
	tile := ui.ButtonBase(c).Label(name).Tooltip(name).Width(108).Padding(8, 4).
		Radius(kit.M(c).Radius.Card).Border(1, t.Border).Background(t.Surface).
		Justify(ui.Center).TextColor(t.Text)
	switch {
	case chosen:
		tile.Border(2, t.Accent).Background(t.Accent.Alpha(0.08))
	case tile.Hovered():
		tile.Background(kit.Muted(t)).Border(1, t.Border.Mix(t.Text, 0.15))
	}
	tile.Children(func() {
		ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if thumb != nil {
				ui.Image(c, thumb).Width(40).Height(40).Shrink(0)
			}
			ui.Text(c, name).FontSize(kit.M(c).Font.Caption).SingleLine().MaxWidth(100)
		})
	})
	return tile
}

// followAppToggle is the original's "Follow application theme": the terminal
// takes the scheme matched to the window's theme, light or dark.
func followAppToggle(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme,
	settings domain.Settings) {
	follow := settings.Appearance.FollowAppTerminalTheme
	checkboxRow(c, state, m, domain.FieldFollowAppTerminalTheme, m.SettingsFollowAppTerminalTheme(), follow,
		func(s *domain.Settings, value bool) { s.Appearance.FollowAppTerminalTheme = value })
	ui.Text(c, m.SettingsFollowAppTerminalThemeDescription()).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
}

// terminalPicker is the scheme list and its import control. Imported schemes
// are ordinary entries, and a successful import also selects one.
func terminalPicker(c *ui.Context, state *PreferencesState, themes *ThemesState,
	m locales.Messages, t *ui.Theme, settings domain.Settings) {
	if themes == nil {
		fieldRow(c, state, m, t, domain.FieldTerminalTheme, m.SettingsTerminalTheme(), func() {
			if ui.TextInput(c, state.Field(domain.FieldTerminalTheme)).Width(230).Changed() {
				state.Update(func(s *domain.Settings) {
					s.Appearance.TerminalTheme = state.FieldValue(domain.FieldTerminalTheme)
				})
				c.Invalidate()
			}
		})
		return
	}
	kit.FormRow(c, m.SettingsTerminalTheme(), func() {
		current := settings.Appearance.TerminalTheme
		sel := ui.SelectBase(c, &current)
		scheme, _ := findTerminalTheme(themes.Themes(), current)
		sel.Trigger.Width(250).Height(32).Padding(4, 8).
			Border(1, t.Border).Background(uitheme.TerminalBackground(scheme)).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(18).Height(18).Radius(3).
					Background(uitheme.TerminalForeground(scheme)).Border(1, t.TextMuted)
				ui.Text(c, scheme.Name).FontSize(kit.M(c).Font.Callout).
					TextColor(uitheme.TerminalForeground(scheme))
			})
		})
		sel.Popup(func(panel ui.Element) {
			panel.Padding(4).Background(t.Surface).Border(1, t.Border)
			ui.Column(c).Gap(4).Width(290).Children(func() {
				if ui.TextInput(c, themes.Filter()).
					Placeholder(m.SettingsTerminalThemeFilter()).FillWidth().Changed() {
					c.Invalidate()
				}
				visible := themes.Filtered()
				if len(visible) == 0 {
					ui.Text(c, m.SettingsTerminalThemeNoResults(strings.TrimSpace(*themes.Filter()))).
						FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
					return
				}
				ui.Scroll(c).Height(260).FillWidth().Children(func() {
					ui.Column(c).Gap(2).FillWidth().Children(func() {
						for _, option := range visible {
							option := option
							item := sel.Item(option.ID).Padding(4, 8).
								Background(uitheme.TerminalBackground(option)).
								TextColor(uitheme.TerminalForeground(option))
							if item.Highlighted() {
								item = item.Border(1, t.Accent)
							}
							item.Children(func() {
								ui.Text(c, option.Name).FontSize(kit.M(c).Font.Callout).
									TextColor(uitheme.TerminalForeground(option))
							})
						}
					})
				})
			})
		})
		if sel.Trigger.Changed() {
			state.Update(func(s *domain.Settings) { s.Appearance.TerminalTheme = current })
			c.Invalidate()
		}
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if kit.SecondaryButton(c, "", m.SettingsTerminalThemeImport()).Clicked() {
				themes.RequestImport()
			}
			if !state.IsDefault(domain.FieldTerminalTheme) {
				if kit.GhostButton(c, "", m.SettingsReset()).Clicked() {
					state.ResetField(domain.FieldTerminalTheme)
					c.Invalidate()
				}
			}
			ui.Text(c, m.SettingsThemeCount(len(themes.Themes()))).
				FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		})
		importStatus(c, themes, m, t)
	})
}

// findTerminalTheme returns the scheme with id, falling back to the default
// scheme so the trigger always shows a readable preview.
func findTerminalTheme(themes []domaintheme.TerminalTheme, id string) (domaintheme.TerminalTheme, bool) {
	for _, scheme := range themes {
		if scheme.ID == id {
			return scheme, true
		}
	}
	if fallback, ok := domaintheme.LookupTerminalTheme(id); ok {
		return fallback, true
	}
	fallback, _ := domaintheme.LookupTerminalTheme(domaintheme.DefaultTerminalTheme)
	return fallback, false
}

func importStatus(c *ui.Context, themes *ThemesState, m locales.Messages, t *ui.Theme) {
	switch themes.Problem() {
	case ThemeImportOK:
		ui.Text(c, m.SettingsTerminalThemeImported(themes.ImportedName())).
			FontSize(kit.M(c).Font.Footnote).TextColor(t.Success)
	case ThemeImportInvalid:
		ui.Text(c, m.SettingsTerminalThemeImportInvalid()).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
	case ThemeImportFailed:
		ui.Text(c, m.SettingsTerminalThemeImportFailed()).FontSize(kit.M(c).Font.Footnote).TextColor(uitheme.DangerText(t))
	}
}

func accentName(m locales.Messages, name string) string {
	switch name {
	case "Sky":
		return m.SettingsAccentSky()
	case "Blue":
		return m.SettingsAccentBlue()
	case "Indigo":
		return m.SettingsAccentIndigo()
	case "Violet":
		return m.SettingsAccentViolet()
	case "Purple":
		return m.SettingsAccentPurple()
	case "Fuchsia":
		return m.SettingsAccentFuchsia()
	case "Pink":
		return m.SettingsAccentPink()
	case "Rose":
		return m.SettingsAccentRose()
	case "Red":
		return m.SettingsAccentRed()
	case "Orange":
		return m.SettingsAccentOrange()
	case "Amber":
		return m.SettingsAccentAmber()
	case "Yellow":
		return m.SettingsAccentYellow()
	case "Lime":
		return m.SettingsAccentLime()
	case "Green":
		return m.SettingsAccentGreen()
	case "Emerald":
		return m.SettingsAccentEmerald()
	case "Teal":
		return m.SettingsAccentTeal()
	case "Cyan":
		return m.SettingsAccentCyan()
	case "Slate":
		return m.SettingsAccentSlate()
	default:
		return name
	}
}

func iconVariantName(m locales.Messages, id string) string {
	switch id {
	case "original":
		return m.SettingsAppIconOriginal()
	case "bright":
		return m.SettingsAppIconBright()
	case "dark":
		return m.SettingsAppIconDark()
	case "colorful":
		return m.SettingsAppIconColorful()
	case "high-contrast":
		return m.SettingsAppIconHighContrast()
	case "white-navy":
		return m.SettingsAppIconWhiteNavy()
	case "white-sky":
		return m.SettingsAppIconWhiteSky()
	case "white-rose":
		return m.SettingsAppIconWhiteRose()
	case "white-emerald":
		return m.SettingsAppIconWhiteEmerald()
	case "white-amber":
		return m.SettingsAppIconWhiteAmber()
	case "white-violet":
		return m.SettingsAppIconWhiteViolet()
	case "rainbow":
		return m.SettingsAppIconRainbow()
	default:
		return id
	}
}

func iconGroupName(m locales.Messages, group domaintheme.IconGroup) string {
	switch group {
	case "classic":
		return m.SettingsAppIconGroupClassic()
	case "white":
		return m.SettingsAppIconGroupWhite()
	case "special":
		return m.SettingsAppIconGroupSpecial()
	default:
		return string(group)
	}
}

// terminalFontPicker chooses the terminal font from the original's catalog of
// monospace fonts. A family typed by hand in an older version stays listed
// last, so opening the picker never changes it.
func terminalFontPicker(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme, setting string) {
	fieldRow(c, state, m, t, domain.FieldTerminalFontFamily, m.SettingsTerminalFontFamily(), func() {
		fonts := domain.TerminalFonts()
		labels := make([]string, 0, len(fonts)+1)
		current := setting
		for _, font := range fonts {
			labels = append(labels, font.Name)
			if font.ID == setting {
				current = font.Name
			}
		}
		if _, ok := domain.LookupTerminalFont(setting); !ok && setting != "" {
			labels = append(labels, setting)
		}
		chosen := current
		if ui.Select(c, &chosen, labels).Width(230).Changed() && chosen != current {
			id := chosen
			for _, font := range fonts {
				if font.Name == chosen {
					id = font.ID
				}
			}
			state.Update(func(s *domain.Settings) { s.Appearance.TerminalFontFamily = id })
			c.Invalidate()
		}
	})
}

// languagePicker is the app's language, first in Appearance as in the
// original's Settings. The app keeps it, not the preferences document, so it
// has no reset.
func languagePicker(c *ui.Context, state *PreferencesState, m locales.Messages) {
	if state.requestLocale == nil {
		return
	}
	current := c.Locale()
	if current == "" {
		current = locales.Tags()[0]
	}
	labels := make([]string, 0, len(locales.Tags()))
	for _, tag := range locales.Tags() {
		labels = append(labels, i18n.Autonym(tag))
	}
	chosen := i18n.Autonym(current)
	kit.FormRow(c, m.NavLanguage(), func() {
		if ui.Select(c, &chosen, labels).Width(180).Changed() {
			for index, label := range labels {
				if label == chosen && locales.Tags()[index] != current {
					state.requestLocale(locales.Tags()[index])
					c.Invalidate()
				}
			}
		}
	})
}

// interfaceStylePicker chooses the Interface Style: the sizes, materials,
// and layout the windows draw with, apart from the colors. It applies to
// this device only.
func interfaceStylePicker(c *ui.Context, state *PreferencesState, m locales.Messages, t *ui.Theme,
	current domain.InterfaceStyle) {
	styles := []domain.InterfaceStyle{domain.InterfaceClassic, domain.InterfaceMacOS}
	labels := []string{m.SettingsInterfaceStyleClassic(), m.SettingsInterfaceStyleMacOS()}
	label := labels[max(slices.Index(styles, current), 0)]
	fieldRow(c, state, m, t, domain.FieldInterfaceStyle, m.SettingsInterfaceStyle(), func() {
		c.Key("settings-interface-style")
		if ui.Select(c, &label, labels).Width(180).Label(m.SettingsInterfaceStyle()).Changed() {
			chosen := styles[max(slices.Index(labels, label), 0)]
			state.Update(func(s *domain.Settings) { s.Appearance.InterfaceStyle = chosen })
			c.Invalidate()
		}
	})
}
