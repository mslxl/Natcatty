package vault

import (
	"strings"

	"github.com/egoist/mygo/ui"
	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
)

// hostJumpHostsField renders the Host's own jump chain read-only. Editing a
// route lives outside this form, so the row only reports the saved hops.
func hostJumpHostsField(c *ui.Context, s *vaultstate.State, m locales.Messages, t *ui.Theme, protocol string) {
	labels := strings.Join(s.JumpHostLabels(s.HostJumpChain()), ", ")
	if labels == "" && !domainvault.Protocol(protocol).SupportsProxy() {
		// A protocol whose route cannot run through SSH has no chain to show.
		// Telnet does route through SSH jumps, so it keeps the row.
		return
	}
	kit.FormRow(c, m.VaultHostJumpHosts(), func() {
		if labels == "" {
			ui.Text(c, m.VaultNone())
			return
		}
		ui.Text(c, labels)
	}).Description(m.VaultHostJumpHostsHint())
}
