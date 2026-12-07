// SPDX-License-Identifier: GPL-3.0-or-later

package connection

import (
	appsession "github.com/mslxl/natcatty/application/session"
	"github.com/mslxl/natcatty/ui/locales"
)

// ConnectStageText localizes one dial stage for a connecting Pane. The desktop
// shell and the phone shell share it so both name the same stage the same way.
// An unknown stage renders nothing, so a placeholder never shows an
// untranslated token. Detail is the stage's technical subject, such as an
// authentication method or host-key algorithm; it never carries credential
// material.
func ConnectStageText(m locales.Messages, progress appsession.ConnectProgress) string {
	switch progress.Stage {
	case appsession.ConnectStageStarting:
		return m.ConnectionStageStarting()
	case appsession.ConnectStageResolving:
		return m.ConnectionStageResolving()
	case appsession.ConnectStageProviderStarting:
		return m.ConnectionStageProviderStarting()
	case appsession.ConnectStageProviderReady:
		return m.ConnectionStageProviderReady()
	case appsession.ConnectStageProxyConnecting:
		if progress.Detail != "" {
			return m.ConnectionStageProxyConnecting(progress.Detail)
		}
		return m.ConnectionStageProxyConnectingGeneric()
	case appsession.ConnectStageProxyConnected:
		return m.ConnectionStageProxyConnected()
	case appsession.ConnectStageTCPConnecting:
		if progress.Label != "" {
			return m.ConnectionStageConnecting(progress.Label)
		}
		return m.ConnectionStageStarting()
	case appsession.ConnectStageTCPConnected:
		return m.ConnectionStageTCPConnected()
	case appsession.ConnectStageHandshake:
		if progress.Label != "" {
			return m.ConnectionStageHandshake(progress.Label)
		}
		return m.ConnectionStageHandshakeGeneric()
	case appsession.ConnectStageHostKeyVerifying:
		if progress.Detail != "" {
			return m.ConnectionStageHostKeyVerifyingType(progress.Detail)
		}
		return m.ConnectionStageHostKeyVerifying()
	case appsession.ConnectStageHostKeyVerified:
		if progress.Detail != "" {
			return m.ConnectionStageHostKeyVerifiedType(progress.Detail)
		}
		return m.ConnectionStageHostKeyVerified()
	case appsession.ConnectStageAuthenticating:
		return m.ConnectionStageAuthenticating()
	case appsession.ConnectStageAuthMethod:
		if progress.Detail != "" {
			return m.ConnectionStageAuthMethod(progress.Detail)
		}
		return m.ConnectionStageAuthenticating()
	case appsession.ConnectStageAuthPrompt:
		if progress.Detail != "" {
			return m.ConnectionStageAuthPrompt(progress.Detail)
		}
		return m.ConnectionStageAuthenticating()
	case appsession.ConnectStageAuthFactor:
		return m.ConnectionStageAuthFactor()
	case appsession.ConnectStageConnected:
		return m.ConnectionStageConnected()
	case appsession.ConnectStageForwarding:
		if progress.Label != "" {
			return m.ConnectionStageForwarding(progress.Label)
		}
		return m.ConnectionStageTCPConnected()
	case appsession.ConnectStageOpeningSession:
		return m.ConnectionStageOpeningSession()
	case appsession.ConnectStageCheckingTmux:
		return m.ConnectionStageCheckingTmux()
	case appsession.ConnectStageDetectingShell:
		return m.ConnectionStageDetectingShell()
	case appsession.ConnectStageOpeningShell:
		return m.ConnectionStageOpeningShell()
	}
	return ""
}
