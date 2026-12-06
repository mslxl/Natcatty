package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	domainterminal "github.com/mslxl/natcatty/domain/terminal"
)

// TerminalSettingsStore persists the terminal behavior group as a small
// versioned JSON file beside the desktop settings. Keeping it out of the
// Vault database means a corrupt settings file cannot affect connections.
type TerminalSettingsStore struct {
	path string
}

// OpenTerminalSettings returns a store at path.
func OpenTerminalSettings(path string) *TerminalSettingsStore {
	return &TerminalSettingsStore{path: path}
}

type terminalSettingsRecord struct {
	Version             int                                `json:"version"`
	LoggingEnabled      bool                               `json:"loggingEnabled"`
	LogDirectory        string                             `json:"logDirectory"`
	LogFormat           domainterminal.LogFormat           `json:"logFormat"`
	LogTimestamps       bool                               `json:"logTimestamps"`
	OSC52               domainterminal.ClipboardAccess     `json:"osc52"`
	OSCNotifications    domainterminal.NotificationMode    `json:"oscNotifications"`
	DynamicTabTitleMode domainterminal.DynamicTabTitleMode `json:"dynamicTabTitleMode"`
	Encoding            domainterminal.Encoding            `json:"encoding"`
	Encodings           map[string]domainterminal.Encoding `json:"encodings,omitempty"`
	PasteProtection     bool                               `json:"pasteProtection"`
	PasteMinLines       int                                `json:"pasteMinLines"`
	CopyOnSelect        bool                               `json:"copyOnSelect"`
	DropAction          domainterminal.DropAction          `json:"dropAction"`

	AutocompleteEnabled        bool                                    `json:"autocompleteEnabled"`
	AutocompleteGhostText      bool                                    `json:"autocompleteGhostText"`
	AutocompletePopupMenu      bool                                    `json:"autocompletePopupMenu"`
	AutocompleteDebounceMs     int                                     `json:"autocompleteDebounceMs"`
	AutocompleteMinChars       int                                     `json:"autocompleteMinChars"`
	AutocompleteMaxSuggestions int                                     `json:"autocompleteMaxSuggestions"`
	AutocompleteHistoryScope   domainterminal.AutocompleteHistoryScope `json:"autocompleteHistoryScope"`
	KeywordHighlightEnabled    bool                                    `json:"keywordHighlightEnabled"`
	KeywordHighlightRules      []domainterminal.KeywordHighlightRule   `json:"keywordHighlightRules,omitempty"`

	ConnectionLogRetentionCount int `json:"connectionLogRetentionCount"`
	ConnectionLogRetentionDays  int `json:"connectionLogRetentionDays"`

	HistoryCaptureHookEnabled bool `json:"historyCaptureHookEnabled"`
	LocalAutoCloseOnExit      bool `json:"localAutoCloseOnExit"`

	LegacyAlgorithms bool `json:"legacyAlgorithms"`
}

// terminalSettingsVersion is the current record version. Version 1 files
// lack the encoding, paste, and drop fields; version 2 files lack the
// autocomplete, keyword highlight, and statistics fields; version 3 files
// lack the connection log retention fields; version 4 files lack the dynamic
// tab title mode; version 5 files lack the history capture hook switch, whose
// default is on; version 7 removed the Host Atuin preference; version 8 adds
// the Unsaved Host legacy-algorithm opt-in, whose default is off; version 9
// adds the local close-on-exit switch, whose default is on; version 10 adds
// the copy-on-select switch, whose default is off. Older documents
// may still carry removed keys, which encoding/json ignores. Zero values for a
// missing group are replaced by the defaults on load. Older history retention
// fields are accepted and ignored.
const terminalSettingsVersion = 10

// Load returns the stored settings. A missing file is the original defaults,
// not an error.
func (s *TerminalSettingsStore) Load(context.Context) (domainterminal.Settings, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return domainterminal.Defaults(), nil
	}
	if err != nil {
		return domainterminal.Defaults(), err
	}
	var record terminalSettingsRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return domainterminal.Defaults(), err
	}
	settings := domainterminal.Defaults()
	settings.LoggingEnabled = record.LoggingEnabled
	settings.LogDirectory = record.LogDirectory
	settings.LogFormat = record.LogFormat
	settings.LogTimestamps = record.LogTimestamps
	settings.OSC52 = record.OSC52
	settings.OSCNotifications = record.OSCNotifications
	settings.Encoding = record.Encoding
	settings.Encodings = record.Encodings
	settings.PasteProtection = record.PasteProtection
	settings.PasteMinLines = record.PasteMinLines
	if record.Version >= 10 {
		settings.CopyOnSelect = record.CopyOnSelect
	}
	settings.DropAction = record.DropAction
	if record.Version >= 3 {
		// Version 2 files have no power-UX group. Leaving the defaults in
		// place keeps autocomplete and highlighting on for them.
		settings.AutocompleteEnabled = record.AutocompleteEnabled
		settings.AutocompleteGhostText = record.AutocompleteGhostText
		settings.AutocompletePopupMenu = record.AutocompletePopupMenu
		settings.AutocompleteDebounceMs = record.AutocompleteDebounceMs
		settings.AutocompleteMinChars = record.AutocompleteMinChars
		settings.AutocompleteMaxSuggestions = record.AutocompleteMaxSuggestions
		settings.AutocompleteHistoryScope = record.AutocompleteHistoryScope
		settings.KeywordHighlightEnabled = record.KeywordHighlightEnabled
		settings.KeywordHighlightRules = record.KeywordHighlightRules
	}
	if record.Version >= 4 {
		settings.ConnectionLogRetentionCount = record.ConnectionLogRetentionCount
		settings.ConnectionLogRetentionDays = record.ConnectionLogRetentionDays
		// Older files also carried history retention fields. encoding/json
		// ignores them, so those values are accepted and dropped.
	}
	if record.Version >= 5 {
		settings.DynamicTabTitleMode = record.DynamicTabTitleMode
	}
	if record.Version >= 6 {
		settings.HistoryCaptureHookEnabled = record.HistoryCaptureHookEnabled
	}
	if record.Version >= 8 {
		settings.LegacyAlgorithms = record.LegacyAlgorithms
	}
	if record.Version >= 9 {
		settings.LocalAutoCloseOnExit = record.LocalAutoCloseOnExit
	}
	return domainterminal.Normalize(settings), nil
}

// Save writes the settings atomically so an interrupted write cannot leave a
// truncated file behind.
func (s *TerminalSettingsStore) Save(_ context.Context, settings domainterminal.Settings) error {
	record := terminalSettingsRecord{
		Version:             terminalSettingsVersion,
		LoggingEnabled:      settings.LoggingEnabled,
		LogDirectory:        settings.LogDirectory,
		LogFormat:           settings.LogFormat,
		LogTimestamps:       settings.LogTimestamps,
		OSC52:               settings.OSC52,
		OSCNotifications:    settings.OSCNotifications,
		DynamicTabTitleMode: settings.DynamicTabTitleMode,
		Encoding:            settings.Encoding,
		Encodings:           settings.Encodings,
		PasteProtection:     settings.PasteProtection,
		PasteMinLines:       settings.PasteMinLines,
		CopyOnSelect:        settings.CopyOnSelect,
		DropAction:          settings.DropAction,

		AutocompleteEnabled:        settings.AutocompleteEnabled,
		AutocompleteGhostText:      settings.AutocompleteGhostText,
		AutocompletePopupMenu:      settings.AutocompletePopupMenu,
		AutocompleteDebounceMs:     settings.AutocompleteDebounceMs,
		AutocompleteMinChars:       settings.AutocompleteMinChars,
		AutocompleteMaxSuggestions: settings.AutocompleteMaxSuggestions,
		AutocompleteHistoryScope:   settings.AutocompleteHistoryScope,
		KeywordHighlightEnabled:    settings.KeywordHighlightEnabled,
		KeywordHighlightRules:      settings.KeywordHighlightRules,

		ConnectionLogRetentionCount: settings.ConnectionLogRetentionCount,
		ConnectionLogRetentionDays:  settings.ConnectionLogRetentionDays,

		HistoryCaptureHookEnabled: settings.HistoryCaptureHookEnabled,
		LocalAutoCloseOnExit:      settings.LocalAutoCloseOnExit,

		LegacyAlgorithms: settings.LegacyAlgorithms,
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(s.path), ".terminal-settings-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, s.path)
}
