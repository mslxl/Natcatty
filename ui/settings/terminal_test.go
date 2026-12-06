package settings

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	domainterminal "github.com/mslxl/natcatty/domain/terminal"
	"github.com/mslxl/natcatty/ui/locales"
)

type fakeTerminal struct {
	settings domainterminal.Settings
	err      error
	saves    int
}

func newFakeTerminal() *fakeTerminal {
	return &fakeTerminal{settings: domainterminal.Defaults()}
}

func (t *fakeTerminal) Settings() domainterminal.Settings { return t.settings }

func (t *fakeTerminal) update(change func(*domainterminal.Settings)) error {
	if t.err != nil {
		return t.err
	}
	change(&t.settings)
	t.saves++
	return nil
}

func (t *fakeTerminal) SetLoggingEnabled(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.LoggingEnabled = enabled })
}

func (t *fakeTerminal) SetLogDirectory(directory string) error {
	return t.update(func(settings *domainterminal.Settings) { settings.LogDirectory = directory })
}

func (t *fakeTerminal) SetLogFormat(format domainterminal.LogFormat) error {
	return t.update(func(settings *domainterminal.Settings) { settings.LogFormat = format })
}

func (t *fakeTerminal) SetLogTimestamps(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.LogTimestamps = enabled })
}

func (t *fakeTerminal) SetOSC52(access domainterminal.ClipboardAccess) error {
	return t.update(func(settings *domainterminal.Settings) { settings.OSC52 = access })
}

func (t *fakeTerminal) SetOSCNotifications(mode domainterminal.NotificationMode) error {
	return t.update(func(settings *domainterminal.Settings) { settings.OSCNotifications = mode })
}

func (t *fakeTerminal) SetDynamicTabTitleMode(mode domainterminal.DynamicTabTitleMode) error {
	return t.update(func(settings *domainterminal.Settings) { settings.DynamicTabTitleMode = mode })
}

func (t *fakeTerminal) SetEncoding(encoding domainterminal.Encoding) error {
	return t.update(func(settings *domainterminal.Settings) { settings.Encoding = encoding })
}

func (t *fakeTerminal) SetPasteProtection(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.PasteProtection = enabled })
}

func (t *fakeTerminal) SetPasteMinLines(lines int) error {
	return t.update(func(settings *domainterminal.Settings) { settings.PasteMinLines = lines })
}

func (t *fakeTerminal) SetCopyOnSelect(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.CopyOnSelect = enabled })
}

func (t *fakeTerminal) SetDropAction(action domainterminal.DropAction) error {
	return t.update(func(settings *domainterminal.Settings) { settings.DropAction = action })
}

func (t *fakeTerminal) SetAutocompleteEnabled(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompleteEnabled = enabled })
}

func (t *fakeTerminal) SetAutocompleteGhostText(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompleteGhostText = enabled })
}

func (t *fakeTerminal) SetAutocompletePopupMenu(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompletePopupMenu = enabled })
}

func (t *fakeTerminal) SetAutocompleteDebounceMs(milliseconds int) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompleteDebounceMs = milliseconds })
}

func (t *fakeTerminal) SetAutocompleteMinChars(characters int) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompleteMinChars = characters })
}

func (t *fakeTerminal) SetAutocompleteMaxSuggestions(count int) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompleteMaxSuggestions = count })
}

func (t *fakeTerminal) SetAutocompleteHistoryScope(scope domainterminal.AutocompleteHistoryScope) error {
	return t.update(func(settings *domainterminal.Settings) { settings.AutocompleteHistoryScope = scope })
}

func (t *fakeTerminal) SetKeywordHighlightEnabled(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.KeywordHighlightEnabled = enabled })
}

func (t *fakeTerminal) SetKeywordHighlightRules(rules []domainterminal.KeywordHighlightRule) error {
	return t.update(func(settings *domainterminal.Settings) { settings.KeywordHighlightRules = rules })
}

func (t *fakeTerminal) SetConnectionLogRetention(count, days int) error {
	return t.update(func(settings *domainterminal.Settings) {
		settings.ConnectionLogRetentionCount = count
		settings.ConnectionLogRetentionDays = days
	})
}

func (t *fakeTerminal) SetLegacyAlgorithms(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.LegacyAlgorithms = enabled })
}

func (t *fakeTerminal) SetHistoryCaptureHookEnabled(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.HistoryCaptureHookEnabled = enabled })
}

func (t *fakeTerminal) SetLocalAutoCloseOnExit(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.LocalAutoCloseOnExit = enabled })
}

func (t *fakeTerminal) SetRawTerminalMode(enabled bool) error {
	return t.update(func(settings *domainterminal.Settings) { settings.RawTerminalMode = enabled })
}

func TestTerminalStateSavesEachSettingAndReportsFailure(t *testing.T) {
	fake := newFakeTerminal()
	state := NewTerminalState(fake)
	redraws := 0
	state.redraw = func() { redraws++ }

	if !state.SetLoggingEnabled(true) || !fake.settings.LoggingEnabled {
		t.Fatal("logging was not enabled")
	}
	if !state.SetLogDirectory(`C:\logs`) || fake.settings.LogDirectory != `C:\logs` {
		t.Fatal("the directory was not stored")
	}
	if !state.SetLogFormat(domainterminal.LogFormatHTML) ||
		fake.settings.LogFormat != domainterminal.LogFormatHTML {
		t.Fatal("the format was not stored")
	}
	if !state.SetLogTimestamps(true) || !fake.settings.LogTimestamps {
		t.Fatal("timestamps were not stored")
	}
	if !state.SetOSC52(domainterminal.ClipboardPrompt) ||
		fake.settings.OSC52 != domainterminal.ClipboardPrompt {
		t.Fatal("the OSC 52 policy was not stored")
	}
	if !state.SetOSCNotifications(domainterminal.NotificationUnfocused) ||
		fake.settings.OSCNotifications != domainterminal.NotificationUnfocused {
		t.Fatal("the notification mode was not stored")
	}
	if !state.SetEncoding(domainterminal.EncodingGB18030) ||
		fake.settings.Encoding != domainterminal.EncodingGB18030 {
		t.Fatal("the terminal encoding was not stored")
	}
	if !state.SetPasteProtection(true) || !fake.settings.PasteProtection {
		t.Fatal("paste protection was not stored")
	}
	if !state.SetPasteMinLines(4) || fake.settings.PasteMinLines != 4 {
		t.Fatal("the paste threshold was not stored")
	}
	if !state.SetCopyOnSelect(true) || !fake.settings.CopyOnSelect {
		t.Fatal("copy on select was not stored")
	}
	if !state.SetDropAction(domainterminal.DropUpload) ||
		fake.settings.DropAction != domainterminal.DropUpload {
		t.Fatal("the drop action was not stored")
	}
	if !state.SetAutocompleteEnabled(false) || fake.settings.AutocompleteEnabled {
		t.Fatal("autocomplete was not disabled")
	}
	if !state.SetAutocompleteGhostText(true) || !fake.settings.AutocompleteGhostText {
		t.Fatal("ghost text was not enabled")
	}
	if !state.SetAutocompletePopupMenu(false) || fake.settings.AutocompletePopupMenu {
		t.Fatal("the popup menu was not disabled")
	}
	if !state.SetAutocompleteDebounceMs(250) || fake.settings.AutocompleteDebounceMs != 250 {
		t.Fatal("the debounce delay was not stored")
	}
	if !state.SetAutocompleteMinChars(3) || fake.settings.AutocompleteMinChars != 3 {
		t.Fatal("the minimum prefix was not stored")
	}
	if !state.SetAutocompleteMaxSuggestions(12) ||
		fake.settings.AutocompleteMaxSuggestions != 12 {
		t.Fatal("the suggestion cap was not stored")
	}
	if !state.SetAutocompleteHistoryScope(domainterminal.AutocompleteHistoryGlobal) ||
		fake.settings.AutocompleteHistoryScope != domainterminal.AutocompleteHistoryGlobal {
		t.Fatal("the history scope was not stored")
	}
	if !state.SetKeywordHighlightEnabled(false) || fake.settings.KeywordHighlightEnabled {
		t.Fatal("keyword highlighting was not disabled")
	}
	if !state.SetKeywordHighlightRuleEnabled("warning", false) ||
		fake.settings.KeywordHighlightRules[1].Enabled {
		t.Fatal("the warning rule was not disabled")
	}
	if !state.SetConnectionLogRetention(25, 7) ||
		fake.settings.ConnectionLogRetentionCount != 25 ||
		fake.settings.ConnectionLogRetentionDays != 7 {
		t.Fatal("connection log retention was not stored")
	}
	if !state.SetHistoryCaptureHookEnabled(false) || fake.settings.HistoryCaptureHookEnabled {
		t.Fatal("the capture hook was not disabled")
	}
	if state.Problem() || redraws != 22 {
		t.Fatalf("problem = %v, redraws = %d", state.Problem(), redraws)
	}

	fake.err = errors.New("disk full")
	if state.SetOSC52(domainterminal.ClipboardOff) {
		t.Fatal("a failed save reported success")
	}
	if !state.Problem() {
		t.Fatal("a failed save did not report a problem")
	}
	if fake.settings.OSC52 != domainterminal.ClipboardPrompt {
		t.Fatalf("failed save changed the value to %q", fake.settings.OSC52)
	}
}

func TestTerminalSettingsFitAtDefaultAndMinimumSizes(t *testing.T) {
	for _, size := range [][2]int{{1100, 720}, {720, 480}} {
		fake := newFakeTerminal()
		fake.settings.LogDirectory = `C:\Users\example\logs`
		state := NewTerminalState(fake)
		tester := ui.NewTester(viewAt(AreaTerminal, Config{
			Lock: NewAppLockState(&fakeAppLock{}), Terminal: state}), size[0], size[1])
		tester.SetLocale("en")
		tester.Frame()

		m := locales.In("en")
		wanted := []string{
			m.SettingsTerminalTitle(),
			m.SettingsTerminalLoggingTitle(),
			m.SettingsLogEnabled(),
			m.SettingsLogDirectory(),
			m.SettingsLogFormat(),
			m.SessionLogFormatText(),
			m.SettingsLogTimestamps(),
			m.SettingsOSC52Title(),
			m.SettingsOSC52WriteOnly(),
			m.SettingsOSCNotificationsTitle(),
			m.SettingsOSCNotificationsAlways(),
			m.SettingsTerminalEncoding(),
			m.SettingsPasteProtection(),
			m.SettingsPasteMinLines(),
			m.SettingsDropAction(),
		}
		const epsilon = 0.5
		for _, text := range wanted {
			rect, ok := tester.Find(text)
			if !ok {
				t.Fatalf("%dx%d does not show %q: %v", size[0], size[1], text, tester.Texts())
			}
			if rect.X < -epsilon || rect.X+rect.W > float32(size[0])+epsilon {
				t.Fatalf("%dx%d clips %q horizontally: %+v", size[0], size[1], text, rect)
			}
		}

		first, _ := tester.Find(m.SettingsTerminalTitle())
		second, _ := tester.Find(m.SettingsOSC52Title())
		third, _ := tester.Find(m.SettingsOSCNotificationsTitle())
		if !(first.Y < second.Y && second.Y < third.Y) {
			t.Fatalf("%dx%d section order = %+v %+v %+v",
				size[0], size[1], first, second, third)
		}
	}
}

func TestTerminalOptionLabelsMatchThePolicyValues(t *testing.T) {
	m := locales.In("en")
	for index, access := range []domainterminal.ClipboardAccess{
		domainterminal.ClipboardOff,
		domainterminal.ClipboardWriteOnly,
		domainterminal.ClipboardReadWrite,
		domainterminal.ClipboardPrompt,
	} {
		labels, accesses := osc52Options(m)
		if accesses[index] != access || labels[index] == "" {
			t.Fatalf("OSC 52 option %d = %q/%q", index, labels[index], accesses[index])
		}
		if got := labelForAccess(labels, accesses, access); got != labels[index] {
			t.Fatalf("labelForAccess(%q) = %q, want %q", access, got, labels[index])
		}
	}

	for index, mode := range []domainterminal.NotificationMode{
		domainterminal.NotificationOff,
		domainterminal.NotificationUnfocused,
		domainterminal.NotificationAlways,
	} {
		labels, modes := notificationOptions(m)
		if modes[index] != mode || labels[index] == "" {
			t.Fatalf("notification option %d = %q/%q", index, labels[index], modes[index])
		}
		if got := labelForMode(labels, modes, mode); got != labels[index] {
			t.Fatalf("labelForMode(%q) = %q, want %q", mode, got, labels[index])
		}
	}

	labels, formats := logFormatOptions(m)
	for index, format := range []domainterminal.LogFormat{
		domainterminal.LogFormatText,
		domainterminal.LogFormatRaw,
		domainterminal.LogFormatHTML,
	} {
		if formats[index] != format {
			t.Fatalf("log format option %d = %q, want %q", index, formats[index], format)
		}
		if got := labelForFormat(labels, formats, format); got != labels[index] {
			t.Fatalf("labelForFormat(%q) = %q, want %q", format, got, labels[index])
		}
	}
}

// TestTerminalStateEditsRulePatternsPerLine keeps RE2 repetition counts such
// as {1,7} intact: the editor separates patterns with newlines, not commas.
func TestTerminalStateEditsRulePatternsPerLine(t *testing.T) {
	fake := newFakeTerminal()
	fake.settings.KeywordHighlightRules = []domainterminal.KeywordHighlightRule{
		{ID: "ip", Color: "#EC4899", Enabled: true,
			Patterns: []string{`\b(?:[0-9A-Fa-f]{1,4}:){1,7}:`, `\b10\.0\.0\.1\b`}},
	}
	state := NewTerminalState(fake)
	patterns := state.RulePatterns("ip")
	if *patterns != "\\b(?:[0-9A-Fa-f]{1,4}:){1,7}:\n\\b10\\.0\\.0\\.1\\b" {
		t.Fatalf("draft = %q", *patterns)
	}
	if !state.SetRulePatterns("ip", "\\b{2,4}\\b\n\n  \\bwarn\\b  ") {
		t.Fatal("the patterns were not saved")
	}
	rules := fake.settings.KeywordHighlightRules
	if len(rules) != 1 {
		t.Fatalf("rules = %+v", rules)
	}
	want := []string{`\b{2,4}\b`, `\bwarn\b`}
	if len(rules[0].Patterns) != len(want) {
		t.Fatalf("patterns = %q", rules[0].Patterns)
	}
	for index := range want {
		if rules[0].Patterns[index] != want[index] {
			t.Fatalf("pattern %d = %q, want %q", index, rules[0].Patterns[index], want[index])
		}
	}
	// A blank draft removes the rule instead of leaving an empty pattern.
	if !state.SetRulePatterns("ip", "  \n ") {
		t.Fatal("blank patterns reported failure")
	}
	if len(fake.settings.KeywordHighlightRules) != 0 {
		t.Fatalf("blank patterns kept the rule: %+v", fake.settings.KeywordHighlightRules)
	}
}

func TestTerminalSettingsShowThePowerUxControls(t *testing.T) {
	for _, size := range [][2]int{{1100, 720}, {720, 480}} {
		fake := newFakeTerminal()
		fake.settings.LogDirectory = `C:\logs`
		state := NewTerminalState(fake)
		tester := ui.NewTester(viewAt(AreaTerminal, Config{
			Lock: NewAppLockState(&fakeAppLock{}), Terminal: state}), size[0], size[1])
		tester.SetLocale("en")
		tester.Frame()
		m := locales.In("en")
		for _, text := range []string{
			m.SettingsAutocompleteTitle(),
			m.SettingsAutocompleteEnabled(),
			m.SettingsAutocompletePopupMenu(),
			m.SettingsAutocompleteGhostText(),
			m.SettingsAutocompleteMinChars(),
			m.SettingsAutocompleteMaxSuggestions(),
			m.SettingsAutocompleteDebounce(),
			m.SettingsAutocompleteHistoryScope(),
			m.SettingsAutocompleteScopeHost(),
			m.SettingsKeywordHighlightTitle(),
			m.SettingsKeywordHighlightEnabled(),
			m.SettingsKeywordHighlightPatterns(),
			m.SettingsRawTerminalModeTitle(),
			m.SettingsRawTerminalModeEnabled(),
			"Error",
		} {
			if !tester.HasText(text) {
				t.Fatalf("%dx%d does not show %q: %v", size[0], size[1], text, tester.Texts())
			}
		}
	}
}

func TestTerminalSettingsToggleLensTerminalMode(t *testing.T) {
	fake := newFakeTerminal()
	state := NewTerminalState(fake)
	tester := ui.NewTester(viewAt(AreaTerminal, Config{
		Lock: NewAppLockState(&fakeAppLock{}), Terminal: state,
	}), 1100, 900)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	if fake.settings.RawTerminalMode {
		t.Fatal("Lens terminal mode is not on by default")
	}
	if err := tester.Click(m.SettingsRawTerminalModeEnabled()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !fake.settings.RawTerminalMode {
		t.Fatal("turning off Lens terminal mode did not enable raw terminal mode")
	}
}

// The capture hook decides what Command History can record, so its switch
// lives in the Logs area rather than on the Terminal page. Clicking the real
// checkbox there must reach the terminal settings service.
func TestTerminalSettingsToggleTheCaptureHook(t *testing.T) {
	fake := newFakeTerminal()
	state := NewTerminalState(fake)
	tester := ui.NewTester(viewAt(AreaLogs, Config{
		Lock:        NewAppLockState(&fakeAppLock{}),
		Preferences: NewPreferencesState(newFakePreferences()),
		Terminal:    state,
	}), 1100, 900)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	if !tester.HasText(m.SettingsHistoryCaptureHookTitle()) {
		t.Fatalf("the capture hook setting is not rendered in Logs: %v", tester.Texts())
	}
	if !fake.settings.HistoryCaptureHookEnabled {
		t.Fatal("the capture hook is not on by default")
	}
	if err := tester.Click(m.SettingsHistoryCaptureHookEnabled()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if fake.settings.HistoryCaptureHookEnabled {
		t.Fatal("the capture hook checkbox did not reach the service")
	}

	terminalTester := ui.NewTester(viewAt(AreaTerminal, Config{
		Lock: NewAppLockState(&fakeAppLock{}), Terminal: state,
	}), 1100, 2600)
	terminalTester.SetLocale("en")
	terminalTester.Frame()
	if terminalTester.HasText(m.SettingsHistoryCaptureHookTitle()) {
		t.Fatal("the capture hook setting is still on the Terminal page")
	}
}

func TestTerminalSettingsInteractionUpdatesTheService(t *testing.T) {
	fake := newFakeTerminal()
	fake.settings.LogDirectory = `C:\logs`
	state := NewTerminalState(fake)
	tester := ui.NewTester(viewAt(AreaTerminal, Config{Lock: NewAppLockState(&fakeAppLock{}), Terminal: state}), 1100, 720)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")

	if err := tester.Click(m.SettingsLogEnabled()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !fake.settings.LoggingEnabled {
		t.Fatal("the logging checkbox did not reach the service")
	}

	if err := tester.Click(m.SettingsLogTimestamps()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !fake.settings.LogTimestamps {
		t.Fatal("the timestamps checkbox did not reach the service")
	}

	if err := tester.Click(m.SettingsOSC52WriteOnly()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(m.SettingsOSC52Off()) || !tester.HasText(m.SettingsOSC52ReadWrite()) ||
		!tester.HasText(m.SettingsOSC52Prompt()) {
		t.Fatalf("the OSC 52 menu did not open: %v", tester.Texts())
	}
	if err := tester.Click(m.SettingsOSC52Prompt()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if fake.settings.OSC52 != domainterminal.ClipboardPrompt {
		t.Fatalf("OSC 52 policy = %q, want prompt", fake.settings.OSC52)
	}
}

// TestTerminalSettingsShowTheResolvedLocalShell proves the editor resolves
// the configured path without executing it, and that a missing path is called
// out instead of silently looking configured.
func TestTerminalSettingsShowTheResolvedLocalShell(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	preferences := newFakePreferences()
	preferences.settings.Appearance.LocalShell = domainpreferences.LocalShell{
		Path: executable,
		Args: "-l",
	}
	tester := ui.NewTester(viewAt(AreaTerminal, Config{
		Lock:        NewAppLockState(&fakeAppLock{}),
		Preferences: NewPreferencesState(preferences),
		Terminal:    NewTerminalState(newFakeTerminal()),
	}), 1100, 900)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	if !tester.HasText(m.SettingsLocalShellTitle()) {
		t.Fatalf("the local-shell setting is not rendered: %v", tester.Texts())
	}
	if !tester.HasText(domainpreferences.FormatArgs([]string{executable, "-l"})) {
		t.Fatalf("the resolved shell is not shown: %v", tester.Texts())
	}

	missing := filepath.Join(t.TempDir(), "no-such-shell")
	preferences.settings.Appearance.LocalShell = domainpreferences.LocalShell{Path: missing}
	tester.Frame()
	if !tester.HasText(m.SettingsLocalShellMissing(missing)) {
		t.Fatalf("the missing shell is not reported: %v", tester.Texts())
	}
}

// TestLocalShellArgumentsKeepAPartialDraft proves the arguments field stores
// the raw string. Saving on every keystroke must not normalize a trailing
// space or an unclosed quote away while the user is still typing.
func TestLocalShellArgumentsKeepAPartialDraft(t *testing.T) {
	preferences := newFakePreferences()
	state := NewPreferencesState(preferences)
	draft := state.Field(domainpreferences.FieldLocalShellArgs)
	for _, typed := range []string{"-l ", `-l --flag "a `, `-l --flag "a b"`} {
		*draft = typed
		if !state.Update(func(s *domainpreferences.Settings) {
			s.Appearance.LocalShell = domainpreferences.LocalShell{
				Path: "/bin/zsh",
				Args: *draft,
			}
		}) {
			t.Fatal("the update failed")
		}
		if got := state.FieldValue(domainpreferences.FieldLocalShellArgs); got != typed {
			t.Fatalf("arguments draft = %q after saving %q", got, typed)
		}
	}
	if got := preferences.settings.Appearance.LocalShell.Args; got != `-l --flag "a b"` {
		t.Fatalf("saved arguments = %q", got)
	}
}

// TestTerminalSettingsToggleShiftEnter proves the Terminal area edits the
// Shift+Enter preference: it is on by default (ESC CR) and clicking the row
// stores the plain-carriage-return choice.
func TestTerminalSettingsToggleShiftEnter(t *testing.T) {
	fakeTerminalSettings := newFakeTerminal()
	preferences := newFakePreferences()
	tester := ui.NewTester(viewAt(AreaTerminal, Config{
		Lock:        NewAppLockState(&fakeAppLock{}),
		Preferences: NewPreferencesState(preferences),
		Terminal:    NewTerminalState(fakeTerminalSettings),
	}), 1100, 900)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	if !tester.HasText(m.SettingsTerminalShiftEnter()) {
		t.Fatalf("the Shift+Enter setting is not rendered: %v", tester.Texts())
	}
	if preferences.settings.Appearance.TerminalShiftEnterPlain {
		t.Fatal("Shift+Enter is not ESC CR by default")
	}
	if err := tester.Click(m.SettingsTerminalShiftEnter()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !preferences.settings.Appearance.TerminalShiftEnterPlain {
		t.Fatal("the Shift+Enter checkbox did not reach the preferences service")
	}
	if err := tester.Click(m.SettingsTerminalShiftEnter()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if preferences.settings.Appearance.TerminalShiftEnterPlain {
		t.Fatal("clicking again did not restore the ESC CR default")
	}
}

// TestTerminalSettingsToggleCopyOnSelect proves the Terminal area edits the
// copy-on-select setting: it is off by default, and clicking its switch stores
// the choice through the terminal settings service.
func TestTerminalSettingsToggleCopyOnSelect(t *testing.T) {
	fake := newFakeTerminal()
	tester := ui.NewTester(viewAt(AreaTerminal, Config{
		Lock:     NewAppLockState(&fakeAppLock{}),
		Terminal: NewTerminalState(fake),
	}), 1100, 2600)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	if !tester.HasText(m.SettingsCopyOnSelect()) {
		t.Fatalf("the copy-on-select setting is not rendered: %v", tester.Texts())
	}
	if fake.settings.CopyOnSelect {
		t.Fatal("copy on select is not off by default")
	}
	if err := tester.Click(m.SettingsCopyOnSelect()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !fake.settings.CopyOnSelect {
		t.Fatal("the copy-on-select checkbox did not reach the terminal settings service")
	}
}

// TestTerminalSettingsToggleLocalCloseOnExit proves the Terminal area edits
// the local exit policy. Local close-on-exit is on by default; unchecking it
// stores the keep-the-exit-screen choice.
func TestTerminalSettingsToggleLocalCloseOnExit(t *testing.T) {
	fakeTerminalSettings := newFakeTerminal()
	tester := ui.NewTester(viewAt(AreaTerminal, Config{
		Lock:     NewAppLockState(&fakeAppLock{}),
		Terminal: NewTerminalState(fakeTerminalSettings),
	}), 1100, 900)
	tester.SetLocale("en")
	tester.Frame()
	m := locales.In("en")
	if !tester.HasText(m.SettingsLocalExitTitle()) {
		t.Fatalf("the local exit setting is not rendered: %v", tester.Texts())
	}
	if !fakeTerminalSettings.settings.LocalAutoCloseOnExit {
		t.Fatal("local close-on-exit is not on by default")
	}
	if err := tester.Click(m.SettingsLocalExitCloseOnExit()); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if fakeTerminalSettings.settings.LocalAutoCloseOnExit {
		t.Fatal("the local exit checkbox did not reach the terminal settings service")
	}
}
