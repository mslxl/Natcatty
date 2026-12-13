package kit

import (
	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// NavRole picks a navigation column's recipe.
type NavRole int

const (
	// NavHome is the main window's sidebar: tall rows on a rounded fill.
	NavHome NavRole = iota
	// NavSettings is the Settings window's area list: compact rows, a
	// smaller glyph, and a fainter fill.
	NavSettings
)

// navRecipe is a NavRole's geometry.
type navRecipe struct {
	height, padX, padY, gap, glyph, radius, listGap float32
}

func navRecipeOf(c *ui.Context, role NavRole) navRecipe {
	if role == NavSettings {
		return navRecipe{padX: 12, padY: 8, gap: 8, glyph: M(c).Icon.Medium,
			radius: M(c).Radius.Control, listGap: 4}
	}
	return navRecipe{height: 36, padX: 12, gap: 12, glyph: M(c).Icon.Regular, radius: 8, listGap: 2}
}

// NavChrome is the width a NavItem of role adds around its label: its
// padding, its glyph, and the gap between them.
func NavChrome(c *ui.Context, role NavRole) float32 {
	if role == NavSettings && CurrentStyle().Native() {
		return 2*8 + navTile + 8
	}
	r := navRecipeOf(c, role)
	return 2*r.padX + r.glyph + r.gap
}

// NavList is the column NavItems of role stack in.
func NavList(c *ui.Context, role NavRole, items func()) {
	ui.Column(c).FillWidth().MinWidth(0).Gap(navRecipeOf(c, role).listGap).Children(items)
}

// NavItem is one entry of a navigation column: a glyph and a label, muted
// until it is hovered or is the visible page.
func NavItem(c *ui.Context, role NavRole, key, icon, label string, active bool) ui.Element {
	return NavItemWith(c, role, key, icon, label, active, TintNone)
}

// Tint names a color from the system palette that a NavSettings item's icon
// tile takes in the macOS style, as System Settings colors its panes.
type Tint int

const (
	// TintNone draws the bare glyph.
	TintNone Tint = iota
	TintPurple
	TintGraphite
	TintBlue
	TintIndigo
	TintTeal
	TintBrown
	TintGray
	TintRed
	TintCyan
	TintOrange
	TintGreen
)

// tintColors are the macOS system palette's colors for each Tint.
var tintColors = map[Tint]ui.Color{
	TintPurple:   ui.RGB(175, 82, 222),
	TintGraphite: ui.RGB(72, 72, 74),
	TintBlue:     ui.RGB(0, 122, 255),
	TintIndigo:   ui.RGB(88, 86, 214),
	TintTeal:     ui.RGB(48, 176, 199),
	TintBrown:    ui.RGB(162, 132, 94),
	TintGray:     ui.RGB(142, 142, 147),
	TintRed:      ui.RGB(255, 59, 48),
	TintCyan:     ui.RGB(50, 173, 230),
	TintOrange:   ui.RGB(255, 149, 0),
	TintGreen:    ui.RGB(52, 199, 89),
}

// navTile is the side of a NavSettings item's colored icon tile in the
// macOS style.
const navTile float32 = 22

// NavItemWith is a NavItem whose glyph the macOS style shows on a tile of
// tint, as System Settings' sidebar does; Classic ignores the tint.
func NavItemWith(c *ui.Context, role NavRole, key, icon, label string, active bool, tint Tint) ui.Element {
	return navItem(c, role, key, icon, label, "", active, tint)
}

// NavItemBadge is a NavItem that shows a trailing count badge when badge is
// non-empty, such as the count of running monitoring panels.
func NavItemBadge(c *ui.Context, role NavRole, key, icon, label, badge string, active bool) ui.Element {
	return navItem(c, role, key, icon, label, badge, active, TintNone)
}

func navItem(c *ui.Context, role NavRole, key, icon, label, badge string, active bool, tint Tint) ui.Element {
	if role == NavSettings && CurrentStyle().Native() {
		return tiledNavItem(c, key, icon, label, active, tint)
	}
	t := c.Theme()
	r := navRecipeOf(c, role)
	item := ui.ButtonBase(c.Key(key)).Label(label).FillWidth().MinWidth(0).Padding(r.padY, r.padX).
		Gap(r.gap).Radius(r.radius).Justify(ui.Start).AlignItems(ui.Center).TextColor(t.TextMuted)
	if r.height > 0 {
		item.Height(r.height)
	}
	strong, subtle := Strong(t), Subtle(t)
	// Over the macOS style's raised sidebar a row is shaded from the panel's
	// own fill rather than the page's.
	if role == NavSettings || CurrentStyle().Native() {
		strong, subtle = t.Text.Alpha(0.08), t.Text.Alpha(0.04)
		// A translucent shade would show the Wallpaper through a selected or
		// hovered row. Composite it over the raised sidebar fill, so the row
		// stays opaque and reads the same as it does with no Wallpaper.
		if role == NavHome && wallpaper.Active() {
			strong, subtle = strong.Over(Raised(t)), subtle.Over(Raised(t))
		}
	}
	switch {
	case active:
		item.Background(strong).TextColor(t.Text)
	case role == NavHome && item.Pressed():
		item.Background(strong).TextColor(t.Text)
	case item.Hovered() || item.Pressed():
		item.Background(subtle).TextColor(t.Text)
	}
	item.Children(func() {
		NavIcon(c, icon, r.glyph).Shrink(0)
		text := ui.Text(c, label).SingleLine().MinWidth(0)
		if role == NavSettings {
			text.FontSize(M(c).Font.Body).Shrink(1)
			return
		}
		text.Grow(1)
		if active {
			text.FontWeight(500)
		}
		if badge != "" {
			ui.Box(c).Padding(1, 6).Radius(M(c).Radius.Pill).
				Background(t.Accent.Alpha(0.14)).TextColor(t.Accent).Shrink(0).
				Children(func() {
					ui.Text(c, badge).FontSize(M(c).Font.Caption).FontWeight(600).NoWrap()
				})
		}
	})
	return item
}

// NavIcon draws a navigation entry's icon. A bundled Lucide name draws as the
// icon; any other string, such as a View Contribution's short display glyph,
// draws as text at the same size.
func NavIcon(c *ui.Context, name string, size float32) ui.Element {
	if icons.Has(name) {
		return IconSized(c, name, size)
	}
	return ui.Box(c).Size(size, size).Center().Children(func() {
		ui.Text(c, name).FontSize(size).SingleLine()
	})
}

// SidePanelHeader is a side tool's search field with the tool's actions at
// its end. actions may be nil. It reports whether the query changed.
func SidePanelHeader(c *ui.Context, query *string, placeholder string, actions func()) bool {
	changed := false
	ui.Row(c).FillWidth().Gap(4).Padding(8, 8, 4, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
		changed = ui.SearchField(c, query).Placeholder(placeholder).Label(placeholder).
			Grow(1).MinWidth(0).Changed()
		if actions != nil {
			actions()
		}
	})
	return changed
}

// SearchRole picks a SearchField's recipe.
type SearchRole int

const (
	// SearchSidebar is a column's search over its entries: a tall themed
	// input with the glyph and the clear button inset.
	SearchSidebar SearchRole = iota
	// SearchPalette is a command palette's query: the themed input alone.
	SearchPalette
	// SearchFilter is the compact field of a filter bar.
	SearchFilter
	// SearchPicker is a chooser's field above its list.
	SearchPicker
)

// SearchOptions configure a SearchField.
type SearchOptions struct {
	Role        SearchRole
	Placeholder string
	AutoFocus   bool
	// Clear names the clear button, which shows while ShowClear is set.
	// ClearKey keys it; OnClear runs on a click, and nil empties the query.
	Clear     string
	ClearKey  string
	ShowClear bool
	OnClear   func()
	// Trailing draws inside the field after the input, such as a tag.
	Trailing func()
}

// SearchField is a search input editing *query. It returns the input, so
// the caller adds its own keys (arrows, Enter, Escape) to it.
func SearchField(c *ui.Context, query *string, o SearchOptions) ui.Element {
	t := c.Theme()
	var input ui.Element
	field := func() {
		input = ui.TextInputBase(c, query)
		input.Placeholder(o.Placeholder).Label(o.Placeholder).Grow(1).MinWidth(0)
		if o.AutoFocus {
			input.AutoFocus()
		}
	}
	switch o.Role {
	case SearchPalette:
		input = ui.TextInput(c, query).Label(o.Placeholder).Placeholder(o.Placeholder).FillWidth()
		if o.AutoFocus {
			input.AutoFocus()
		}
		return input
	case SearchSidebar:
		ui.Row(c).FillWidth().Shrink(0).Height(36).Children(func() {
			input = ui.TextInput(c, query).Label(o.Placeholder).Placeholder(o.Placeholder).
				FillWidth().Height(36).FontSize(M(c).Font.Body).Padding(0, 32, 0, 32)
			if o.AutoFocus {
				input.AutoFocus()
			}
			ui.Box(c).Absolute().Left(10).Top(11).Size(14, 14).TextColor(t.TextMuted).Children(func() {
				IconSized(c, icons.Search, M(c).Icon.Medium)
			})
			if o.Clear != "" && o.ShowClear {
				clear := ui.ButtonBase(c.Key(o.ClearKey)).Label(o.Clear).
					Absolute().Right(6).Top(7).Size(22, 22).Radius(3).TextColor(t.TextMuted)
				if clear.Hovered() || clear.Pressed() {
					clear.Background(t.Text.Alpha(0.08)).TextColor(t.Text)
				}
				clear.Children(func() { IconSized(c, icons.X, M(c).Icon.Medium) })
				if clear.Clicked() {
					o.clear(query)
					c.Invalidate()
				}
			}
		})
	case SearchFilter:
		ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).
			Radius(5).Border(1, t.Border).Background(t.Surface).Children(func() {
			IconSized(c, icons.Search, M(c).Icon.Small).TextColor(t.TextMuted).Shrink(0)
			field()
			input.FontSize(M(c).Font.Footnote)
			if o.Clear != "" && o.ShowClear {
				clear := ui.ButtonBase(c.Key(o.ClearKey)).Label(o.Clear).Tooltip(o.Clear).
					Size(16, 16).Justify(ui.Center).AlignItems(ui.Center).TextColor(t.TextMuted)
				clear.Children(func() { IconSized(c, icons.X, M(c).Icon.Small) })
				if clear.Clicked() {
					o.clear(query)
				}
			}
			if o.Trailing != nil {
				o.Trailing()
			}
		})
	case SearchPicker:
		ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(8).AlignItems(ui.Center).
			Radius(M(c).Radius.Control).Border(1, t.Border).Background(t.Background).Children(func() {
			IconSized(c, icons.Search, M(c).Icon.Medium).TextColor(t.TextMuted).Shrink(0)
			field()
			input.FontSize(M(c).Font.Callout)
			if o.Trailing != nil {
				o.Trailing()
			}
		})
	}
	return input
}

func (o SearchOptions) clear(query *string) {
	if o.OnClear != nil {
		o.OnClear()
		return
	}
	*query = ""
}

// tiledNavItem is a macOS Settings sidebar row: the glyph white on a rounded
// tile of tint, and the label; the chosen row is filled with the accent.
func tiledNavItem(c *ui.Context, key, icon, label string, active bool, tint Tint) ui.Element {
	t := c.Theme()
	item := ui.ButtonBase(c.Key(key)).Label(label).FillWidth().MinWidth(0).Padding(5, 8).Gap(8).
		Radius(M(c).Radius.Control).Justify(ui.Start).AlignItems(ui.Center).TextColor(t.Text)
	switch {
	case active:
		item.Background(t.Accent).TextColor(t.AccentText)
	case item.Hovered() || item.Pressed():
		item.Background(t.Text.Alpha(0.06))
	}
	item.Children(func() {
		tile := ui.Box(c).Size(navTile, navTile).Radius(6).Center().Shrink(0)
		if color, ok := tintColors[tint]; ok {
			tile.Background(color).TextColor(ui.RGB(255, 255, 255))
		}
		tile.Children(func() { IconSized(c, icon, M(c).Icon.Small+1) })
		ui.Text(c, label).FontSize(M(c).Font.Body).SingleLine().MinWidth(0).Shrink(1)
	})
	return item
}
