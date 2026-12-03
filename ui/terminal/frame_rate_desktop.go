//go:build !ios && !android

package terminal

import "github.com/egoist/mygo/ui"

// animationFrame asks for the next frame while the cursor animates. A
// desktop draws at its display's refresh rate, as smooth as the display can.
func animationFrame(p *ui.Painter) { p.AnimationFrame() }
