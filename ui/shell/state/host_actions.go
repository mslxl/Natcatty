package state

import "github.com/mslxl/natcatty/domain/model"

// HostAction is one resolved Host toolbar action. The shell renders its label,
// icon, and enabled state and calls Run for the target the contribution
// declared; it never interprets what the action does.
type HostAction struct {
	ID      string
	Label   string
	Icon    string
	Enabled bool
	Run     func()
}

// WithHostActions supplies the Host actions for the active Host Tab. The
// resolver runs on the UI thread and returns an empty slice for a Host with
// no actions.
func WithHostActions(actions func(model.HostID) []HostAction) Option {
	return func(s *State) { s.hostActions = actions }
}

// HostActions returns the actions declared for one Host. A nil resolver or an
// empty Host yields none.
func (s *State) HostActions(hostID model.HostID) []HostAction {
	if s == nil || s.hostActions == nil || hostID == "" {
		return nil
	}
	return s.hostActions(hostID)
}

// ActiveHostID returns the Host of the active Host Tab, or false for a local
// Tab or no Tab. The focused Pane's Session wins; a Host Pane of the same Tab
// is the fallback, so the toolbar follows the Tab while a View Pane has focus.
func (s *State) ActiveHostID() (model.HostID, bool) {
	if s == nil {
		return "", false
	}
	hostID := s.activeHostID()
	if hostID == "" {
		return "", false
	}
	return model.HostID(hostID), true
}
