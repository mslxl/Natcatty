package phoneshell

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"

	appsession "github.com/mslxl/natcatty/application/session"
	uiconnection "github.com/mslxl/natcatty/ui/connection"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// phoneConnectTimelineMaxHeight bounds the dial history's visible height on the
// phone. A long jump chain or a multi-factor login can report dozens of steps;
// the history scrolls, following the newest stage until the user scrolls up.
const phoneConnectTimelineMaxHeight = 220

// drawConnectProgress shows a connecting Pane's animated spinner, its target,
// and the dial stages reported so far. The oldest stages are muted history with
// a check; the newest is the current stage and is highlighted. A page that
// calls it polls until the open's outcome lands.
func drawConnectProgress(c *ui.Context, label string, progress []appsession.ConnectProgress,
	scroll *ui.ScrollState) {

	m := locales.In(c.Locale())
	ui.Column(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		spinner := ui.Icon(c, icons.Lucide(icons.Loader)).Size(24, 24).TextColor(c.Theme().Warning)
		if !c.Preferences().ReduceMotion {
			spinner.Rotate(spinner.Loop("phone-connecting-spinner", time.Second, ui.Linear) * 360)
		}
		kit.EmptyHint(c, "Connecting to "+label+"…")
		phoneConnectTimeline(c, m, progress, scroll)
	})
}

// phoneConnectTimeline lists a dial's reported stages, oldest first, scrolling
// and following the newest stage until the user scrolls up.
func phoneConnectTimeline(c *ui.Context, m locales.Messages,
	progress []appsession.ConnectProgress, scroll *ui.ScrollState) {

	if len(progress) == 0 {
		return
	}
	if scroll != nil && scroll.Y >= scroll.MaxY {
		scroll.Y = math.MaxFloat32
	}
	ui.Scroll(c).MaxHeight(phoneConnectTimelineMaxHeight).TrackScroll(scroll).Children(func() {
		ui.Column(c).Gap(2).AlignItems(ui.Center).Children(func() {
			for i, step := range progress {
				text := uiconnection.ConnectStageText(m, step)
				if text == "" {
					continue
				}
				current := i == len(progress)-1
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					if !current {
						ui.Icon(c, icons.Lucide(icons.CircleCheck)).Size(10, 10).
							TextColor(c.Theme().TextMuted.Alpha(0.7))
					}
					color := c.Theme().TextMuted
					if current {
						color = c.Theme().Text
					}
					ui.Text(c, text).TextColor(color).FontSize(kit.M(c).Font.Footnote).SingleLine()
				})
			}
		})
	})
}
