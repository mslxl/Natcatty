package plugin

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Host contributions bind a declared host action or Host child to one Host.
// They are data-only records: the host renders the label, icon, and enabled
// state and routes the command or View target without interpreting the Host.

// Limits keep an accidental paste from flooding the Host surface.
const (
	// MaxHostActions is the number of toolbar/context actions one manifest
	// may declare.
	MaxHostActions = 64
	// MaxHostItems is the number of children one Host may show for a plugin.
	MaxHostItems = 64
	// MaxHostIconRunes bounds an action or item icon name.
	MaxHostIconRunes = 64
)

// HostAction is one toolbar or context action bound to a Host. Exactly one of
// Command and View names the target.
type HostAction struct {
	ID       string `toml:"id"`
	Label    string `toml:"label"`
	LabelKey string `toml:"label_key"`
	Icon     string `toml:"icon"`
	// Enabled is the initial enabled state. A missing value means enabled.
	Enabled *bool `toml:"enabled"`
	// Command is a manifest-local command id.
	Command string `toml:"command"`
	// View is a manifest-local View id. The View must declare the host
	// context; Placement is where it opens and defaults to pane.
	View      string    `toml:"view"`
	Placement Placement `toml:"placement"`
}

// HostItem is one data-only child under a Host in the Hosts tree. Exactly one
// of Command and View names the target.
type HostItem struct {
	ID       string `toml:"id"`
	Label    string `toml:"label"`
	LabelKey string `toml:"label_key"`
	Icon     string `toml:"icon"`
	// Enabled is the initial enabled state. A missing value means enabled.
	Enabled *bool `toml:"enabled"`
	// Command is a manifest-local command id.
	Command string `toml:"command"`
	// View is a manifest-local View id. The View must declare the host
	// context; Placement is where it opens and defaults to pane.
	View      string    `toml:"view"`
	Placement Placement `toml:"placement"`
}

// QualifiedHostContributionID returns the host-wide identity of a manifest-local
// Host action or item. Two plugins may declare the same local id, and the Host
// surface keys its children by this identity.
func QualifiedHostContributionID(pluginID, localID string) string {
	return "plugin." + pluginID + ".host." + localID
}

// hostTarget is the shared shape of an action and an item.
type hostTarget struct {
	label    string
	labelKey string
	icon     string
	command  string
	view     string
}

func (a HostAction) target() hostTarget {
	return hostTarget{label: a.Label, labelKey: a.LabelKey, icon: a.Icon,
		command: a.Command, view: a.View}
}

func (i HostItem) target() hostTarget {
	return hostTarget{label: i.Label, labelKey: i.LabelKey, icon: i.Icon,
		command: i.Command, view: i.View}
}

// validateHostTarget checks the fields an action and an item share. views maps
// a manifest-local View id to its declaration; commands is the declared
// command set. An unknown target is rejected here, before activation.
func validateHostTarget(field string, target hostTarget, commands map[string]bool,
	views map[string]ViewContribution) error {
	if err := validateMessageKey(field+".label_key", target.labelKey); err != nil {
		return err
	}
	if strings.TrimSpace(target.label) == "" && target.labelKey == "" {
		return invalid(field+".label", "is required unless label_key is set")
	}
	if target.icon != "" {
		if utf8.RuneCountInString(target.icon) > MaxHostIconRunes {
			return invalid(field+".icon", "must be at most %d characters", MaxHostIconRunes)
		}
		for _, r := range target.icon {
			if r == 0 || unicode.IsControl(r) {
				return invalid(field+".icon", "must not contain control characters")
			}
		}
	}
	switch {
	case target.command == "" && target.view == "":
		return invalid(field, "requires a command or view target")
	case target.command != "" && target.view != "":
		return invalid(field, "must declare exactly one of command and view")
	}
	if target.command != "" {
		if !commands[target.command] {
			return invalid(field+".command", "%q is not a declared command", target.command)
		}
		return nil
	}
	view, ok := views[target.view]
	if !ok {
		return invalid(field+".view", "%q is not a declared view", target.view)
	}
	if view.Context != ViewContextHost {
		return invalid(field+".view",
			"%q must declare the %q context", target.view, ViewContextHost)
	}
	return nil
}

func (c Contributions) validateHostContributions(commands map[string]bool,
	permissions Permissions) error {
	if len(c.HostActions) > MaxHostActions {
		return invalid("contributions.host_actions",
			"at most %d actions are allowed", MaxHostActions)
	}
	if len(c.HostItems) > MaxHostItems {
		return invalid("contributions.host_items",
			"at most %d items are allowed", MaxHostItems)
	}
	views := make(map[string]ViewContribution, len(c.Views))
	for _, view := range c.Views {
		views[view.ID] = view
	}
	actions := make(map[string]bool, len(c.HostActions))
	for i, action := range c.HostActions {
		field := "contributions.host_actions[" + strconv.Itoa(i) + "]"
		if !commandIDPattern.MatchString(action.ID) {
			return invalid(field+".id", "%q %s", action.ID, commandIDErrorText)
		}
		if actions[action.ID] {
			return invalid(field+".id", "duplicate action %q", action.ID)
		}
		actions[action.ID] = true
		if err := validateHostTarget(field, action.target(), commands, views); err != nil {
			return err
		}
		if action.View != "" {
			if err := validateHostViewPlacement(field, "host action", action.View,
				action.Placement, views[action.View], permissions); err != nil {
				return err
			}
		}
	}
	items := make(map[string]bool, len(c.HostItems))
	for i, item := range c.HostItems {
		field := "contributions.host_items[" + strconv.Itoa(i) + "]"
		if !commandIDPattern.MatchString(item.ID) {
			return invalid(field+".id", "%q %s", item.ID, commandIDErrorText)
		}
		if items[item.ID] {
			return invalid(field+".id", "duplicate item %q", item.ID)
		}
		items[item.ID] = true
		if err := validateHostTarget(field, item.target(), commands, views); err != nil {
			return err
		}
		if item.View != "" {
			if err := validateHostViewPlacement(field, "host item", item.View,
				item.Placement, views[item.View], permissions); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateHostViewPlacement checks the placement and permission requirements
// shared by Host actions and Host children. The target View is already known
// and declares the host context.
func validateHostViewPlacement(field, kind, viewID string, placement Placement,
	view ViewContribution, permissions Permissions) error {
	placement = placement.Effective()
	if !placement.Valid() {
		return invalid(field+".placement", "unknown placement %q", placement)
	}
	if placement == PlacementPage {
		return invalid(field+".placement",
			"the page placement requires the %q context", ViewContextGlobal)
	}
	if !view.Allows(placement) {
		return invalid(field+".placement",
			"%q does not declare the %q placement", viewID, placement)
	}
	if !permissions.Declares(PermissionViews) {
		return invalid("permissions",
			"a %s with a view target requires the %q permission", kind, PermissionViews)
	}
	return nil
}

// Effective returns the placement the host opens a View target in. An empty
// placement means pane.
func (p Placement) Effective() Placement {
	if p == "" {
		return PlacementPane
	}
	return p
}

// HostActionCommand is the reserved dispatch payload of a host action or item
// that targets a command. The host sends it as hostaction:<base64url JSON> so
// the guest can recover the Host and route to the declared command. It never
// carries credentials or any record field beyond the display label.
type HostActionCommand struct {
	Kind      string `json:"kind"`
	ActionID  string `json:"action_id"`
	Command   string `json:"command"`
	HostID    string `json:"host_id"`
	HostLabel string `json:"host_label"`
	// Item distinguishes a Hosts-tree child from a toolbar/context action.
	Item bool `json:"item,omitempty"`
}

// HostActionKind is the kind value of every HostActionCommand.
const HostActionKind = "host_action"

const hostActionCommandPrefix = "hostaction:"

// EncodeHostActionCommand returns the reserved dispatch command.
func EncodeHostActionCommand(request HostActionCommand) string {
	request.Kind = HostActionKind
	raw, err := json.Marshal(request)
	if err != nil {
		return hostActionCommandPrefix
	}
	return hostActionCommandPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// ParseHostActionCommand decodes a reserved dispatch command.
func ParseHostActionCommand(command string) (HostActionCommand, bool) {
	raw, ok := strings.CutPrefix(command, hostActionCommandPrefix)
	if !ok || raw == "" {
		return HostActionCommand{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return HostActionCommand{}, false
	}
	var request HostActionCommand
	if err := json.Unmarshal(data, &request); err != nil {
		return HostActionCommand{}, false
	}
	if request.Kind != HostActionKind || request.Command == "" || request.HostID == "" {
		return HostActionCommand{}, false
	}
	return request, true
}
