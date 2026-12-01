package wallpaper

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// MediaKind is the media family a Wallpaper file belongs to. It mirrors
// application/wallpaper.MediaKind; the app runtime converts at the package
// boundary.
type MediaKind int

const (
	MediaStill MediaKind = iota
	MediaAnimated
	MediaVideo
)

// MediaInfo describes a stored Wallpaper's decoded shape.
type MediaInfo struct {
	Kind     MediaKind
	Width    int
	Height   int
	Frames   int
	Duration time.Duration
	FPS      float64
	Pixels   int64
}

// Problem names why media is unavailable. Its values are stable and shared
// with application/wallpaper; the app runtime converts between the two.
type Problem string

const (
	ProblemNone             Problem = ""
	ProblemRead             Problem = "read"
	ProblemTooLarge         Problem = "too-large"
	ProblemTooManyPixels    Problem = "too-many-pixels"
	ProblemDimension        Problem = "dimension"
	ProblemUnsupported      Problem = "unsupported"
	ProblemCorrupt          Problem = "corrupt"
	ProblemAnimationBudget  Problem = "animation-budget"
	ProblemVideoUnsupported Problem = "video-unsupported"
	ProblemVideoBudget      Problem = "video-budget"
	ProblemMissing          Problem = "missing"
	// ProblemSave is a UI-only addition: a display edit parsed but the
	// preferences document could not be written.
	ProblemSave Problem = "save"
	// ProblemVideoOnPhone is a UI-only addition: a phone import was rejected
	// because phones never render video. It keeps that reason distinct from
	// the desktop render failure's.
	ProblemVideoOnPhone Problem = "video-on-phone"
)

// Target selects the Wallpaper block a control edits. Host == "" means the
// app-wide block; any other value means that Host's override.
type Target struct {
	Host model.HostID
}

// State is the inline state the Wallpaper controls show. The order is the
// display precedence: an import in flight wins over a missing file, which
// wins over a failed load, which wins over OK.
type State int

const (
	StateOK State = iota
	StateImporting
	StateMissing
	StateFailed
)

// ViewModel is what the shared controls draw for one target.
type ViewModel struct {
	Block domainpreferences.Wallpaper
	State State
	// Kind is the effective media's family. The controls refuse Tile for
	// animated and video media and show the animated badge.
	Kind    MediaKind
	Problem Problem

	// Preview is the decoded still or an animated image's poster that the
	// thumbnail composes, or nil while it loads, when no media is set, and
	// when the media is missing or failed.
	Preview *ui.Bitmap
	// PreviewTile composes the thumbnail's tile synchronously for a device
	// pixel size and scale, cached with the media. It is nil when no still is
	// available. Tile patterns are precomposed so the thumbnail costs one draw.
	PreviewTile func(deviceW, deviceH int, scale float32) *ui.Bitmap
}

// Controller is the view-facing seam the shared Wallpaper controls use. The
// app runtime implements it; view code never reads files, opens a picker, or
// owns Wallpaper state.
type Controller interface {
	// View returns the effective block and its inline import/load state.
	View(target Target) ViewModel
	// Set applies edit to the target's display block. A global edit saves the
	// preferences document; an override edit is memory-only. Every display
	// edit is draw-time: it changes how the committed media is drawn, never
	// which media is loaded.
	Set(target Target, edit func(*domainpreferences.Wallpaper))
	// Choose opens the native picker and starts an asynchronous import.
	Choose(target Target)
	// ClearImage removes the media from the target while keeping the display
	// settings.
	ClearImage(target Target)
	// HasOverride reports whether the Host has its own Wallpaper block.
	HasOverride(host model.HostID) bool
	// UseGlobalDefault deletes the target Host's override, so it shows the
	// app-wide block again, and releases its media reference.
	UseGlobalDefault(target Target)
}
