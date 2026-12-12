package kit

import (
	"hash/fnv"

	"github.com/egoist/mygo/ui"

	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/icons"
)

// AvatarKind selects the glyph of a Host avatar when no distribution logo
// is known.
type AvatarKind int

const (
	// AvatarServer is a remote shell Host.
	AvatarServer AvatarKind = iota
	// AvatarLocal is a local terminal.
	AvatarLocal
	// AvatarSerial is a serial port.
	AvatarSerial
	// AvatarTelnet is a Telnet Host.
	AvatarTelnet
	// AvatarGroup is a Host Group.
	AvatarGroup
	// AvatarMosh is an SSH Host reached over Mosh.
	AvatarMosh
	// AvatarET is an SSH Host reached over EternalTerminal.
	AvatarET
)

// HostAvatarKind returns the fallback glyph shared by the Host list and editor.
func HostAvatarKind(host domainvault.Host) AvatarKind {
	switch host.Protocol {
	case domainvault.ProtocolTelnet:
		return AvatarTelnet
	case domainvault.ProtocolVNC:
		return AvatarServer
	}
	switch host.TransportLabel() {
	case domainvault.TransportMosh:
		return AvatarMosh
	case domainvault.TransportET:
		return AvatarET
	default:
		return AvatarServer
	}
}

// avatarPalette colors Hosts without a known distribution, by a hash of
// their name, so each Host keeps one recognizable color.
var avatarPalette = []string{
	"#2563EB", "#0891B2", "#059669", "#7C3AED", "#DB2777",
	"#EA580C", "#4F46E5", "#0D9488", "#9333EA", "#475569",
}

// HostAvatar draws the rounded tile in front of a Host. A custom icon wins
// over the distro logo; colorHex overrides the brand or icon-default color
// when the Host selected one. size is the tile's edge in DIPs.
func HostAvatar(c *ui.Context, distro, iconID, colorHex string, kind AvatarKind, seed string, size float32) ui.Element {
	var fill ui.Color
	var glyph *ui.SVG
	if iconID != "" {
		glyph = icons.HostIcon(iconID)
		if glyph != nil {
			fill = c.Theme().Accent
		}
	}
	if glyph == nil {
		if color, ok := icons.DistroColor(distro); ok {
			fill = color
			glyph = icons.Distro(distro)
		}
	}
	if glyph == nil {
		switch kind {
		case AvatarLocal:
			fill, glyph = ui.Hex("#334155"), icons.Lucide(icons.SquareTerminal)
		case AvatarSerial:
			fill, glyph = ui.Hex("#D97706"), icons.Lucide(icons.Usb)
		case AvatarTelnet:
			fill, glyph = ui.Hex("#0F766E"), icons.Lucide(icons.Network)
		case AvatarGroup:
			fill, glyph = c.Theme().Accent, icons.Lucide(icons.Folder)
		case AvatarMosh:
			fill, glyph = ui.Hex("#7C3AED"), icons.Lucide(icons.Wifi)
		case AvatarET:
			fill, glyph = ui.Hex("#0891B2"), icons.Lucide(icons.RefreshCw)
		default:
			fill, glyph = SeedColor(seed), icons.Lucide(icons.Server)
		}
	}
	if custom, ok := hostAvatarColor(colorHex); ok {
		fill = custom
	}
	glyphSize := size * 0.5
	return ui.Box(c).Size(size, size).Radius(size * 0.27).Background(fill).Center().Shrink(0).
		TextColor(ui.RGB(255, 255, 255)).
		Children(func() { ui.Icon(c, glyph).Size(glyphSize, glyphSize) })
}

// hostAvatarColor parses the six-digit hex the Vault stores for a manual
// color. A malformed value falls back to the brand/default color.
func hostAvatarColor(value string) (ui.Color, bool) {
	if len(value) != 7 || value[0] != '#' {
		return ui.Color{}, false
	}
	for index := 1; index < len(value); index++ {
		c := value[index]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return ui.Color{}, false
		}
	}
	return ui.Hex(value), true
}

// SeedColor picks a stable palette color for a name.
func SeedColor(seed string) ui.Color {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return ui.Hex(avatarPalette[h.Sum32()%uint32(len(avatarPalette))])
}
