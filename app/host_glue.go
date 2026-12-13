//go:build !ios && !android

package app

import (
	"github.com/mslxl/natcatty/adapters/store"
	appplugin "github.com/mslxl/natcatty/application/plugin"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// publishHostChange forwards one committed Host record change to subscribed
// plugin fibers. The record layer calls it after the write commits; the event
// bus applies the exact per-event permission grant, so an unsubscribed or
// unauthorized fiber never observes it.
func publishHostChange(manager *appplugin.Manager, change store.HostChange) {
	if manager == nil {
		return
	}
	id := string(change.ID)
	if change.Deleted {
		manager.PublishEvent(domainplugin.EventHostsDeleted,
			domainplugin.HostDeletedEvent{ID: id, Label: change.Label})
		return
	}
	manager.PublishEvent(domainplugin.EventHostsChanged,
		domainplugin.HostChangedEvent{ID: id, Label: change.Label,
			Created: change.Created, Changed: change.Changed})
}

// openHostActionView opens the View target of a Host action in the shell. The
// action already carries its Host context, so a Pane target splits the active
// Host Tab beside its terminal; a Tab or Window target creates that work
// surface. A Pane target with no matching Host Tab falls back to a work Tab.
func openHostActionView(shell *state.State, viewID, contextKey string,
	placement domainplugin.Placement) error {
	if shell == nil {
		return state.ErrNoViews
	}
	request := appview.OpenRequest{
		ViewID: viewID, ContextKey: contextKey, Placement: placement,
	}
	if placement == domainplugin.PlacementPane {
		if target, ok := shell.HostViewTarget(contextKey); ok {
			request.Target = target
		}
	}
	_, err := shell.OpenView(request)
	return err
}
