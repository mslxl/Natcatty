package kit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestComboBoxFieldChoosesAndKeepsATypedValue covers both halves of the
// field: the drop-down chooses a listed option, and a value outside the
// options, such as a new Host Group path, survives the field losing focus.
// ui.Combobox would discard the second, which is why this field is built on
// the base combobox.
func TestComboBoxFieldChoosesAndKeepsATypedValue(t *testing.T) {
	group, other := "", ""
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Form(c, func() {
			ui.Field(c, "Group", func() {
				ComboBoxField(c, &group, "prod/web", []string{"prod", "staging"})
			})
			ui.Field(c, "Other", func() { ui.TextInput(c, &other) })
		})
	}, 420, 160)

	// Down on the focused field opens every option.
	if err := tt.Click("Group"); err != nil {
		t.Fatalf("focus Group: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	for _, option := range []string{"prod", "staging"} {
		if !tt.HasText(option) {
			t.Fatalf("the drop-down does not offer %q; texts %q", option, tt.Texts())
		}
	}
	if err := tt.Click("staging"); err != nil {
		t.Fatalf("choose staging: %v", err)
	}
	tt.Frame()
	if group != "staging" {
		t.Fatalf("group = %q after choosing staging, want %q", group, "staging")
	}

	// A path outside the options survives focus moving away.
	if err := tt.Click("Group"); err != nil {
		t.Fatalf("refocus Group: %v", err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("prod/db")
	tt.Frame()
	if err := tt.Click("Other"); err != nil {
		t.Fatalf("focus Other: %v", err)
	}
	tt.Frame()
	if group != "prod/db" {
		t.Fatalf("group = %q after typing a new path, want %q", group, "prod/db")
	}
}
