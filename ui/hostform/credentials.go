package hostform

import (
	"github.com/egoist/mygo/ui"

	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
)

// AuthMethod renders the SSH credential method shared by both Host editors.
func AuthMethod(c *ui.Context, form *vaultstate.Form, m locales.Messages) {
	labels := []string{m.VaultHostAuthAuto(), m.VaultHostAuthPassword(), m.VaultHostAuthKey(), m.VaultHostAuthCertificate()}
	methods := []domainvault.HostAuthMethod{domainvault.HostAuthAuto, domainvault.HostAuthPassword, domainvault.HostAuthKey, domainvault.HostAuthCertificate}
	selected := labels[0]
	for index, method := range methods {
		if form.AuthMethod == string(method) {
			selected = labels[index]
			break
		}
	}
	kit.FormRow(c, m.VaultHostAuthMethod(), func() {
		if ui.Select(c, &selected, labels).Width(180).Changed() {
			for index, label := range labels {
				if selected == label {
					form.AuthMethod = string(methods[index])
					c.Invalidate()
					break
				}
			}
		}
	})
}
