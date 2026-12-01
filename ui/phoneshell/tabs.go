package phoneshell

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/wallpaper"
)

// The native tab bar. It is separated from the sections because it is the one
// part the phone build only reaches through MyGo's application object, so the
// section tests drive the routers without it (the tester has no app).

// sectionKeys name the sections in the Wallpaper window ids. The id is what
// the render manager keys each window's committed state by.
var sectionKeys = [sectionCount]string{
	"sessions", "hosts", "monitoring", "vault", "settings",
}

// Show creates one window per section and the native tab bar over them. The
// tab bar's choice is recorded on the shell, so Selected follows the user.
// Show must run on the main thread once MyGo is ready (App.WhenReady).
func (s *Shell) Show() error {
	s.bindWallpaperWindows()
	for i := range s.sections {
		s.windows[i] = mygo.NewWindow(mygo.WindowOptions{
			Title:   s.sections[i].info.Title,
			Hidden:  true,
			Content: ui.View(s.sections[i].view),
		})
	}
	items := make([]mygo.TabItem, len(s.sections))
	for i, sec := range s.sections {
		items[i] = mygo.TabItem{Title: sec.info.Title, Symbol: sec.info.Symbol, Window: s.windows[i]}
	}
	tabs, err := mygo.NewTabs(items...)
	if err != nil {
		return err
	}
	s.tabs = tabs
	tabs.OnSelect(func(i int) { s.Select(Section(i)) })
	return nil
}

// Tabs returns the native tab bar Show created, or nil before Show.
func (s *Shell) Tabs() *mygo.Tabs { return s.tabs }

// bindWallpaperWindows gives every section window except Settings its own
// Wallpaper render state, bound to the Host of the Session the user focused
// last. Settings stays opaque: its composite thumbnail is the only preview.
func (s *Shell) bindWallpaperWindows() {
	if s.wallpaperManager == nil {
		return
	}
	for i := range s.sections {
		if Section(i) == Settings {
			continue
		}
		s.sections[i].wallpaper = s.wallpaperManager.Window(
			"phone:"+sectionKeys[i],
			wallpaper.WindowOptions{
				Host: s.wallpaperHost,
				// The app leaving the foreground pauses animation playback;
				// returning invalidates the sections so it resumes here.
				Paused: func() bool { return s.backgrounded },
			})
	}
}
