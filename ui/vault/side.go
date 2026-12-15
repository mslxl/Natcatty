package vault

import (
	"strings"

	"github.com/egoist/mygo/ui"

	domainvault "github.com/mslxl/natcatty/domain/vault"
	"github.com/mslxl/natcatty/ui/icons"
	"github.com/mslxl/natcatty/ui/kit"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/vault/section"
	vaultstate "github.com/mslxl/natcatty/ui/vault/state"
)

// SidePanels are the Scripts tool of a Session's side panel. It reads the
// Vault state the Vault pages use, keeping only its own search so the pages
// and the panel never fight over a filter.
type SidePanels struct {
	state *vaultstate.State
	// open shows a Vault page for what the panel leaves to it: creating and
	// editing Snippets.
	open func(section.Section)

	scriptSearch string
	runScroll    ui.ScrollState
}

// NewSidePanels returns the side panel's Vault tools over s. open shows a
// Vault page in the main window.
func NewSidePanels(s *vaultstate.State, open func(section.Section)) *SidePanels {
	return &SidePanels{state: s, open: open}
}

func (p *SidePanels) openPage(page section.Section) {
	if p.open != nil {
		p.open(page)
	}
}

// Scripts is the side panel's Snippet library, as the original's Scripts
// tool: the Vault's Snippets by package, and a click runs one in the focused
// Session. A Snippet with variables asks for them first.
func (p *SidePanels) Scripts() func(*ui.Context) {
	return func(c *ui.Context) {
		m := locales.In(c.Locale())
		t := c.Theme()
		s := p.state
		ui.Column(c).Fill().MinWidth(0).Children(func() {
			if form := s.SnippetRunForm(); form != nil && form.Destination == vaultstate.SnippetDestinationActive {
				ui.Column(c).Fill().MinWidth(0).Padding(12).Gap(8).Children(func() {
					snippetRunEditor(c, s, m, t, &p.runScroll)
				})
				return
			}
			if kit.SidePanelHeader(c, &p.scriptSearch, m.SidePanelSearchScripts(), func() {
				if kit.IconButton(c, icons.Plus, m.VaultSnippetNew()).Clicked() {
					s.BeginCreateSnippet()
					p.openPage(section.Snippets)
				}
			}) {
				c.Invalidate()
			}
			if s.SnippetRunProblem() != vaultstate.ProblemNone {
				ui.Box(c).FillWidth().Padding(0, 8, 4, 8).Children(func() {
					kit.Notice(c, icons.TriangleAlert, t.Danger, sideRunProblem(m, s), func() {
						if kit.IconButton(c, icons.X, m.SidePanelDismiss()).Clicked() {
							s.CancelSnippetRun()
						}
					})
				})
			}
			snippets := p.matchingSnippets()
			if len(snippets) == 0 {
				text := m.VaultSnippetEmpty()
				if strings.TrimSpace(p.scriptSearch) != "" {
					text = m.SidePanelNoMatches()
				}
				kit.EmptyState(c, icons.Zap, text, "", nil)
				return
			}
			ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(0, 8, 8, 8).Gap(2).Children(func() {
					pkg := "\x00"
					for _, snippet := range snippets {
						if snippet.Package != pkg {
							pkg = snippet.Package
							if pkg != "" {
								kit.SectionHeader(c, kit.SectionGroup, icons.Folder, pkg, "")
							}
						}
						p.scriptRow(c, m, t, snippet)
					}
				})
			})
		})
	}
}

// matchingSnippets are the Snippets whose label, command, package, or tags
// contain the search, packaged ones first by package, as the library lists
// them.
func (p *SidePanels) matchingSnippets() []domainvault.Snippet {
	query := strings.ToLower(strings.TrimSpace(p.scriptSearch))
	var packaged, root []domainvault.Snippet
	for _, snippet := range p.state.Snippets() {
		if query != "" && !strings.Contains(strings.ToLower(snippet.Label+"\n"+snippet.Command+"\n"+
			snippet.Package+"\n"+strings.Join(snippet.Tags, " ")), query) {
			continue
		}
		if snippet.Package == "" {
			root = append(root, snippet)
		} else {
			packaged = append(packaged, snippet)
		}
	}
	// A stable sort by package keeps each package's own order.
	for i := 1; i < len(packaged); i++ {
		for j := i; j > 0 && packaged[j].Package < packaged[j-1].Package; j-- {
			packaged[j], packaged[j-1] = packaged[j-1], packaged[j]
		}
	}
	return append(packaged, root...)
}

func (p *SidePanels) scriptRow(c *ui.Context, m locales.Messages, t *ui.Theme, snippet domainvault.Snippet) {
	c.Key("side-snippet-" + snippet.ID)
	row := ui.ButtonBase(c).Label(snippet.Label).Tooltip(m.SidePanelRunSnippet()).FillWidth().
		Padding(6, 8).Gap(8).Radius(kit.M(c).Radius.Control).AlignItems(ui.Center)
	hovered := row.Hovered()
	if hovered {
		row.Background(kit.Subtle(t))
	}
	row.Children(func() {
		ui.Box(c).Size(26, 26).Radius(kit.M(c).Radius.Control).Background(t.Accent.Alpha(0.12)).Center().TextColor(t.Accent).Shrink(0).
			Children(func() { ui.Icon(c, icons.Lucide(icons.Zap)).Size(13, 13) })
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, snippet.Label).FontSize(kit.M(c).Font.Callout).FontWeight(500).SingleLine()
			ui.Text(c, firstLine(snippet.Command)).FontSize(kit.M(c).Font.Caption).TextColor(t.TextMuted).SingleLine()
		})
		if hovered {
			kit.IconSized(c, icons.Play, kit.M(c).Icon.Medium).TextColor(t.Accent)
		}
	})
	if row.Clicked() {
		p.state.BeginSnippetRun(snippet.ID, vaultstate.SnippetDestinationActive)
		c.Invalidate()
	}
}

// sideRunProblem is why the last run from the panel did not reach the
// Session.
func sideRunProblem(m locales.Messages, s *vaultstate.State) string {
	if text := problemText(m, s.SnippetRunProblem()); text != "" {
		return text
	}
	return m.VaultSnippetProblemRun()
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if line, _, found := strings.Cut(text, "\n"); found {
		return line + " …"
	}
	return text
}
