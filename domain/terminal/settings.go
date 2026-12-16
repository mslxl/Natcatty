// Package terminal holds the terminal-behavior settings shared by Session
// logging, OSC 52 clipboard access, and OSC notification delivery. It has no
// transport or UI knowledge; application/session and ui/settings translate
// these values into their own vocabulary.
package terminal

import modelterminal "github.com/mslxl/natcatty/domain/model/terminal"

// LogFormat is the file form a Session log takes.
type LogFormat string

const (
	// LogFormatText is a readable text rendering of the terminal screen.
	LogFormatText LogFormat = "txt"
	// LogFormatRaw is the transport's output bytes, unfiltered.
	LogFormatRaw LogFormat = "raw"
	// LogFormatHTML is a readable HTML rendering with SGR styles preserved.
	LogFormatHTML LogFormat = "html"
)

// ClipboardAccess is the OSC 52 policy. It matches the original's four modes:
// programs may never touch the clipboard, may write it, may read and write it,
// or must ask the user before a read.
type ClipboardAccess string

const (
	// ClipboardOff refuses OSC 52 reads and writes.
	ClipboardOff ClipboardAccess = "off"
	// ClipboardWriteOnly lets programs write the clipboard but refuses reads.
	// It is the original default.
	ClipboardWriteOnly ClipboardAccess = "write-only"
	// ClipboardReadWrite lets programs read and write the clipboard.
	ClipboardReadWrite ClipboardAccess = "read-write"
	// ClipboardPrompt lets programs write, and asks the user before a read.
	ClipboardPrompt ClipboardAccess = "prompt"
)

// DropAction is what dropping files on a terminal does.
type DropAction string

const (
	// DropInsert inserts the shell-quoted file paths into the Session's input.
	// It is the default and needs no upload transport.
	DropInsert DropAction = "insert"
	// DropUpload sends the files through the upload seam. Without a seam the
	// drop is refused visibly rather than silently doing nothing.
	DropUpload DropAction = "upload"
)

// Valid reports whether the drop action is one the application knows.
func (action DropAction) Valid() bool {
	return action == DropInsert || action == DropUpload
}

// NotificationMode is when an OSC 9/777/99 notification reaches the desktop.
type NotificationMode string

const (
	// NotificationOff drops program notifications.
	NotificationOff NotificationMode = "off"
	// NotificationUnfocused notifies only while the window or Session is not
	// focused. It is the original's middle setting.
	NotificationUnfocused NotificationMode = "unfocused"
	// NotificationAlways notifies whether or not the window is focused. It is
	// the original default.
	NotificationAlways NotificationMode = "always"
)

// DynamicTabTitleMode is the terminal model's mode, re-exported because it is
// part of the persisted terminal settings group.
type DynamicTabTitleMode = modelterminal.DynamicTabTitleMode

const (
	// DynamicTabTitleOff always shows the connection label.
	DynamicTabTitleOff = modelterminal.DynamicTabTitleOff
	// DynamicTabTitleAgents follows dynamic titles for agent Sessions only.
	DynamicTabTitleAgents = modelterminal.DynamicTabTitleAgents
	// DynamicTabTitleAll follows the dynamic title for every Session. It is
	// the default.
	DynamicTabTitleAll = modelterminal.DynamicTabTitleAll
)

// NormalizeDynamicTabTitleMode falls back to the default for an unknown mode.
func NormalizeDynamicTabTitleMode(mode DynamicTabTitleMode) DynamicTabTitleMode {
	return modelterminal.NormalizeDynamicTabTitleMode(mode)
}

// DefaultLogFormat is the original default log format.
const DefaultLogFormat = LogFormatText

// AutocompleteHistoryScope selects the command history autocomplete searches.
type AutocompleteHistoryScope string

const (
	// AutocompleteHistoryHost searches only the current Host's recorded
	// commands. It is the original default.
	AutocompleteHistoryHost AutocompleteHistoryScope = "host"
	// AutocompleteHistoryGlobal searches commands recorded across every Host.
	AutocompleteHistoryGlobal AutocompleteHistoryScope = "global"
)

// Valid reports whether the history scope is one the application knows.
func (scope AutocompleteHistoryScope) Valid() bool {
	return scope == AutocompleteHistoryHost || scope == AutocompleteHistoryGlobal
}

// Autocomplete bounds. The defaults are the original values; the upper bounds
// keep a malformed settings file from making the popup huge or slow.
const (
	DefaultAutocompleteMinChars       = 1
	DefaultAutocompleteMaxSuggestions = 50
	DefaultAutocompleteDebounceMs     = 100
	MinAutocompleteMinChars           = 1
	MaxAutocompleteMinChars           = 100
	MaxAutocompleteMaxSuggestions     = 200
)

// NormalizeAutocompleteMinChars clamps the minimum prefix length.
func NormalizeAutocompleteMinChars(value int) int {
	if value < MinAutocompleteMinChars {
		return DefaultAutocompleteMinChars
	}
	if value > MaxAutocompleteMinChars {
		return MaxAutocompleteMinChars
	}
	return value
}

// NormalizeAutocompleteMaxSuggestions clamps the result count.
func NormalizeAutocompleteMaxSuggestions(value int) int {
	if value <= 0 {
		return DefaultAutocompleteMaxSuggestions
	}
	if value > MaxAutocompleteMaxSuggestions {
		return MaxAutocompleteMaxSuggestions
	}
	return value
}

// NormalizeAutocompleteDebounce clamps the suggestion delay in milliseconds.
func NormalizeAutocompleteDebounce(value int) int {
	if value < 0 {
		return DefaultAutocompleteDebounceMs
	}
	if value > 5000 {
		return 5000
	}
	return value
}

// Connection Log retention. A count of zero keeps every record; an age of
// zero keeps records of every age. The upper bounds keep a malformed settings
// file from turning pruning into an unbounded scan. Command History has no
// count/day retention.
const (
	DefaultConnectionLogRetentionCount = 500
	MaxRetentionCount                  = 100000
	MaxRetentionDays                   = 3650
)

// NormalizeRetentionCount clamps a record count. Zero is meaningful: it keeps
// every record.
func NormalizeRetentionCount(value int) int {
	if value < 0 {
		return 0
	}
	if value > MaxRetentionCount {
		return MaxRetentionCount
	}
	return value
}

// NormalizeRetentionDays clamps an age in days. Zero is meaningful: it keeps
// records of every age.
func NormalizeRetentionDays(value int) int {
	if value < 0 {
		return 0
	}
	if value > MaxRetentionDays {
		return MaxRetentionDays
	}
	return value
}

// Settings is the persisted terminal behavior group.
type Settings struct {
	// LoggingEnabled starts a log automatically for each new Session when
	// LogDirectory is set. It is off by default, as in the original.
	LoggingEnabled bool
	// LogDirectory is the root log directory. Empty disables automatic logs,
	// as the original skips logging without a directory.
	LogDirectory string
	// LogFormat is the automatic log format.
	LogFormat LogFormat
	// LogTimestamps prefixes non-empty text and HTML lines with a local
	// timestamp.
	LogTimestamps bool
	// OSC52 is the clipboard policy for remote programs.
	OSC52 ClipboardAccess
	// OSCNotifications is the desktop notification mode for OSC 9/777/99.
	OSCNotifications NotificationMode
	// DynamicTabTitleMode selects which Tabs follow the shell-reported OSC 0/2
	// title. It defaults to every Session, so a plain shell's title names its
	// Tab too.
	DynamicTabTitleMode DynamicTabTitleMode
	// Encoding is the default terminal encoding for a new Session. The
	// original default is UTF-8.
	Encoding Encoding
	// Encodings remembers a chosen encoding by scope, so a Host reopens with
	// the encoding its Session last used. Scope is "local" or "host:<id>".
	Encodings map[string]Encoding
	// PasteProtection asks before pasting multiple lines. It is off by
	// default, as in the original.
	PasteProtection bool
	// PasteMinLines is the line count at which PasteProtection asks. The
	// original default is 2.
	PasteMinLines int
	// CopyOnSelect writes a pointer selection to the clipboard when the drag
	// ends. It is off by default, as in the original: a drag leaves the
	// clipboard alone until Copy.
	CopyOnSelect bool
	// DropAction is what dropping files on a terminal does.
	DropAction DropAction
	// AutocompleteEnabled shows command suggestions from configured sources.
	AutocompleteEnabled bool
	// AutocompleteGhostText draws the first suggestion inline. It is off by
	// default; the popup menu is the original default surface.
	AutocompleteGhostText bool
	// AutocompletePopupMenu shows the list of suggestions.
	AutocompletePopupMenu bool
	// AutocompleteDebounceMs delays recomputing suggestions after a keystroke.
	AutocompleteDebounceMs int
	// AutocompleteMinChars is the prefix length at which suggestions appear.
	AutocompleteMinChars int
	// AutocompleteMaxSuggestions caps the result list.
	AutocompleteMaxSuggestions int
	// AutocompleteHistoryScope selects host-only or global history.
	AutocompleteHistoryScope AutocompleteHistoryScope
	// KeywordHighlightEnabled applies the configured rules to terminal output.
	KeywordHighlightEnabled bool
	// KeywordHighlightRules are the configured regular expressions and colors.
	KeywordHighlightRules []KeywordHighlightRule
	// ConnectionLogRetentionCount is how many connection logs are kept. Zero
	// keeps every log.
	ConnectionLogRetentionCount int
	// ConnectionLogRetentionDays is how many days of connection logs are
	// kept. Zero keeps logs of every age.
	ConnectionLogRetentionDays int
	// HistoryCaptureHookEnabled installs the session-scoped shell hook that
	// raises command capture to Tier 1. It is portable and on by default. When
	// it is off, Sessions fall back to native OSC 133/7 or typed input.
	HistoryCaptureHookEnabled bool
	// LocalAutoCloseOnExit closes a local shell's Tab when the shell exits
	// normally instead of keeping the ended screen. It is portable and on by
	// default. It affects local Sessions only: remote Sessions and failed
	// transports keep their exit screen, and a tmux detach still closes as
	// before.
	LocalAutoCloseOnExit bool
	// LegacyAlgorithms offers legacy ciphers, key exchanges, and host-key
	// types to an Unsaved Host, which has no saved backing to hold the
	// per-Host setting. A saved Host always uses its own value, so this
	// preference never widens a saved Host's offer. It is off by default.
	LegacyAlgorithms bool
	// RawTerminalMode renders every Session as one raw terminal screen and
	// bypasses Lens history blocks. It is off by default, so Lens mode is on
	// by default.
	RawTerminalMode bool
	// HistoryBudgetBytes is how many bytes of finished command output each
	// pane retains before evicting the oldest lines. Zero or negative uses the
	// 64 MiB default.
	HistoryBudgetBytes int64
}

// DefaultHistoryBudgetBytes is how much finished command output each pane
// retains before evicting the oldest lines: 64 MiB.
const DefaultHistoryBudgetBytes int64 = 64 << 20

// NormalizeHistoryBudgetBytes falls back to the default for an unset or
// negative budget.
func NormalizeHistoryBudgetBytes(value int64) int64 {
	if value <= 0 {
		return DefaultHistoryBudgetBytes
	}
	return value
}

// Portable returns the terminal settings that follow the user between
// devices. LogDirectory names a local filesystem path and stays on this
// device; Encodings records the last encoding each local Session used, which
// is per-device state rather than a preference.
func Portable(settings Settings) Settings {
	settings.LogDirectory = ""
	settings.Encodings = nil
	return settings
}

// MergePortable overlays a synced terminal document on the current one while
// keeping the local log directory and the per-device last-used encodings.
func MergePortable(current, portable Settings) Settings {
	next := portable
	next.LogDirectory = current.LogDirectory
	next.Encodings = current.Encodings
	return Normalize(next)
}

// EncodingScopeLocal is the encoding scope of local shell Sessions.
const EncodingScopeLocal = "local"

// EncodingScopeHost returns the encoding scope of a Host's Sessions.
func EncodingScopeHost(hostID string) string {
	if hostID == "" {
		return EncodingScopeLocal
	}
	return "host:" + hostID
}

// Defaults returns the application defaults: logging off with a text format
// and no timestamps, OSC 52 write-only, notifications always, and every
// Session's Tab following the shell-reported title.
func Defaults() Settings {
	return Settings{
		LoggingEnabled:      false,
		LogDirectory:        "",
		LogFormat:           DefaultLogFormat,
		LogTimestamps:       false,
		OSC52:               ClipboardWriteOnly,
		OSCNotifications:    NotificationAlways,
		DynamicTabTitleMode: DynamicTabTitleAll,
		Encoding:            EncodingUTF8,
		Encodings:           nil,
		PasteProtection:     false,
		PasteMinLines:       DefaultPasteMinLines,
		CopyOnSelect:        false,
		DropAction:          DropInsert,

		AutocompleteEnabled:        true,
		AutocompleteGhostText:      false,
		AutocompletePopupMenu:      true,
		AutocompleteDebounceMs:     DefaultAutocompleteDebounceMs,
		AutocompleteMinChars:       DefaultAutocompleteMinChars,
		AutocompleteMaxSuggestions: DefaultAutocompleteMaxSuggestions,
		AutocompleteHistoryScope:   AutocompleteHistoryHost,
		KeywordHighlightEnabled:    true,
		KeywordHighlightRules:      DefaultKeywordHighlightRules(),

		ConnectionLogRetentionCount: DefaultConnectionLogRetentionCount,
		ConnectionLogRetentionDays:  0,

		HistoryCaptureHookEnabled: true,
		LocalAutoCloseOnExit:      true,
		RawTerminalMode:           false,
		HistoryBudgetBytes:        DefaultHistoryBudgetBytes,
	}
}

// Normalize validates a stored value, falling back to the original default
// for an unknown enum. It does not trim the directory: a user may store a
// path with meaningful spaces.
func Normalize(settings Settings) Settings {
	settings.LogFormat = normalizeLogFormat(settings.LogFormat)
	if settings.OSC52 == "" {
		settings.OSC52 = ClipboardWriteOnly
	} else if !settings.OSC52.Valid() {
		settings.OSC52 = ClipboardWriteOnly
	}
	if settings.OSCNotifications == "" {
		settings.OSCNotifications = NotificationAlways
	} else if !settings.OSCNotifications.Valid() {
		settings.OSCNotifications = NotificationAlways
	}
	settings.DynamicTabTitleMode = NormalizeDynamicTabTitleMode(settings.DynamicTabTitleMode)
	settings.Encoding = NormalizeEncoding(settings.Encoding)
	settings.PasteMinLines = NormalizePasteMinLines(settings.PasteMinLines)
	if !settings.DropAction.Valid() {
		settings.DropAction = DropInsert
	}
	if !settings.AutocompleteHistoryScope.Valid() {
		settings.AutocompleteHistoryScope = AutocompleteHistoryHost
	}
	settings.AutocompleteMinChars = NormalizeAutocompleteMinChars(settings.AutocompleteMinChars)
	settings.AutocompleteMaxSuggestions = NormalizeAutocompleteMaxSuggestions(settings.AutocompleteMaxSuggestions)
	settings.AutocompleteDebounceMs = NormalizeAutocompleteDebounce(settings.AutocompleteDebounceMs)
	settings.KeywordHighlightRules = NormalizeKeywordHighlightRules(settings.KeywordHighlightRules)
	settings.ConnectionLogRetentionCount = NormalizeRetentionCount(settings.ConnectionLogRetentionCount)
	settings.ConnectionLogRetentionDays = NormalizeRetentionDays(settings.ConnectionLogRetentionDays)
	settings.HistoryBudgetBytes = NormalizeHistoryBudgetBytes(settings.HistoryBudgetBytes)
	if len(settings.Encodings) > 0 {
		encodings := make(map[string]Encoding, len(settings.Encodings))
		for scope, encoding := range settings.Encodings {
			if scope == "" || !encoding.Valid() {
				continue
			}
			encodings[scope] = encoding
		}
		if len(encodings) == 0 {
			encodings = nil
		}
		settings.Encodings = encodings
	} else {
		settings.Encodings = nil
	}
	return settings
}

func normalizeLogFormat(format LogFormat) LogFormat {
	switch format {
	case LogFormatText, LogFormatRaw, LogFormatHTML:
		return format
	default:
		return DefaultLogFormat
	}
}

// Valid reports whether the clipboard policy is one the application knows.
func (access ClipboardAccess) Valid() bool {
	switch access {
	case ClipboardOff, ClipboardWriteOnly, ClipboardReadWrite, ClipboardPrompt:
		return true
	default:
		return false
	}
}

// WritesAllowed reports whether a program may write the clipboard.
func (access ClipboardAccess) WritesAllowed() bool { return access != ClipboardOff }

// ReadsAllowed reports whether a program may read the clipboard without a
// prompt.
func (access ClipboardAccess) ReadsAllowed() bool { return access == ClipboardReadWrite }

// AsksOnRead reports whether a read waits for the user's decision.
func (access ClipboardAccess) AsksOnRead() bool { return access == ClipboardPrompt }

// Valid reports whether the notification mode is one the application knows.
func (mode NotificationMode) Valid() bool {
	switch mode {
	case NotificationOff, NotificationUnfocused, NotificationAlways:
		return true
	default:
		return false
	}
}
