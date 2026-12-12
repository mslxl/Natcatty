package vault

import (
	"regexp"
	"strings"
)

// Host icon modes follow the original Netcatty Host record so an imported
// Vault keeps the same automatic/manual selection.
const (
	DistroModeAuto       = "auto"
	DistroModeManual     = "manual"
	HostIconModeAuto     = "auto"
	HostIconModeCustom   = "custom"
	HostIconColorAuto    = "auto"
	HostIconColorManual  = "manual"
	defaultHostIconID    = "server"
	defaultHostIconColor = "blue"
)

// HostIconColor is one palette entry for a custom icon or a manual distro
// color.
type HostIconColor struct {
	ID  string
	Hex string
}

var hostIconIDs = []string{
	"server",
	"terminal",
	"database",
	"cloud",
	"router",
	"shield",
	"code",
	"box",
	"globe",
	"cpu",
	"hard-drive",
	"network",
	"wifi",
	"lock",
	"key",
	"monitor",
	"container",
	"activity",
	"zap",
	"server-cog",
}

var hostIconPalette = []HostIconColor{
	{"blue", "#2563EB"},
	{"green", "#16A34A"},
	{"red", "#DC2626"},
	{"amber", "#B45309"},
	{"purple", "#9333EA"},
	{"cyan", "#0891B2"},
	{"orange", "#EA580C"},
	{"slate", "#475569"},
	{"violet", "#7C3AED"},
	{"pink", "#DB2777"},
	{"rose", "#E11D48"},
	{"lime", "#65A30D"},
	{"teal", "#0D9488"},
	{"sky", "#0284C7"},
	{"indigo", "#4F46E5"},
	{"zinc", "#52525B"},
}

var hostIconDefaultColorIDs = map[string]string{
	"server":     "blue",
	"terminal":   "slate",
	"database":   "cyan",
	"cloud":      "sky",
	"router":     "orange",
	"shield":     "green",
	"code":       "violet",
	"box":        "amber",
	"globe":      "teal",
	"cpu":        "indigo",
	"hard-drive": "zinc",
	"network":    "lime",
	"wifi":       "purple",
	"lock":       "rose",
	"key":        "amber",
	"monitor":    "sky",
	"container":  "teal",
	"activity":   "red",
	"zap":        "orange",
	"server-cog": "slate",
}

var hostIconCustomColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// DefaultHostIconID is the custom icon a missing or invalid selection falls
// back to.
func DefaultHostIconID() string { return defaultHostIconID }

// DefaultHostIconColorID is the palette color a manual color starts from.
func DefaultHostIconColorID() string { return defaultHostIconColor }

// HostIconIDs returns the curated custom icons the picker offers.
func HostIconIDs() []string {
	return append([]string(nil), hostIconIDs...)
}

// ValidHostIconID reports whether id names a curated custom icon.
func ValidHostIconID(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, known := range hostIconIDs {
		if known == id {
			return true
		}
	}
	return false
}

// HostIconColors returns the manual color palette in display order.
func HostIconColors() []HostIconColor {
	return append([]HostIconColor(nil), hostIconPalette...)
}

// HostIconColorHex returns the palette hex for a color ID.
func HostIconColorHex(id string) (string, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, color := range hostIconPalette {
		if color.ID == id {
			return color.Hex, true
		}
	}
	return "", false
}

// HostIconDefaultColorHex returns the color a custom icon uses when the Host
// follows the icon's default color.
func HostIconDefaultColorHex(iconID string) string {
	if id, ok := hostIconDefaultColorIDs[strings.ToLower(strings.TrimSpace(iconID))]; ok {
		if hex, found := HostIconColorHex(id); found {
			return hex
		}
	}
	hex, _ := HostIconColorHex(defaultHostIconColor)
	return hex
}

// ValidHostIconCustomColor reports whether value is a six-digit hex color.
func ValidHostIconCustomColor(value string) bool {
	return hostIconCustomColor.MatchString(strings.TrimSpace(value))
}

// EffectiveDistro returns the logo the Host shows: the manual override when
// its source is manual, otherwise the detected value.
func (h Host) EffectiveDistro() string {
	detected := NormalizeDistro(h.Distro)
	if h.DistroMode == DistroModeManual {
		if manual := NormalizeDistro(h.ManualDistro); manual != "" {
			return manual
		}
	}
	return detected
}

// HostAvatarAppearance is the logo, custom icon, and color resolved for an
// avatar tile. An empty IconID means the distro logo; an empty ColorHex means
// the logo's own brand color.
type HostAvatarAppearance struct {
	Distro   string
	IconID   string
	ColorHex string
}

// AvatarAppearance resolves the Host's icon selection for every avatar
// surface.
func (h Host) AvatarAppearance() HostAvatarAppearance {
	appearance := HostAvatarAppearance{Distro: h.EffectiveDistro()}
	if h.IconMode == HostIconModeCustom && ValidHostIconID(h.IconID) {
		appearance.IconID = strings.ToLower(strings.TrimSpace(h.IconID))
	}
	manualColor := h.IconColorMode == HostIconColorManual ||
		(h.IconColorMode != HostIconColorAuto &&
			(ValidHostIconColorID(h.IconColor) || ValidHostIconCustomColor(h.IconColorCustom)))
	if manualColor {
		if ValidHostIconCustomColor(h.IconColorCustom) {
			appearance.ColorHex = strings.TrimSpace(h.IconColorCustom)
		} else if hex, ok := HostIconColorHex(h.IconColor); ok {
			appearance.ColorHex = hex
		}
	}
	if appearance.ColorHex == "" && appearance.IconID != "" {
		appearance.ColorHex = HostIconDefaultColorHex(appearance.IconID)
	}
	return appearance
}

// normalizeHostIconFields canonicalizes the icon selection shared by Host and
// Draft normalization.
func normalizeHostIconFields(distroMode, manualDistro, iconMode, iconID, colorMode, color, colorCustom string) (
	string, string, string, string, string, string, string,
) {
	distroMode = normalizeMode(distroMode, DistroModeAuto, DistroModeManual)
	manualDistro = NormalizeDistro(manualDistro)
	iconMode = normalizeMode(iconMode, HostIconModeAuto, HostIconModeCustom)
	iconID = strings.ToLower(strings.TrimSpace(iconID))
	if iconMode == HostIconModeCustom {
		if !ValidHostIconID(iconID) {
			iconMode = ""
			iconID = ""
		}
	} else {
		iconID = ""
	}
	colorMode = normalizeMode(colorMode, HostIconColorAuto, HostIconColorManual)
	color = strings.ToLower(strings.TrimSpace(color))
	colorCustom = strings.TrimSpace(colorCustom)
	if colorMode == "" && (ValidHostIconColorID(color) || ValidHostIconCustomColor(colorCustom)) {
		colorMode = HostIconColorManual
	}
	switch colorMode {
	case HostIconColorManual:
		switch {
		case ValidHostIconCustomColor(colorCustom):
			color = ""
		case ValidHostIconColorID(color):
			colorCustom = ""
		default:
			color = defaultHostIconColor
			colorCustom = ""
		}
	default:
		color = ""
		colorCustom = ""
	}
	if iconMode == "" && colorMode == HostIconColorManual {
		iconMode = HostIconModeAuto
	}
	return distroMode, manualDistro, iconMode, iconID, colorMode, color, colorCustom
}

// normalizeMode keeps only the recognized spellings of a two-value mode.
func normalizeMode(value, first, second string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case first:
		return first
	case second:
		return second
	default:
		return ""
	}
}

// ValidHostIconColorID reports whether id names a palette color.
func ValidHostIconColorID(id string) bool {
	_, ok := HostIconColorHex(id)
	return ok
}
