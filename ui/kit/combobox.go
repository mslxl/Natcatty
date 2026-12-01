package kit

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/icons"
)

// ComboBoxField creates an editable field editing *value, which offers the
// options in a drop-down as the user types or clicks its chevron. Unlike
// ui.Combobox, which only keeps a listed option, text outside the options
// survives the field losing focus, so a new value such as a Host Group path
// can still be typed. Callers key the context when the field's position can
// move between frames.
func ComboBoxField(c *ui.Context, value *string, placeholder string, options []string) ui.Element {
	t := c.Theme()
	var box ui.ComboboxParts
	field := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Space(1.5)).
		Padding(t.Space(1.5), t.Space(2.5)).Radius(t.Radius).
		Background(t.Surface).Border(1, t.Border).Children(func() {
		box = ui.ComboboxBase(c, value)
		box.Input.Grow(1).MinWidth(0).Placeholder(placeholder)
		arrow := IconSized(c, icons.ChevronDown, M(c).Icon.Small).TextColor(t.TextMuted)
		arrow.OnClick(func() {
			box.SetOpen(!box.Open())
			box.Input.Focus()
		})
	})
	box.Popup(func(panel ui.Element) {
		panel.Padding(4).Background(t.Background).Border(1, t.Border).Radius(t.Radius)
		for _, option := range comboBoxOptions(options, *value, box.Filtering()) {
			item := box.Item(option).Padding(6, 10)
			switch {
			case item.Highlighted():
				item.Background(t.Accent).TextColor(t.AccentText)
			case option == *value:
				item.Background(t.Surface)
			}
			item.Children(func() { ui.Text(c, option) })
		}
	})
	if chosen, ok := box.Chosen(); ok {
		*value = chosen
	}
	return field
}

// comboBoxOptions returns the options a combobox offers for query: all of
// them until the user types, then those containing the query, those starting
// with it first, as MyGo's combobox filters its own options.
func comboBoxOptions(options []string, query string, filtering bool) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if !filtering || q == "" {
		return options
	}
	var starts, contains []string
	for _, option := range options {
		switch lower := strings.ToLower(option); {
		case strings.HasPrefix(lower, q):
			starts = append(starts, option)
		case strings.Contains(lower, q):
			contains = append(contains, option)
		}
	}
	return append(starts, contains...)
}
