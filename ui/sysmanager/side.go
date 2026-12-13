package sysmanager

import (
	"github.com/egoist/mygo/ui"

	appsysmanager "github.com/mslxl/natcatty/application/sysmanager"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
)

// ShowHost points the side panel's System tool at a Session's Host and starts
// sampling it. The Host is captured when the tool opens: while it stays open,
// a later focus change does not retarget it. The side surface never follows
// another Session's Host. A Host added to the Vault since the last load is
// found by reloading; a Host the Vault lacks shows nothing rather than another
// Host.
func (s *State) ShowHost(id string) {
	if s.active {
		return
	}
	s.surface = domainplugin.PanelSurfaceSide
	s.sideHost = id
	s.hostID = id
	s.Activate()
	if s.hostID != id {
		s.hostID = ""
		if s.service != nil {
			s.service.Stop()
		}
		if s.extensions != nil {
			s.extensions.DeactivatePanel(s.surface)
		}
	}
}

// Hide stops sampling once the side panel no longer draws the System tool.
func (s *State) Hide() {
	s.sideHost = ""
	if s.active {
		s.Deactivate()
	}
}

// SideView is the System tool of a Session's side panel: the System manager
// for the Session's own Host, so it has no Host picker. The status and the
// refresh controls sit above the tabs, which scroll sideways in the narrow
// panel.
func SideView(s *State) func(*ui.Context) {
	s.compact = true
	s.surface = domainplugin.PanelSurfaceSide
	return func(c *ui.Context) {
		s.Flush()
		m := locales.In(c.Locale())
		t := c.Theme()

		ui.Column(c).Fill().MinWidth(0).Padding(8).Gap(surfaceGap).Children(func() {
			if _, ok := s.CurrentHost(); !ok || s.HostID() == "" {
				emptyState(c, m.SidePanelSystemNoHost(), t)
				return
			}
			state := s.TabState(s.Tab())
			// One row however narrow the panel: the status, the interval,
			// Refresh as an icon, and the persisted tab-layout menu.
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				text, color := statusText(m, state, t)
				dot := color
				if state.Status == appsysmanager.StatusLive {
					dot = t.Success
				}
				ui.Box(c).Size(7, 7).Radius(4).Background(dot).Shrink(0)
				ui.Text(c, text).FontSize(kit.M(c).Font.Footnote).TextColor(color).SingleLine().Grow(1).MinWidth(0)
				sideRefreshControls(c, s, m)
			})
			if problem := problemText(m, s.Problem()); problem != "" {
				ui.Text(c, problem).FontSize(kit.M(c).Font.Footnote).TextColor(t.Danger)
			}
			if notice := actionNotice(s, m); notice != "" {
				ui.Text(c, notice).FontSize(kit.M(c).Font.Footnote).TextColor(actionNoticeColor(s, t))
			}
			tabs(c, s, m)
			tabContent(c, s, m, t)
		})
		confirmation(c, s, m)
	}
}

// sideRefreshControls are the refresh interval, Refresh now, and the tab-layout
// menu, compact for the side panel.
func sideRefreshControls(c *ui.Context, s *State, m locales.Messages) {
	if s.Tab() != appsysmanager.TabExtensions {
		choices := make([]string, 0, len(domainpreferences.SysManagerIntervalChoices))
		for _, seconds := range domainpreferences.SysManagerIntervalChoices {
			choices = append(choices, m.SysManagerSeconds(seconds))
		}
		current := m.SysManagerSeconds(s.Interval())
		chosen := current
		ui.Select(c, &chosen, choices).Width(76).MinWidth(76).Label(m.SysManagerRefresh())
		if chosen != current {
			for index, label := range choices {
				if label == chosen {
					s.SetInterval(domainpreferences.SysManagerIntervalChoices[index])
					break
				}
			}
			c.Invalidate()
		}
	}
	c.Key("sysmanager-side-refresh")
	if kit.IconButton(c, icons.RefreshCw, m.SysManagerRefreshNow()).Clicked() {
		s.Refresh()
		c.Invalidate()
	}
	tabsMenu(c, s, m)
}
