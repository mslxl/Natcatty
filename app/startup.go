package app

import (
	"context"

	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
)

// startupShell is the part of the shell the launch landing drives.
type startupShell interface {
	Restore(context.Context)
	TabCount() int
	ShowMonitor()
	ShowVault()
	NewTab() error
}

// startupOnboarding is the part of the onboarding wizard the launch decision
// drives. Show makes the wizard the shown surface in place of the landing.
type startupOnboarding interface {
	Show()
}

// applyStartupLanding shows the surface the Layout asks for once the main
// window is ready. A device that has not completed the onboarding sees the
// wizard first, ahead of any restore, so a fresh or upgrading profile is not
// dropped into a stale Workspace before it is set up.
func applyStartupLanding(layout domainpreferences.Layout, shell startupShell, onboarding startupOnboarding) {
	if showOnboarding(layout, onboarding) {
		return
	}
	applyLandingSurface(layout, shell)
}

// showOnboarding shows the wizard while this device has not completed the
// onboarding, and reports whether it did. The desktop and the phone roots share
// this one decision, so both gate on the same device-local flag.
func showOnboarding(layout domainpreferences.Layout, onboarding startupOnboarding) bool {
	if layout.OnboardingCompleted {
		return false
	}
	onboarding.Show()
	return true
}

// applyLandingSurface shows the surface a device that has completed the
// onboarding lands on. Restore wins when it is on and there is a Workspace to
// restore; with nothing to restore, the landing still decides.
func applyLandingSurface(layout domainpreferences.Layout, shell startupShell) {
	if layout.RestorePreviousSession {
		shell.Restore(context.Background())
		if shell.TabCount() > 0 {
			return
		}
	}
	switch layout.StartupLanding {
	case domainpreferences.StartupMonitoring:
		shell.ShowMonitor()
	case domainpreferences.StartupTerminal, domainpreferences.StartupLast:
		// StartupLast keeps its historical behavior of opening a local shell.
		_ = shell.NewTab()
	default:
		// StartupVault, and any value this build does not know, shows the
		// Vault rather than inventing a surface.
		shell.ShowVault()
	}
}
