// Package outputselection keeps command output selectable while the terminal
// input owns the keyboard.
package outputselection

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

type State struct {
	scope uint64
	root  ui.Handle
}

func (s *State) Clear() { s.scope = 0 }

// Frame reads the selection from MyGo's selectable containers while their
// element handles are valid, so terminal input can copy it between frames.
type Frame struct {
	State *State
	Color ui.Color
	scope uint64
	parts []ui.SelectedText
}

func (f *Frame) Text() string {
	if f == nil || f.scope != f.State.scope {
		return ""
	}
	var text strings.Builder
	for i, part := range f.parts {
		if i > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(string([]rune(part.Text)[part.Start:part.End]))
	}
	return text.String()
}

func (f *Frame) Clear() {
	if f != nil {
		f.State.Clear()
	}
}

type Scope struct {
	frame *Frame
	id    uint64
	parts map[uint64]ui.SelectedText
	read  bool
}

func (f *Frame) Track(root ui.Element) *Scope {
	if f == nil {
		return nil
	}
	s := &Scope{frame: f, id: root.ID()}
	root.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && (ev.Button == 0 || ev.Button == 1) {
			f.State.scope = s.id
		}
	})
	if f.State.scope == s.id {
		root.Bind(&f.State.root)
		f.scope, f.parts = s.id, root.SelectedTexts()
	}
	return s
}

func (s *Scope) Active() bool { return s != nil && s.frame.State.scope == s.id }

// Highlight uses the same selectable paragraph for hit testing and copying.
// The background is drawn independently because the shell keeps native text
// input active even while the user selects this output.
func (s *Scope) Highlight(c *ui.Context, e ui.Element, spans []ui.Span, font ui.Font, singleLine bool, rowHeight float32) {
	if !s.Active() {
		return
	}
	id, direction := e.ID(), c.Direction()
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		if !s.read {
			parts := c.Resolve(s.frame.State.root).SelectedTexts()
			s.frame.parts = parts
			s.parts = make(map[uint64]ui.SelectedText, len(parts))
			for _, part := range parts {
				s.parts[part.ID] = part
			}
			s.read = true
		}
		part, ok := s.parts[id]
		if !ok || part.Start == part.End {
			return
		}
		width := r.W
		if singleLine {
			width = 0
		}
		layout := ui.ShapeRichTextWith(spans, font, ui.TextShape{Width: width, Direction: direction})
		var units ui.TextInputRange
		for i, r := range []rune(part.Text)[:part.End] {
			size := 1
			if r > '\uFFFF' {
				size = 2
			}
			units.End += size
			if i < part.Start {
				units.Start += size
			}
		}
		var lines []ui.TextLine
		if rowHeight > 0 && r.H > rowHeight {
			lines = layout.Lines()
		}
		row := 0
		for _, rect := range layout.SelectionRects(units) {
			if rowHeight > 0 {
				for row+1 < len(lines) && lines[row+1].Rect.Y <= rect.Y {
					row++
				}
				rect.Y = float32(row) * rowHeight
				rect.H = rowHeight
			}
			rect.X += r.X
			rect.Y += r.Y
			rect.W = min(rect.W, r.X+r.W-rect.X)
			rect.H = min(rect.H, r.Y+r.H-rect.Y)
			if rect.W > 0 && rect.H > 0 {
				p.Fill(rect, s.frame.Color, 0)
			}
		}
	})
}
