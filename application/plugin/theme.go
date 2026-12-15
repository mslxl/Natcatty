package plugin

// SetTheme changes the host appearance for every live plugin surface without
// reloading a fiber. It reports whether any token changed.
func (h *HostServices) SetTheme(theme WebviewTheme) bool {
	if h == nil {
		return false
	}
	h.themeMu.Lock()
	if h.theme == theme {
		h.themeMu.Unlock()
		return false
	}
	h.theme = theme
	h.themeMu.Unlock()

	h.mu.Lock()
	sessions := make([]*ServiceSession, 0, len(h.sessions))
	for _, session := range h.sessions {
		sessions = append(sessions, session)
	}
	h.mu.Unlock()
	for _, session := range sessions {
		session.applyTheme(theme)
	}
	return true
}

// Theme returns the current host appearance.
func (h *HostServices) Theme() WebviewTheme {
	if h == nil {
		return WebviewTheme{}
	}
	h.themeMu.RLock()
	defer h.themeMu.RUnlock()
	return h.theme
}

func (s *ServiceSession) applyTheme(theme WebviewTheme) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.theme = theme
	webview := s.webview
	ui := s.ui
	s.mu.Unlock()
	if webview != nil {
		webview.setTheme(theme)
	}
	if ui != nil {
		env := ui.Environment()
		env.Dark = theme.Dark
		env.ReduceMotion = theme.ReduceMotion
		ui.SetEnvironment(env)
	}
}

// SetTheme updates the manager's live plugin surfaces.
func (m *Manager) SetTheme(theme WebviewTheme) bool {
	if m == nil || m.services == nil {
		return false
	}
	return m.services.SetTheme(theme)
}

// Theme returns the manager's current host appearance.
func (m *Manager) Theme() WebviewTheme {
	if m == nil || m.services == nil {
		return WebviewTheme{}
	}
	return m.services.Theme()
}
