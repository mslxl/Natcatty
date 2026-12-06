package settings

import (
	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	uitheme "github.com/mslxl/natcatty/ui/theme"
)

func terminalSection(c *ui.Context, state *TerminalState, prefs *PreferencesState,
	m locales.Messages, t *ui.Theme) {
	settings := state.Settings()
	sectionBody(c, t, func() {
		if prefs != nil {
			localShellSection(c, prefs, m, t)
			// Shift+Enter is a Terminal preference even though the typed
			// document keeps it beside the terminal appearance fields, so the
			// row is edited here through the preferences service.
			shiftEnter := !prefs.Settings().Appearance.TerminalShiftEnterPlain
			checkboxRow(c, prefs, m, domainpreferences.FieldTerminalShiftEnter,
				m.SettingsTerminalShiftEnter(), shiftEnter, func(s *domainpreferences.Settings, value bool) {
					s.Appearance.TerminalShiftEnterPlain = !value
				})
			ui.Text(c, m.SettingsTerminalShiftEnterDescription()).
				FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted)
		}

		renderLocalExitSection(c, state, settings, m, t)

		ui.Text(c, m.SettingsTerminalLoggingTitle()).Bold()
		ui.Text(c, m.SettingsTerminalLoggingDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)

		enabled := settings.LoggingEnabled
		if ui.Checkbox(c, &enabled, m.SettingsLogEnabled()).Changed() {
			state.SetLoggingEnabled(enabled)
			c.Invalidate()
		}

		kit.FormRow(c, m.SettingsLogDirectory(), func() {
			input := ui.TextInput(c, state.Directory()).Width(320)
			if input.Changed() {
				state.SetLogDirectory(*state.Directory())
				c.Invalidate()
			}
		})

		formatLabels, formats := logFormatOptions(m)
		formatLabel := labelForFormat(formatLabels, formats, settings.LogFormat)
		kit.FormRow(c, m.SettingsLogFormat(), func() {
			if ui.Select(c, &formatLabel, formatLabels).Width(160).Changed() {
				state.SetLogFormat(formats[indexOf(formatLabels, formatLabel)])
				c.Invalidate()
			}
		})

		timestamps := settings.LogTimestamps
		if ui.Checkbox(c, &timestamps, m.SettingsLogTimestamps()).Changed() {
			state.SetLogTimestamps(timestamps)
			c.Invalidate()
		}

		ui.Text(c, m.SettingsOSC52Title()).Bold()
		ui.Text(c, m.SettingsOSC52Description()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		accessLabels, accesses := osc52Options(m)
		accessLabel := labelForAccess(accessLabels, accesses, settings.OSC52)
		if ui.Select(c, &accessLabel, accessLabels).Label(m.SettingsOSC52Title()).Width(180).Changed() {
			state.SetOSC52(accesses[indexOf(accessLabels, accessLabel)])
			c.Invalidate()
		}

		ui.Text(c, m.SettingsOSCNotificationsTitle()).Bold()
		ui.Text(c, m.SettingsOSCNotificationsDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		modeLabels, modes := notificationOptions(m)
		modeLabel := labelForMode(modeLabels, modes, settings.OSCNotifications)
		if ui.Select(c, &modeLabel, modeLabels).Label(m.SettingsOSCNotificationsTitle()).Width(180).Changed() {
			state.SetOSCNotifications(modes[indexOf(modeLabels, modeLabel)])
			c.Invalidate()
		}

		ui.Text(c, m.SettingsDynamicTabTitle()).Bold()
		ui.Text(c, m.SettingsDynamicTabTitleDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		titleLabels, titleModes := dynamicTabTitleOptions(m)
		titleLabel := labelForDynamicTabTitle(titleLabels, titleModes, settings.DynamicTabTitleMode)
		if ui.Select(c, &titleLabel, titleLabels).Label(m.SettingsDynamicTabTitle()).Width(180).Changed() {
			state.SetDynamicTabTitleMode(titleModes[indexOf(titleLabels, titleLabel)])
			c.Invalidate()
		}

		ui.Text(c, m.SettingsRawTerminalModeTitle()).Bold()
		ui.Text(c, m.SettingsRawTerminalModeDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		lensTerminal := !settings.RawTerminalMode
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			changed := ui.Checkbox(c, &lensTerminal, m.SettingsRawTerminalModeEnabled()).Changed()
			kit.IconSized(c, icons.WandSparkles, 14).TextColor(t.Accent).Tooltip("Beta")
			if changed {
				state.SetRawTerminalMode(!lensTerminal)
				c.Invalidate()
			}
		})

		renderPowerUxSection(c, state, settings, m, t)
		renderRetentionSection(c, state, settings, m, t)

		ui.Text(c, m.SettingsTerminalEncoding()).Bold()
		encodingLabels := make([]string, 0, len(domainterminal.SupportedEncodings()))
		encodings := domainterminal.SupportedEncodings()
		for _, encoding := range encodings {
			encodingLabels = append(encodingLabels, locales.EncodingLabel(m, encoding))
		}
		encodingLabel := locales.EncodingLabel(m, settings.Encoding)
		if ui.Select(c, &encodingLabel, encodingLabels).Label(m.SettingsTerminalEncoding()).Width(160).Changed() {
			for index, label := range encodingLabels {
				if label == encodingLabel {
					state.SetEncoding(encodings[index])
					break
				}
			}
			c.Invalidate()
		}

		ui.Text(c, m.SettingsPasteProtection()).Bold()
		protection := settings.PasteProtection
		if ui.Checkbox(c, &protection, m.SettingsPasteProtection()).Changed() {
			state.SetPasteProtection(protection)
			c.Invalidate()
		}
		minLines := float64(domainterminal.NormalizePasteMinLines(settings.PasteMinLines))
		kit.FormRow(c, m.SettingsPasteMinLines(), func() {
			if ui.NumberInput(c, &minLines, 1, 1000, 1).Width(96).Changed() {
				state.SetPasteMinLines(int(minLines))
				c.Invalidate()
			}
		})

		copyOnSelect := settings.CopyOnSelect
		if ui.Checkbox(c, &copyOnSelect, m.SettingsCopyOnSelect()).Changed() {
			state.SetCopyOnSelect(copyOnSelect)
			c.Invalidate()
		}

		dropLabels := []string{m.SettingsDropInsert(), m.SettingsDropUpload()}
		dropActions := []domainterminal.DropAction{domainterminal.DropInsert, domainterminal.DropUpload}
		dropLabel := dropLabels[0]
		if settings.DropAction == domainterminal.DropUpload {
			dropLabel = dropLabels[1]
		}
		kit.FormRow(c, m.SettingsDropAction(), func() {
			if ui.Select(c, &dropLabel, dropLabels).Width(180).Changed() {
				for index, label := range dropLabels {
					if label == dropLabel {
						state.SetDropAction(dropActions[index])
						break
					}
				}
				c.Invalidate()
			}
		})

		ui.Text(c, m.SettingsLegacyAlgorithmsTitle()).Bold()
		ui.Text(c, m.SettingsLegacyAlgorithmsDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
		legacyAlgorithms := settings.LegacyAlgorithms
		if ui.Checkbox(c, &legacyAlgorithms, m.SettingsLegacyAlgorithmsEnabled()).Changed() {
			state.SetLegacyAlgorithms(legacyAlgorithms)
			c.Invalidate()
		}

		if state.Problem() {
			ui.Text(c, m.SettingsTerminalSaveFailed()).TextColor(uitheme.DangerText(t)).FontSize(kit.M(c).Font.Footnote)
		}
	})
}

// localShellSection edits the custom shell for local Sessions. The path is
// validated by resolving it through PATH, never by running it, and the
// resolved command is shown so a path that will silently fall back is visible
// before a Session opens.
func localShellSection(c *ui.Context, prefs *PreferencesState, m locales.Messages, t *ui.Theme) {
	shell := prefs.Settings().Appearance.LocalShell.Normalized()
	ui.Text(c, m.SettingsLocalShellTitle()).Bold()
	ui.Text(c, m.SettingsLocalShellDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)

	fieldRow(c, prefs, m, t, domainpreferences.FieldLocalShell, m.SettingsLocalShellPath(), func() {
		input := ui.TextInput(c, prefs.Field(domainpreferences.FieldLocalShell)).Width(320)
		if input.Changed() {
			value := prefs.FieldValue(domainpreferences.FieldLocalShell)
			prefs.Update(func(s *domainpreferences.Settings) {
				s.Appearance.LocalShell.Path = value
			})
			c.Invalidate()
		}
	})
	fieldRow(c, prefs, m, t, domainpreferences.FieldLocalShellArgs, m.SettingsLocalShellArguments(), func() {
		input := ui.TextInput(c, prefs.Field(domainpreferences.FieldLocalShellArgs)).Width(320)
		if input.Changed() {
			value := prefs.FieldValue(domainpreferences.FieldLocalShellArgs)
			prefs.Update(func(s *domainpreferences.Settings) {
				s.Appearance.LocalShell.Args = value
			})
			c.Invalidate()
		}
	})

	command, fallback := shell.Command(appsession.LocalShellExists)
	kit.FormRow(c, m.SettingsLocalShellResolved(), func() {
		switch {
		case fallback:
			ui.Text(c, m.SettingsLocalShellMissing(shell.Path)).TextColor(uitheme.DangerText(t))
		case len(command) == 0:
			ui.Text(c, m.SettingsLocalShellOsDefault()).TextColor(t.TextMuted)
		default:
			ui.Text(c, domainpreferences.FormatArgs(command))
		}
	})
	ui.Text(c, m.SettingsLocalShellArgumentsDescription()).
		FontSize(kit.M(c).Font.Caption2).TextColor(t.TextMuted)
}

// renderPowerUxSection draws autocomplete, keyword highlighting, and the
// Session statistics switch. It is separate from the logging and encoding
// controls so each group changes for its own reasons.
func renderPowerUxSection(c *ui.Context, state *TerminalState,
	settings domainterminal.Settings, m locales.Messages, t *ui.Theme) {
	ui.Text(c, m.SettingsAutocompleteTitle()).Bold()
	ui.Text(c, m.SettingsAutocompleteDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)

	autocomplete := settings.AutocompleteEnabled
	if ui.Checkbox(c, &autocomplete, m.SettingsAutocompleteEnabled()).Changed() {
		state.SetAutocompleteEnabled(autocomplete)
		c.Invalidate()
	}
	popup := settings.AutocompletePopupMenu
	if ui.Checkbox(c, &popup, m.SettingsAutocompletePopupMenu()).Changed() {
		state.SetAutocompletePopupMenu(popup)
		c.Invalidate()
	}
	ghost := settings.AutocompleteGhostText
	if ui.Checkbox(c, &ghost, m.SettingsAutocompleteGhostText()).Changed() {
		state.SetAutocompleteGhostText(ghost)
		c.Invalidate()
	}
	minChars := float64(domainterminal.NormalizeAutocompleteMinChars(settings.AutocompleteMinChars))
	kit.FormRow(c, m.SettingsAutocompleteMinChars(), func() {
		if ui.NumberInput(c, &minChars, 1,
			float64(domainterminal.MaxAutocompleteMinChars), 1).Width(96).Changed() {
			state.SetAutocompleteMinChars(int(minChars))
			c.Invalidate()
		}
	})
	maxSuggestions := float64(domainterminal.NormalizeAutocompleteMaxSuggestions(settings.AutocompleteMaxSuggestions))
	kit.FormRow(c, m.SettingsAutocompleteMaxSuggestions(), func() {
		if ui.NumberInput(c, &maxSuggestions, 1,
			float64(domainterminal.MaxAutocompleteMaxSuggestions), 1).Width(96).Changed() {
			state.SetAutocompleteMaxSuggestions(int(maxSuggestions))
			c.Invalidate()
		}
	})
	debounce := float64(domainterminal.NormalizeAutocompleteDebounce(settings.AutocompleteDebounceMs))
	kit.FormRow(c, m.SettingsAutocompleteDebounce(), func() {
		if ui.NumberInput(c, &debounce, 0, 5000, 10).Width(96).Changed() {
			state.SetAutocompleteDebounceMs(int(debounce))
			c.Invalidate()
		}
	})
	scopeLabels, scopes := autocompleteScopeOptions(m)
	scopeLabel := labelForScope(scopeLabels, scopes, settings.AutocompleteHistoryScope)
	kit.FormRow(c, m.SettingsAutocompleteHistoryScope(), func() {
		if ui.Select(c, &scopeLabel, scopeLabels).Width(180).Changed() {
			state.SetAutocompleteHistoryScope(scopes[indexOf(scopeLabels, scopeLabel)])
			c.Invalidate()
		}
	})

	ui.Text(c, m.SettingsKeywordHighlightTitle()).Bold()
	ui.Text(c, m.SettingsKeywordHighlightDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	highlight := settings.KeywordHighlightEnabled
	if ui.Checkbox(c, &highlight, m.SettingsKeywordHighlightEnabled()).Changed() {
		state.SetKeywordHighlightEnabled(highlight)
		c.Invalidate()
	}
	for _, rule := range settings.KeywordHighlightRules {
		rule := rule
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Start).Children(func() {
			ruleEnabled := rule.Enabled
			ui.Column(c).Width(180).Children(func() {
				if ui.Checkbox(c, &ruleEnabled, keywordRuleLabel(m, rule.ID)).Changed() {
					state.SetKeywordHighlightRuleEnabled(rule.ID, ruleEnabled)
					c.Invalidate()
				}
				ui.Text(c, rule.Color).FontSize(kit.M(c).Font.Caption2).TextColor(t.TextMuted)
			})
			kit.FormRow(c, m.SettingsKeywordHighlightPatterns(), func() {
				patterns := state.RulePatterns(rule.ID)
				if ui.TextArea(c, patterns).Width(420).Height(56).Changed() {
					if !state.SetRulePatterns(rule.ID, *patterns) {
						c.Invalidate()
					}
				}
			})
		})
	}

}

// renderLocalExitSection toggles whether a local shell's normal exit closes
// its Tab instead of keeping the ended screen.
func renderLocalExitSection(c *ui.Context, state *TerminalState,
	settings domainterminal.Settings, m locales.Messages, t *ui.Theme) {
	ui.Text(c, m.SettingsLocalExitTitle()).Bold()
	ui.Text(c, m.SettingsLocalExitDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	closeOnExit := settings.LocalAutoCloseOnExit
	if ui.Checkbox(c, &closeOnExit, m.SettingsLocalExitCloseOnExit()).Changed() {
		state.SetLocalAutoCloseOnExit(closeOnExit)
		c.Invalidate()
	}
}

// renderHistoryCaptureSection toggles the session-scoped shell hook that
// raises command capture to Tier 1. Turning it off leaves native OSC 133/7 and
// typed-input capture in place.
func renderHistoryCaptureSection(c *ui.Context, state *TerminalState,
	settings domainterminal.Settings, m locales.Messages, t *ui.Theme) {
	ui.Text(c, m.SettingsHistoryCaptureHookTitle()).Bold()
	ui.Text(c, m.SettingsHistoryCaptureHookDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)
	enabled := settings.HistoryCaptureHookEnabled
	if ui.Checkbox(c, &enabled, m.SettingsHistoryCaptureHookEnabled()).Changed() {
		state.SetHistoryCaptureHookEnabled(enabled)
		c.Invalidate()
	}
}

// renderRetentionSection draws the Connection Log retention bounds. The count
// and age fields are edited independently; each save carries the other
// field's current value so an edit never silently resets its neighbour.
// Command History has no automatic count/day retention.
func renderRetentionSection(c *ui.Context, state *TerminalState,
	settings domainterminal.Settings, m locales.Messages, t *ui.Theme) {
	ui.Text(c, m.SettingsRetentionTitle()).Bold()
	ui.Text(c, m.SettingsRetentionDescription()).FontSize(kit.M(c).Font.Footnote).TextColor(t.TextMuted)

	logCount := float64(domainterminal.NormalizeRetentionCount(settings.ConnectionLogRetentionCount))
	kit.FormRow(c, m.SettingsConnectionLogRetentionCount(), func() {
		if ui.NumberInput(c, &logCount, 0,
			float64(domainterminal.MaxRetentionCount), 100).Width(120).Changed() {
			state.SetConnectionLogRetention(int(logCount), settings.ConnectionLogRetentionDays)
			c.Invalidate()
		}
	})
	logDays := float64(domainterminal.NormalizeRetentionDays(settings.ConnectionLogRetentionDays))
	kit.FormRow(c, m.SettingsConnectionLogRetentionDays(), func() {
		if ui.NumberInput(c, &logDays, 0,
			float64(domainterminal.MaxRetentionDays), 1).Width(120).Changed() {
			state.SetConnectionLogRetention(settings.ConnectionLogRetentionCount, int(logDays))
			c.Invalidate()
		}
	})
}

func logFormatOptions(m locales.Messages) ([]string, []domainterminal.LogFormat) {
	return []string{m.SessionLogFormatText(), m.SessionLogFormatRaw(), m.SessionLogFormatHTML()},
		[]domainterminal.LogFormat{
			domainterminal.LogFormatText,
			domainterminal.LogFormatRaw,
			domainterminal.LogFormatHTML,
		}
}

func osc52Options(m locales.Messages) ([]string, []domainterminal.ClipboardAccess) {
	return []string{
			m.SettingsOSC52Off(),
			m.SettingsOSC52WriteOnly(),
			m.SettingsOSC52ReadWrite(),
			m.SettingsOSC52Prompt(),
		},
		[]domainterminal.ClipboardAccess{
			domainterminal.ClipboardOff,
			domainterminal.ClipboardWriteOnly,
			domainterminal.ClipboardReadWrite,
			domainterminal.ClipboardPrompt,
		}
}

func dynamicTabTitleOptions(m locales.Messages) ([]string, []domainterminal.DynamicTabTitleMode) {
	return []string{
			m.SettingsDynamicTabTitleOff(),
			m.SettingsDynamicTabTitleAgents(),
			m.SettingsDynamicTabTitleAll(),
		},
		[]domainterminal.DynamicTabTitleMode{
			domainterminal.DynamicTabTitleOff,
			domainterminal.DynamicTabTitleAgents,
			domainterminal.DynamicTabTitleAll,
		}
}

func notificationOptions(m locales.Messages) ([]string, []domainterminal.NotificationMode) {
	return []string{
			m.SettingsOSCNotificationsOff(),
			m.SettingsOSCNotificationsUnfocused(),
			m.SettingsOSCNotificationsAlways(),
		},
		[]domainterminal.NotificationMode{
			domainterminal.NotificationOff,
			domainterminal.NotificationUnfocused,
			domainterminal.NotificationAlways,
		}
}

// keywordRuleLabel resolves a rule's display name. The domain catalog carries
// machine IDs only, as ADR-0009 requires; an unknown ID (a user rule) shows as
// itself.
func keywordRuleLabel(m locales.Messages, id string) string {
	switch id {
	case "error":
		return m.SettingsKeywordHighlightRuleError()
	case "warning":
		return m.SettingsKeywordHighlightRuleWarning()
	case "ok":
		return m.SettingsKeywordHighlightRuleOK()
	case "info":
		return m.SettingsKeywordHighlightRuleInfo()
	case "debug":
		return m.SettingsKeywordHighlightRuleDebug()
	case "ip-mac":
		return m.SettingsKeywordHighlightRuleIPMAC()
	case "unix-path":
		return m.SettingsKeywordHighlightRuleUnixPath()
	default:
		return id
	}
}

func autocompleteScopeOptions(m locales.Messages) ([]string, []domainterminal.AutocompleteHistoryScope) {
	return []string{
			m.SettingsAutocompleteScopeHost(),
			m.SettingsAutocompleteScopeGlobal(),
		},
		[]domainterminal.AutocompleteHistoryScope{
			domainterminal.AutocompleteHistoryHost,
			domainterminal.AutocompleteHistoryGlobal,
		}
}

func labelForScope(labels []string, scopes []domainterminal.AutocompleteHistoryScope,
	scope domainterminal.AutocompleteHistoryScope) string {
	for index, candidate := range scopes {
		if candidate == scope {
			return labels[index]
		}
	}
	return labels[0]
}

func indexOf(labels []string, label string) int {
	for index, candidate := range labels {
		if candidate == label {
			return index
		}
	}
	return 0
}

func labelForFormat(labels []string, formats []domainterminal.LogFormat, format domainterminal.LogFormat) string {
	for index, candidate := range formats {
		if candidate == format {
			return labels[index]
		}
	}
	return labels[0]
}

func labelForAccess(labels []string, accesses []domainterminal.ClipboardAccess, access domainterminal.ClipboardAccess) string {
	for index, candidate := range accesses {
		if candidate == access {
			return labels[index]
		}
	}
	return labels[1]
}

func labelForDynamicTabTitle(labels []string, modes []domainterminal.DynamicTabTitleMode,
	mode domainterminal.DynamicTabTitleMode) string {
	for index, candidate := range modes {
		if candidate == mode {
			return labels[index]
		}
	}
	return labels[1]
}

func labelForMode(labels []string, modes []domainterminal.NotificationMode, mode domainterminal.NotificationMode) string {
	for index, candidate := range modes {
		if candidate == mode {
			return labels[index]
		}
	}
	return labels[2]
}
