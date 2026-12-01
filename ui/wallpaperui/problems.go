package wallpaperui

import (
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// ProblemMessage returns the localized one-line reason a Wallpaper import or
// load failed. An unknown problem uses the damaged-file message, so a later
// slice's problem never goes blank.
func ProblemMessage(m locales.Messages, problem wallpaper.Problem) string {
	switch problem {
	case wallpaper.ProblemTooLarge:
		return m.SettingsWallpaperTooLarge()
	case wallpaper.ProblemTooManyPixels, wallpaper.ProblemDimension:
		return m.SettingsWallpaperTooManyPixels()
	case wallpaper.ProblemAnimationBudget:
		return m.SettingsWallpaperAnimationBudget()
	case wallpaper.ProblemVideoBudget:
		return m.SettingsWallpaperVideoBudget()
	case wallpaper.ProblemVideoUnsupported:
		return m.SettingsWallpaperVideoUnsupported()
	case wallpaper.ProblemVideoOnPhone:
		return m.SettingsWallpaperVideoOnPhone()
	case wallpaper.ProblemUnsupported:
		return m.SettingsWallpaperUnsupported()
	case wallpaper.ProblemCorrupt:
		return m.SettingsWallpaperCorrupt()
	case wallpaper.ProblemRead:
		return m.SettingsWallpaperRead()
	case wallpaper.ProblemMissing:
		return m.SettingsWallpaperMissing()
	case wallpaper.ProblemSave:
		return m.SettingsWallpaperSave()
	default:
		return m.SettingsWallpaperCorrupt()
	}
}
