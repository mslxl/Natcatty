package app

import (
	"github.com/egoist/mygo"

	"github.com/mslxl/natcatty/ui/wallpaper"
)

// watchWallpaperPower holds animated Wallpapers while the system sleeps or the
// screen locks, and resumes them on wake or unlock. It returns a function that
// removes the listeners.
func watchWallpaperPower(manager *wallpaper.Manager) func() {
	if manager == nil {
		return func() {}
	}
	offs := []func(){
		mygo.Power.OnSuspend(func() { manager.SetSuspended(true) }),
		mygo.Power.OnResume(func() { manager.SetSuspended(false) }),
		mygo.Power.OnLockScreen(func() { manager.SetSuspended(true) }),
		mygo.Power.OnUnlockScreen(func() { manager.SetSuspended(false) }),
	}
	return func() {
		for _, off := range offs {
			off()
		}
	}
}
