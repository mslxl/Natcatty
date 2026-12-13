package plugin

import (
	"errors"
	"fmt"
	"strings"

	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainworkspace "github.com/mslxl/natcatty/domain/workspace"
)

// The View host port opens and controls surface containers on behalf of a
// guest. The shell owns placement, the Host id, and the stable instance
// handle; the guest only names a registered view and an open mode. A guest
// never supplies an instance-policy argument, so it cannot downgrade a
// multi-instance contribution to a singleton.

// ViewOpenRequest is one guest open_view or restore request.
type ViewOpenRequest struct {
	ViewID     string
	ContextKey string
	Placement  string
	// Mode is focus-existing or new-instance. Empty means new-instance.
	Mode string
	// TargetTabID and TargetSide describe the Host Tab and split slot for
	// Pane and Tab placements. The host resolves the Host id from this target
	// or the active Host Tab, never from ContextKey.
	TargetTabID string
	TargetSide  string
	State       []byte
	// InstanceID is the stable id a restore reopens. Empty allocates one.
	InstanceID string
}

// ViewContext is the host-derived context of one View Instance. Kind is the
// context scope the contribution declared. ContextKey is the Host id for a
// host-scoped View and "global" otherwise. HostID repeats that stable id for a
// host-scoped View and is empty for a local one, so a consumer never has to
// reinterpret ContextKey. HostLabel is the Host's display label at the time of
// the call; it is empty for a local View and follows a rename on the next open,
// restore, or attach.
type ViewContext struct {
	Handle     string
	Kind       domainplugin.ViewContextKind
	ContextKey string
	HostID     string
	HostLabel  string
}

// ViewHost opens, closes, and focuses View Instances in the host shell. The
// caller identity is the guest asking, so the host can refuse another plugin's
// Views. Host-side UI actions address the shell directly and are not limited
// to one plugin's contributions.
type ViewHost interface {
	// OpenView returns the stable instance handle and its host-derived
	// context. The host never accepts a guest-supplied Host id.
	OpenView(caller PluginRef, request ViewOpenRequest) (ViewContext, error)
	// ViewDisplay returns the context of an existing instance of the caller.
	ViewDisplay(caller PluginRef, instanceID string) (ViewContext, error)
	CloseView(caller PluginRef, instanceID string) error
	FocusView(caller PluginRef, instanceID string) error
	// ViewState returns the bounded opaque restore state of an existing
	// instance of the caller.
	ViewState(caller PluginRef, instanceID string) ([]byte, error)
	// SetViewState replaces the bounded opaque restore state of an existing
	// instance of the caller. The host enforces the per-instance cap.
	SetViewState(caller PluginRef, instanceID string, state []byte) error
}

// View host errors surfaced to the guest as native UI statuses.
var (
	// ErrViewHostUnavailable reports that this host has no View shell port.
	ErrViewHostUnavailable = errors.New("plugin: the view host is not configured")
	// ErrViewTargetUnavailable reports that no Host Tab can accept the View.
	ErrViewTargetUnavailable = errors.New("plugin: no host target accepts the view")
	// ErrViewTargetUnknown reports a View or instance handle that does not
	// exist or does not belong to the caller. The two cases deliberately share
	// one error, so a guest cannot probe another plugin's Views or learn which
	// handles exist.
	ErrViewTargetUnknown = errors.New("plugin: unknown view target")
	// ErrViewStateLimit reports restore state above the per-instance bound.
	ErrViewStateLimit = errors.New("plugin: view state exceeds the per-instance limit")
)

// ValidViewPlacement reports whether a wire placement is declared.
func ValidViewPlacement(placement string) bool {
	return domainworkspace.ViewPlacement(placement).Valid()
}

// ValidViewMode reports whether a wire open mode is declared.
func ValidViewMode(mode string) bool {
	switch mode {
	case "", "focus-existing", "new-instance":
		return true
	}
	return false
}

// ValidViewSide reports whether a wire split side is declared.
func ValidViewSide(side string) bool {
	return side == "" || domainworkspace.Side(side).Valid()
}

// ValidateViewOpen checks the transport-independent request shape.
func ValidateViewOpen(request ViewOpenRequest) error {
	if strings.TrimSpace(request.ViewID) == "" {
		return fmt.Errorf("view: a view id is required")
	}
	if !ValidViewPlacement(request.Placement) {
		return fmt.Errorf("view: unknown placement %q", request.Placement)
	}
	if !ValidViewMode(request.Mode) {
		return fmt.Errorf("view: unknown open mode %q", request.Mode)
	}
	if !ValidViewSide(request.TargetSide) {
		return fmt.Errorf("view: unknown target side %q", request.TargetSide)
	}
	if len(request.State) > domainworkspace.MaxViewStateBytes {
		return fmt.Errorf("view: restore state exceeds the 64 KiB limit")
	}
	return nil
}
