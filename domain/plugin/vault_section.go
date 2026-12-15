package plugin

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxVaultSections bounds the sidebar metadata one package may contribute.
	MaxVaultSections = 16
	// DefaultVaultSectionOrder places sections without an explicit order after
	// the built-in Vault pages.
	DefaultVaultSectionOrder = 800
)

var vaultSectionIconPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// VaultSection is navigation metadata for one of the same manifest's Views.
// It does not add a placement or grant access by itself.
type VaultSection struct {
	ID       string `toml:"id"`
	View     string `toml:"view"`
	Title    string `toml:"title"`
	TitleKey string `toml:"title_key"`
	Icon     string `toml:"icon"`
	Order    int    `toml:"order"`
}

// QualifiedVaultSectionID keeps plugin sections in their own identity
// namespace even when a local id equals a View id.
func QualifiedVaultSectionID(pluginID, id string) string {
	return "plugin." + pluginID + "." + id
}

// EffectiveOrder applies the documented default for an omitted order.
func (s VaultSection) EffectiveOrder() int {
	if s.Order == 0 {
		return DefaultVaultSectionOrder
	}
	return s.Order
}

func (c Contributions) validateVaultSections(permissions Permissions) error {
	if len(c.VaultSections) > MaxVaultSections {
		return invalid("contributions.vault_sections",
			"at most %d sections are allowed", MaxVaultSections)
	}
	views := make(map[string]ViewContribution, len(c.Views))
	for _, view := range c.Views {
		views[view.ID] = view
	}
	sections := make(map[string]bool, len(c.VaultSections))
	backed := make(map[string]bool, len(c.VaultSections))
	for index, section := range c.VaultSections {
		field := "contributions.vault_sections[" + strconv.Itoa(index) + "]"
		if !commandIDPattern.MatchString(section.ID) {
			return invalid(field+".id", "%q %s", section.ID, commandIDErrorText)
		}
		if sections[section.ID] {
			return invalid(field+".id", "duplicate section %q", section.ID)
		}
		sections[section.ID] = true
		view, ok := views[section.View]
		if !ok {
			return invalid(field+".view", "%q is not a declared view", section.View)
		}
		if backed[section.View] {
			return invalid(field+".view", "view %q already backs another section", section.View)
		}
		backed[section.View] = true
		if len(view.Placements) != 1 || !view.Allows(PlacementPage) {
			return invalid(field+".view",
				"view %q must declare exactly the page placement", section.View)
		}
		if view.Instances.Effective() != InstanceSingleton {
			return invalid(field+".view",
				"view %q must be singleton", section.View)
		}
		if view.Context.Effective() != ViewContextGlobal {
			return invalid(field+".view",
				"view %q must use the global context", section.View)
		}
		if view.Home.Icon != "" || view.Home.Order != 0 || view.Home.LabelKey != "" {
			return invalid(field+".view",
				"view %q cannot also declare home navigation", section.View)
		}
		if strings.TrimSpace(section.Title) == "" && section.TitleKey == "" {
			return invalid(field+".title", "is required unless title_key is set")
		}
		if utf8.RuneCountInString(section.Title) > 128 {
			return invalid(field+".title", "must be at most 128 characters")
		}
		if err := validateMessageKey(field+".title_key", section.TitleKey); err != nil {
			return err
		}
		if section.Icon != "" && !vaultSectionIconPattern.MatchString(section.Icon) {
			return invalid(field+".icon",
				"%q must be a lowercase host icon name of at most 64 characters", section.Icon)
		}
	}
	if len(c.VaultSections) > 0 && !permissions.Declares(PermissionViews) {
		return invalid("permissions",
			"vault_sections requires the %q permission", PermissionViews)
	}
	return nil
}

// ValidateVaultSection is kept small for hosts that validate descriptors read
// from an approval record without reconstructing a full manifest.
func ValidateVaultSection(section VaultSection) error {
	if !commandIDPattern.MatchString(section.ID) {
		return invalid("id", "%q %s", section.ID, commandIDErrorText)
	}
	if !commandIDPattern.MatchString(section.View) {
		return invalid("view", "%q %s", section.View, commandIDErrorText)
	}
	if strings.TrimSpace(section.Title) == "" && section.TitleKey == "" {
		return invalid("title", "is required unless title_key is set")
	}
	if err := validateMessageKey("title_key", section.TitleKey); err != nil {
		return err
	}
	if section.Icon != "" && !vaultSectionIconPattern.MatchString(section.Icon) {
		return invalid("icon", "%q must be a lowercase host icon name of at most 64 characters",
			section.Icon)
	}
	return nil
}

// VaultSectionStatus is host-derived and never supplied by a package.
type VaultSectionStatus string

const (
	VaultSectionActive      VaultSectionStatus = "active"
	VaultSectionDisabled    VaultSectionStatus = "disabled"
	VaultSectionUnavailable VaultSectionStatus = "unavailable"
)

// VaultSectionEntry is one host catalog row. The qualified id is stable in the
// navigation namespace, while ViewID uses the ordinary View namespace.
type VaultSectionEntry struct {
	ID        string
	PluginID  string
	SectionID string
	ViewID    string
	Title     string
	TitleKey  string
	Icon      string
	Order     int
	Status    VaultSectionStatus
	Reason    string
}

// EffectiveTitle resolves the fallback when a package catalog is unavailable.
func (e VaultSectionEntry) EffectiveTitle(resolve func(key, fallback string) string) string {
	if e.TitleKey != "" && resolve != nil {
		return resolve(e.TitleKey, e.Title)
	}
	return e.Title
}

func (e VaultSectionEntry) String() string {
	return fmt.Sprintf("%s (%s)", e.ID, e.Status)
}
