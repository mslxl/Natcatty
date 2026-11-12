package plugin

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestHostIntegrationVocabularyStaysGeneric keeps the Host contribution and
// lifecycle surface free of database meaning. The scan covers identifiers and
// wire strings of the generic model files, not comments or test code.
func TestHostIntegrationVocabularyStaysGeneric(t *testing.T) {
	forbidden := []string{"database", "sql", "schema", "driver", "vendor",
		"workbench", "datadeck"}
	for _, file := range []string{"host.go", "contribution.go", "event.go"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, source, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		check := func(value string) {
			lower := strings.ToLower(value)
			for _, term := range forbidden {
				if strings.Contains(lower, term) {
					t.Errorf("%s: %q names %q", file, value, term)
				}
			}
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch value := node.(type) {
			case *ast.Ident:
				check(value.Name)
			case *ast.BasicLit:
				if value.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(value.Value)
				if err == nil {
					check(text)
				}
			}
			return true
		})
	}
}

func hostManifest() Manifest {
	manifest := validManifest()
	manifest.Permissions.Required = []string{string(PermissionViews)}
	manifest.Contributions.Views = []ViewContribution{{
		ID:         "detail",
		Title:      "Detail",
		Placements: []Placement{PlacementPane, PlacementAside},
		Context:    ViewContextHost,
	}}
	manifest.Contributions.HostActions = []HostAction{{
		ID: "open", Label: "Open", Command: "greet",
	}}
	manifest.Contributions.HostItems = []HostItem{{
		ID: "summary", LabelKey: "summary_label", View: "detail",
		Placement: PlacementAside,
	}}
	return manifest
}

func TestHostContributionsValidate(t *testing.T) {
	manifest := hostManifest()
	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	action := manifest.Contributions.HostActions[0]
	if action.ID != "open" || action.Label != "Open" || action.Command != "greet" {
		t.Fatalf("action = %+v", action)
	}
	item := manifest.Contributions.HostItems[0]
	if item.Placement.Effective() != PlacementAside {
		t.Fatalf("item placement = %q", item.Placement)
	}
	if Placement("").Effective() != PlacementPane {
		t.Fatalf("empty placement = %q, want the pane default", Placement("").Effective())
	}
}

func TestHostContributionsRejectBadTargets(t *testing.T) {
	tests := []struct {
		name  string
		field string
		edit  func(*Manifest)
	}{
		{"action bad id", "contributions.host_actions[0].id", func(m *Manifest) {
			m.Contributions.HostActions[0].ID = "Open"
		}},
		{"action missing label", "contributions.host_actions[0].label", func(m *Manifest) {
			m.Contributions.HostActions[0].Label = " "
		}},
		{"action both targets", "contributions.host_actions[0]", func(m *Manifest) {
			m.Contributions.HostActions[0].View = "detail"
		}},
		{"action no target", "contributions.host_actions[0]", func(m *Manifest) {
			m.Contributions.HostActions[0].Command = ""
		}},
		{"action unknown command", "contributions.host_actions[0].command", func(m *Manifest) {
			m.Contributions.HostActions[0].Command = "missing"
		}},
		{"action unknown view", "contributions.host_actions[0].view", func(m *Manifest) {
			m.Contributions.HostActions[0].Command = ""
			m.Contributions.HostActions[0].View = "missing"
		}},
		{"action global view", "contributions.host_actions[0].view", func(m *Manifest) {
			m.Contributions.Views[0].Context = ViewContextGlobal
			m.Contributions.Views[0].Placements = []Placement{PlacementPage}
			m.Contributions.HostActions[0].Command = ""
			m.Contributions.HostActions[0].View = "detail"
			m.Contributions.HostItems = nil
		}},
		{"action unknown placement", "contributions.host_actions[0].placement", func(m *Manifest) {
			m.Contributions.HostActions[0].Command = ""
			m.Contributions.HostActions[0].View = "detail"
			m.Contributions.HostActions[0].Placement = "floating"
		}},
		{"action page placement", "contributions.host_actions[0].placement", func(m *Manifest) {
			m.Contributions.HostActions[0].Command = ""
			m.Contributions.HostActions[0].View = "detail"
			m.Contributions.HostActions[0].Placement = PlacementPage
		}},
		{"action undeclared placement", "contributions.host_actions[0].placement", func(m *Manifest) {
			m.Contributions.HostActions[0].Command = ""
			m.Contributions.HostActions[0].View = "detail"
			m.Contributions.HostActions[0].Placement = PlacementWindow
		}},
		{"duplicate action", "contributions.host_actions[1].id", func(m *Manifest) {
			m.Contributions.HostActions = append(m.Contributions.HostActions,
				HostAction{ID: "open", Label: "Again", Command: "greet"})
		}},
		{"item bad id", "contributions.host_items[0].id", func(m *Manifest) {
			m.Contributions.HostItems[0].ID = "Summary"
		}},
		{"duplicate item", "contributions.host_items[1].id", func(m *Manifest) {
			m.Contributions.HostItems = append(m.Contributions.HostItems,
				HostItem{ID: "summary", Label: "Again", Command: "greet"})
		}},
		{"item without label", "contributions.host_items[0].label", func(m *Manifest) {
			m.Contributions.HostItems[0].LabelKey = ""
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := hostManifest()
			test.edit(&manifest)
			err := manifest.Validate()
			if err == nil {
				t.Fatal("Validate accepted an invalid host contribution")
			}
			var validation *ValidationError
			if !asValidationError(err, &validation) || validation.Field != test.field {
				t.Fatalf("error = %v, want field %q", err, test.field)
			}
		})
	}
}

func TestHostViewTargetsRequireTheViewsPermission(t *testing.T) {
	manifest := hostManifest()
	manifest.Permissions.Required = nil
	err := manifest.Validate()
	if err == nil || !strings.Contains(err.Error(), string(PermissionViews)) {
		t.Fatalf("error = %v, want the views permission", err)
	}
	// A command-only action has no View dependency.
	manifest.Contributions.HostItems = nil
	manifest.Contributions.Views = nil
	if err := manifest.Validate(); err != nil {
		t.Fatalf("command-only host action: %v", err)
	}
}

func TestHostContributionLimits(t *testing.T) {
	manifest := hostManifest()
	manifest.Contributions.HostActions = make([]HostAction, MaxHostActions+1)
	for i := range manifest.Contributions.HostActions {
		manifest.Contributions.HostActions[i] = HostAction{
			ID: "open" + strconv.Itoa(i), Label: "Open", Command: "greet",
		}
	}
	manifest.Contributions.HostItems = nil
	if err := manifest.Validate(); err == nil ||
		!strings.Contains(err.Error(), "at most") {
		t.Fatalf("error = %v, want an action limit", err)
	}

	manifest = hostManifest()
	manifest.Contributions.HostItems = make([]HostItem, MaxHostItems+1)
	for i := range manifest.Contributions.HostItems {
		manifest.Contributions.HostItems[i] = HostItem{
			ID: "item" + strconv.Itoa(i), Label: "Item", Command: "greet",
		}
	}
	manifest.Contributions.HostActions = nil
	if err := manifest.Validate(); err == nil ||
		!strings.Contains(err.Error(), "at most") {
		t.Fatalf("error = %v, want an item limit", err)
	}
}

func TestHostActionCommandRoundTrip(t *testing.T) {
	encoded := EncodeHostActionCommand(HostActionCommand{
		ActionID: "open", Command: "plugin.acme.hello.greet",
		HostID: "host-1", HostLabel: "Web", Item: true,
	})
	parsed, ok := ParseHostActionCommand(encoded)
	if !ok {
		t.Fatalf("ParseHostActionCommand(%q) refused", encoded)
	}
	if parsed.Kind != HostActionKind || parsed.ActionID != "open" ||
		parsed.Command != "plugin.acme.hello.greet" || parsed.HostID != "host-1" ||
		parsed.HostLabel != "Web" || !parsed.Item {
		t.Fatalf("parsed = %+v", parsed)
	}
	for _, bad := range []string{"", "hostaction:", "hostaction:!!!",
		EncodeHostActionCommand(HostActionCommand{Command: "x"})} {
		if _, ok := ParseHostActionCommand(bad); ok {
			t.Fatalf("ParseHostActionCommand(%q) accepted", bad)
		}
	}
}
