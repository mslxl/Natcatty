package appview

import "github.com/mslxl/natcatty/ui/terminal"

// FrameCache keeps the last live-screen replay and the terminal state it was
// built from. The Pane is rebuilt every frame, so without a cache a steady
// frame still parses the tail, and a resize re-parses it even when nothing
// changed.
//
// A cache belongs to one Pane (one Surface or screen); the cursor's blink
// start pointer changes as the cursor moves, so the cursor is part of the key
// only when the replay paints it.
type FrameCache struct {
	ok         bool
	term       *terminal.Terminal
	rev        uint64
	size       Size
	showCursor bool
	cursor     Cursor
	// stable says a later frame has already seen this revision and rebuilt
	// from it. The first frame after output builds the replay; the next one
	// builds it again so the flow's layout settles, and only then is the
	// replay served from the cache.
	stable bool
	// Theme is compared by value: callers build a fresh *terminal.Theme each
	// frame, so a pointer key would never hit.
	theme    terminal.Theme
	hasTheme bool
	frame    Frame
}

// Frame returns the replay for term at the given size and appearance,
// reusing the cached one when none of them changed since it was built.
func (c *FrameCache) Frame(term *terminal.Terminal, size Size, showCursor bool, cursor Cursor, theme *terminal.Theme) Frame {
	if c == nil || term == nil {
		return ScreenFrameWithCursorTheme(term, size, showCursor, cursor, theme)
	}
	rev := term.Revision()
	hasTheme := theme != nil
	themeSame := c.hasTheme == hasTheme && (!hasTheme || c.theme == *theme)
	sameState := c.ok && c.term == term && c.rev == rev && c.size == size &&
		c.showCursor == showCursor && themeSame && (!showCursor || c.cursor == cursor)
	if sameState && c.stable {
		return c.frame
	}
	f := ScreenFrameWithCursorTheme(term, size, showCursor, cursor, theme)
	c.ok, c.term, c.rev, c.size, c.showCursor, c.cursor, c.hasTheme, c.frame = true, term, rev, size, showCursor, cursor, hasTheme, f
	c.stable = sameState
	if hasTheme {
		c.theme = *theme
	} else {
		c.theme = terminal.Theme{}
	}
	return f
}
