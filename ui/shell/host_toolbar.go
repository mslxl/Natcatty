package shell

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// hostToolbar renders the actions declared for the active Host beside the
// Pane's own controls. A local Tab has no Host and therefore no actions. The
// toolbar only renders and routes: it never interprets what an action does.
func hostToolbar(c *ui.Context, s *state.State) {
	hostID, ok := s.ActiveHostID()
	if !ok {
		return
	}
	actions := s.HostActions(hostID)
	if len(actions) == 0 {
		return
	}
	ui.Box(c).Size(1, 16).Margin(0, 2).Background(c.Theme().Border).
		Shrink(0).AlignSelf(ui.Center)
	for _, action := range actions {
		hostActionButton(c, action, c.Theme())
	}
}

// hostActionButton is one Host toolbar action: an icon button named and
// tooltipped by its resolved label, disabled while the contribution says so.
func hostActionButton(c *ui.Context, action state.HostAction, t *ui.Theme) ui.Element {
	button := ui.ButtonBase(c).Key("host-action-"+action.ID).Label(action.Label).
		Tooltip(action.Label).Size(22, 22).Radius(5).Justify(ui.Center).
		AlignItems(ui.Center).TextColor(t.TextMuted).Shrink(0)
	switch {
	case !action.Enabled:
		button.Disabled(true).Opacity(0.5)
	case button.Hovered():
		button.Background(kit.Subtle(t)).TextColor(t.Text)
	}
	button.Children(func() {
		ui.Icon(c, hostActionIcon(action.Icon)).Size(14, 14)
	})
	if action.Enabled && action.Run != nil && button.Clicked() {
		action.Run()
		c.Invalidate()
	}
	return button
}

// hostActionIcon resolves a declared icon name, falling back to the generic
// plugin mark for an empty or unknown name.
func hostActionIcon(name string) *ui.SVG {
	if name != "" && icons.Has(name) {
		return icons.Lucide(name)
	}
	return icons.Lucide(icons.Plug)
}
