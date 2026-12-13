//go:build !ios && !android

package app

import (
	"errors"
	"fmt"

	"github.com/egoist/mygo"

	appplugin "github.com/mslxl/natcatty/application/plugin"
	appview "github.com/mslxl/natcatty/application/view"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
	"github.com/mslxl/natcatty/ui/shell/state"
)

// pluginViewHostPort adapts the shell to the guest View API. Every mutation
// runs on the main thread, so opening a guest View never races the renderer.
// The shell derives the Host context and stable instance handle; the guest
// supplies neither an instance policy nor an arbitrary Host id.
//
// The guest only controls its own contributions: opening another plugin's View
// and controlling another plugin's instance both look like an unknown target,
// so a guest cannot probe which Views or handles exist. The host UI keeps
// addressing every instance directly through the shell.
type pluginViewHostPort struct {
	shell func() *state.State
	// runOnMain runs one mutation on the UI thread. Nil uses mygo.RunOnMain; a
	// test supplies a direct call so it needs no running app loop.
	runOnMain func(func())
}

var _ appplugin.ViewHost = pluginViewHostPort{}

func (h pluginViewHostPort) onMain(fn func()) {
	if h.runOnMain != nil {
		h.runOnMain(fn)
		return
	}
	mygo.RunOnMain(fn)
}

// viewOwnerMatches reports whether a registration belongs to the calling
// plugin. Installed and development copies of one id are distinct principals.
func viewOwnerMatches(owner appview.Owner, caller appplugin.PluginRef) bool {
	return owner.PluginID == caller.ID &&
		owner.Source == caller.Source &&
		owner.Development == caller.Development
}

// viewTargetUnknown is the one refusal for a missing or foreign View target.
func viewTargetUnknown() error {
	return fmt.Errorf("%w: the view target is not available", appplugin.ErrViewTargetUnknown)
}

// OpenView opens or restores one View Instance and returns its stable handle.
// The caller may only open a contribution its own plugin registered.
func (h pluginViewHostPort) OpenView(caller appplugin.PluginRef,
	request appplugin.ViewOpenRequest) (appplugin.ViewContext, error) {
	if h.shell == nil {
		return appplugin.ViewContext{}, appplugin.ErrViewHostUnavailable
	}
	var context appplugin.ViewContext
	var err error
	h.onMain(func() {
		shell := h.shell()
		if shell == nil {
			err = appplugin.ErrViewHostUnavailable
			return
		}
		owner, ok := shell.ViewContributionOwner(request.ViewID)
		if !ok || !viewOwnerMatches(owner, caller) {
			err = viewTargetUnknown()
			return
		}
		// An explicit id may name a restored instance. A handle owned by another
		// plugin must look unknown rather than collide, so a guest cannot learn
		// that the handle exists.
		if request.InstanceID != "" {
			if owner, ok := shell.ViewInstanceOwner(request.InstanceID); ok &&
				!viewOwnerMatches(owner, caller) {
				err = viewTargetUnknown()
				return
			}
		}
		target := appview.ViewTarget{
			TabID: request.TargetTabID,
			Side:  domainworkspace.Side(request.TargetSide),
		}
		contextKey, ok := shell.ResolveViewContext(request.ViewID, target)
		if !ok {
			err = fmt.Errorf("%w: no host context accepts %s",
				appplugin.ErrViewTargetUnavailable, request.ViewID)
			return
		}
		handle, openErr := shell.OpenViewHandle(appview.OpenRequest{
			ViewID:     request.ViewID,
			ContextKey: contextKey,
			Placement:  domainplugin.Placement(request.Placement),
			Mode:       appview.OpenMode(request.Mode),
			Target:     target,
			State:      request.State,
			InstanceID: request.InstanceID,
		})
		err = openErr
		if errors.Is(err, appview.ErrUnknownView) {
			err = viewTargetUnknown()
			return
		}
		if err == nil {
			kind, _ := shell.ViewContributionContext(request.ViewID)
			context = appplugin.ViewContext{
				Handle:     handle,
				Kind:       kind,
				ContextKey: contextKey,
				HostID:     viewContextHostID(kind, contextKey),
				HostLabel:  shell.ViewHostLabel(request.ViewID, contextKey),
			}
		}
	})
	return context, err
}

// viewContextHostID returns the stable Host id only for a host-scoped View.
// A local View carries no Host id even when its context key is not "global".
func viewContextHostID(kind domainplugin.ViewContextKind, contextKey string) string {
	if kind != domainplugin.ViewContextHost {
		return ""
	}
	return contextKey
}

// ViewDisplay returns the host-derived context of one live View Instance of
// the caller. A foreign or unknown handle looks the same.
func (h pluginViewHostPort) ViewDisplay(caller appplugin.PluginRef,
	instanceID string) (appplugin.ViewContext, error) {
	if h.shell == nil {
		return appplugin.ViewContext{}, appplugin.ErrViewHostUnavailable
	}
	var context appplugin.ViewContext
	var err error
	h.onMain(func() {
		shell := h.shell()
		if shell == nil {
			err = appplugin.ErrViewHostUnavailable
			return
		}
		owner, ok := shell.ViewInstanceOwner(instanceID)
		if !ok || !viewOwnerMatches(owner, caller) {
			err = viewTargetUnknown()
			return
		}
		contextKey, hostLabel, ok := shell.ViewDisplay(instanceID)
		if !ok {
			err = viewTargetUnknown()
			return
		}
		kind, _ := shell.ViewInstanceContext(instanceID)
		context = appplugin.ViewContext{
			Handle: instanceID, Kind: kind, ContextKey: contextKey,
			HostID: viewContextHostID(kind, contextKey), HostLabel: hostLabel,
		}
	})
	return context, err
}

// CloseView closes one View Instance and its surface. The caller may only
// close an instance its own plugin owns.
func (h pluginViewHostPort) CloseView(caller appplugin.PluginRef, instanceID string) error {
	if h.shell == nil {
		return appplugin.ErrViewHostUnavailable
	}
	var err error
	h.onMain(func() {
		shell := h.shell()
		if shell == nil {
			err = appplugin.ErrViewHostUnavailable
			return
		}
		owner, ok := shell.ViewInstanceOwner(instanceID)
		if !ok || !viewOwnerMatches(owner, caller) {
			err = viewTargetUnknown()
			return
		}
		err = shell.CloseView(instanceID)
		if errors.Is(err, appview.ErrUnknownInstance) {
			err = viewTargetUnknown()
		}
	})
	return err
}

// ViewState returns a copy of the opaque restore state of one live instance
// the caller owns. A foreign or unknown handle looks the same.
func (h pluginViewHostPort) ViewState(caller appplugin.PluginRef, instanceID string) ([]byte, error) {
	if h.shell == nil {
		return nil, appplugin.ErrViewHostUnavailable
	}
	var state []byte
	var err error
	h.onMain(func() {
		shell := h.shell()
		if shell == nil {
			err = appplugin.ErrViewHostUnavailable
			return
		}
		owner, ok := shell.ViewInstanceOwner(instanceID)
		if !ok || !viewOwnerMatches(owner, caller) {
			err = viewTargetUnknown()
			return
		}
		value, ok := shell.ViewInstanceState(instanceID)
		if !ok {
			err = viewTargetUnknown()
			return
		}
		state = value
	})
	return state, err
}

// SetViewState replaces the opaque restore state of one live instance the
// caller owns. The host enforces the per-instance cap.
func (h pluginViewHostPort) SetViewState(caller appplugin.PluginRef,
	instanceID string, state []byte) error {
	if h.shell == nil {
		return appplugin.ErrViewHostUnavailable
	}
	var err error
	h.onMain(func() {
		shell := h.shell()
		if shell == nil {
			err = appplugin.ErrViewHostUnavailable
			return
		}
		owner, ok := shell.ViewInstanceOwner(instanceID)
		if !ok || !viewOwnerMatches(owner, caller) {
			err = viewTargetUnknown()
			return
		}
		err = shell.SetViewInstanceState(instanceID, state)
		switch {
		case errors.Is(err, appview.ErrUnknownInstance):
			err = viewTargetUnknown()
		case errors.Is(err, appview.ErrStateTooLarge):
			err = appplugin.ErrViewStateLimit
		}
	})
	return err
}

// FocusView brings an existing View Instance's container into view. The caller
// may only focus an instance its own plugin owns.
func (h pluginViewHostPort) FocusView(caller appplugin.PluginRef, instanceID string) error {
	if h.shell == nil {
		return appplugin.ErrViewHostUnavailable
	}
	var err error
	h.onMain(func() {
		shell := h.shell()
		if shell == nil {
			err = appplugin.ErrViewHostUnavailable
			return
		}
		owner, ok := shell.ViewInstanceOwner(instanceID)
		if !ok || !viewOwnerMatches(owner, caller) {
			err = viewTargetUnknown()
			return
		}
		err = shell.FocusView(instanceID)
		if errors.Is(err, appview.ErrUnknownInstance) {
			err = viewTargetUnknown()
		}
	})
	return err
}
