// Package terminalsettings persists and validates the terminal behavior
// settings. The Settings window edits them through the Service; the
// composition root reads a snapshot whenever it opens a Session or a
// notification arrives.
package terminalsettings

import (
	"context"
	"sync"

	domainterminal "github.com/mslxl/natcatty/domain/terminal"
)

// Store loads and saves the terminal settings group. The app backs it with a
// JSON file beside the other versioned settings.
type Store interface {
	Load(context.Context) (domainterminal.Settings, error)
	Save(context.Context, domainterminal.Settings) error
}

// Option customizes a Service.
type Option func(*Service)

// WithChangeHook observes successful updates. The app uses it to redraw the
// Settings window and to apply policy changes to new Sessions.
func WithChangeHook(fn func(domainterminal.Settings)) Option {
	return func(s *Service) { s.onChange = fn }
}

// Service owns the loaded settings. It is safe from any goroutine.
type Service struct {
	store    Store
	onChange func(domainterminal.Settings)

	mu       sync.Mutex
	settings domainterminal.Settings
	loaded   bool
}

// NewService returns a Service backed by store. Call Load before reading.
func NewService(store Store, opts ...Option) *Service {
	service := &Service{store: store, settings: domainterminal.Defaults()}
	for _, opt := range opts {
		opt(service)
	}
	return service
}

// Load reads the persisted settings. A missing or malformed store is the
// store's concern; the Service still exposes the normalized result.
func (s *Service) Load(ctx context.Context) error {
	s.mu.Lock()
	store := s.store
	s.mu.Unlock()
	if store == nil {
		return nil
	}
	settings, err := store.Load(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.settings = domainterminal.Normalize(settings)
	s.loaded = true
	s.mu.Unlock()
	return nil
}

// Settings returns the current group.
func (s *Service) Settings() domainterminal.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

// Update applies change to a copy, normalizes it, saves it, and publishes it.
// A save failure leaves the previous value in place, so the UI never shows a
// setting the app is not using.
func (s *Service) Update(change func(*domainterminal.Settings)) error {
	if change == nil {
		return nil
	}
	s.mu.Lock()
	next := s.settings
	change(&next)
	next = domainterminal.Normalize(next)
	store := s.store
	hook := s.onChange
	s.mu.Unlock()

	if store != nil {
		if err := store.Save(context.Background(), next); err != nil {
			return err
		}
	}

	s.mu.Lock()
	s.settings = next
	s.loaded = true
	s.mu.Unlock()
	if hook != nil {
		hook(next)
	}
	return nil
}

// Replace stores a complete group and publishes it. The sync adapter overlays
// a downloaded document on the current one first, preserving the local log
// directory.
func (s *Service) Replace(settings domainterminal.Settings) error {
	next := domainterminal.Normalize(settings)
	s.mu.Lock()
	store := s.store
	hook := s.onChange
	s.mu.Unlock()

	if store != nil {
		if err := store.Save(context.Background(), next); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.settings = next
	s.loaded = true
	s.mu.Unlock()
	if hook != nil {
		hook(next)
	}
	return nil
}

// SetLoggingEnabled enables or disables automatic Session logging.
func (s *Service) SetLoggingEnabled(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.LoggingEnabled = enabled
	})
}

// SetLogDirectory sets the root log directory. An empty directory disables
// automatic logs without changing the enabled flag.
func (s *Service) SetLogDirectory(directory string) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.LogDirectory = directory
	})
}

// SetLogFormat sets the automatic log format.
func (s *Service) SetLogFormat(format domainterminal.LogFormat) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.LogFormat = format
	})
}

// SetLogTimestamps enables or disables line timestamps in text and HTML logs.
func (s *Service) SetLogTimestamps(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.LogTimestamps = enabled
	})
}

// SetOSC52 sets the OSC 52 clipboard policy.
func (s *Service) SetOSC52(access domainterminal.ClipboardAccess) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.OSC52 = access
	})
}

// SetOSCNotifications sets when program notifications reach the desktop.
func (s *Service) SetOSCNotifications(mode domainterminal.NotificationMode) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.OSCNotifications = mode
	})
}

// SetDynamicTabTitleMode selects which Tabs follow the shell-reported OSC 0/2
// title.
func (s *Service) SetDynamicTabTitleMode(mode domainterminal.DynamicTabTitleMode) error {
	if !mode.Valid() {
		return nil
	}
	return s.Update(func(settings *domainterminal.Settings) {
		settings.DynamicTabTitleMode = mode
	})
}

// EncodingFor returns the encoding a new Session in scope inherits. A Host
// that remembers its last choice wins over the default.
func (s *Service) EncodingFor(scope string) domainterminal.Encoding {
	s.mu.Lock()
	defer s.mu.Unlock()
	if encoding, ok := s.settings.Encodings[scope]; ok && encoding.Valid() {
		return encoding
	}
	return domainterminal.NormalizeEncoding(s.settings.Encoding)
}

// SetEncoding sets the default encoding for Sessions without a remembered
// scope.
func (s *Service) SetEncoding(encoding domainterminal.Encoding) error {
	if !encoding.Valid() {
		return nil
	}
	return s.Update(func(settings *domainterminal.Settings) {
		settings.Encoding = encoding
	})
}

// SetEncodingFor remembers the encoding a Session in scope is using. It is
// called when the user switches encoding in a live Session, so reopening the
// Host inherits the choice as the original did.
func (s *Service) SetEncodingFor(scope string, encoding domainterminal.Encoding) error {
	if scope == "" || !encoding.Valid() {
		return nil
	}
	return s.Update(func(settings *domainterminal.Settings) {
		if settings.Encodings == nil {
			settings.Encodings = make(map[string]domainterminal.Encoding)
		}
		settings.Encodings[scope] = encoding
		if scope == domainterminal.EncodingScopeLocal {
			settings.Encoding = encoding
		}
	})
}

// PasteConfirmation returns the multiline paste policy.
func (s *Service) PasteConfirmation() (bool, int) {
	settings := s.Settings()
	return settings.PasteProtection, domainterminal.NormalizePasteMinLines(settings.PasteMinLines)
}

// SetPasteProtection enables or disables multiline paste confirmation.
func (s *Service) SetPasteProtection(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.PasteProtection = enabled
	})
}

// SetPasteMinLines sets the line count at which a protected paste asks.
func (s *Service) SetPasteMinLines(lines int) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.PasteMinLines = domainterminal.NormalizePasteMinLines(lines)
	})
}

// SetCopyOnSelect writes a pointer selection to the clipboard when the drag
// ends.
func (s *Service) SetCopyOnSelect(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.CopyOnSelect = enabled
	})
}

// SetHistoryBudgetBytes sets how much finished command output each pane
// retains before evicting the oldest lines.
func (s *Service) SetHistoryBudgetBytes(bytes int64) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.HistoryBudgetBytes = domainterminal.NormalizeHistoryBudgetBytes(bytes)
	})
}

// SetHistoryCaptureHookEnabled installs or skips the session-scoped shell
// hook. It applies to Sessions opened after the change.
func (s *Service) SetHistoryCaptureHookEnabled(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.HistoryCaptureHookEnabled = enabled
	})
}

// SetLocalAutoCloseOnExit closes a local shell's Tab when the shell exits
// normally. Turning it off keeps the ended screen. A local Session whose
// transport fails keeps its Tab either way, as do remote Sessions.
func (s *Service) SetLocalAutoCloseOnExit(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.LocalAutoCloseOnExit = enabled
	})
}

// SetLegacyAlgorithms enables or disables the legacy algorithm offer for an
// Unsaved Host. A saved Host keeps its own per-Host setting.
func (s *Service) SetLegacyAlgorithms(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.LegacyAlgorithms = enabled
	})
}

// SetRawTerminalMode controls the inverse of the Lens terminal switch:
// true disables Lens blocks and shows the raw terminal screen.
func (s *Service) SetRawTerminalMode(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.RawTerminalMode = enabled
	})
}

// SetConnectionLogRetention sets how many connection logs are kept. Zero
// keeps every log.
func (s *Service) SetConnectionLogRetention(count, days int) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.ConnectionLogRetentionCount = domainterminal.NormalizeRetentionCount(count)
		settings.ConnectionLogRetentionDays = domainterminal.NormalizeRetentionDays(days)
	})
}

// SetDropAction sets what dropping files on a terminal does.
func (s *Service) SetDropAction(action domainterminal.DropAction) error {
	if !action.Valid() {
		return nil
	}
	return s.Update(func(settings *domainterminal.Settings) {
		settings.DropAction = action
	})
}

// SetAutocompleteEnabled enables or disables command suggestions.
func (s *Service) SetAutocompleteEnabled(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompleteEnabled = enabled
	})
}

// SetAutocompleteGhostText draws the first suggestion inline.
func (s *Service) SetAutocompleteGhostText(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompleteGhostText = enabled
	})
}

// SetAutocompletePopupMenu shows the suggestion list.
func (s *Service) SetAutocompletePopupMenu(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompletePopupMenu = enabled
	})
}

// SetAutocompleteDebounceMs sets the delay before suggestions recompute.
func (s *Service) SetAutocompleteDebounceMs(milliseconds int) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompleteDebounceMs = milliseconds
	})
}

// SetAutocompleteMinChars sets the prefix length at which suggestions appear.
func (s *Service) SetAutocompleteMinChars(characters int) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompleteMinChars = characters
	})
}

// SetAutocompleteMaxSuggestions caps the result list.
func (s *Service) SetAutocompleteMaxSuggestions(count int) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompleteMaxSuggestions = count
	})
}

// SetAutocompleteHistoryScope selects host-only or global history.
func (s *Service) SetAutocompleteHistoryScope(scope domainterminal.AutocompleteHistoryScope) error {
	if !scope.Valid() {
		return nil
	}
	return s.Update(func(settings *domainterminal.Settings) {
		settings.AutocompleteHistoryScope = scope
	})
}

// SetKeywordHighlightEnabled enables or disables output highlighting.
func (s *Service) SetKeywordHighlightEnabled(enabled bool) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.KeywordHighlightEnabled = enabled
	})
}

// SetKeywordHighlightRules replaces the rule list. An empty list restores the
// original catalog through Normalize.
func (s *Service) SetKeywordHighlightRules(rules []domainterminal.KeywordHighlightRule) error {
	return s.Update(func(settings *domainterminal.Settings) {
		settings.KeywordHighlightRules = rules
	})
}

// Reset restores every terminal behavior setting to its original default.
func (s *Service) Reset() error {
	return s.Update(func(settings *domainterminal.Settings) {
		*settings = domainterminal.Defaults()
	})
}
