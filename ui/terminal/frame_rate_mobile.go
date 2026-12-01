//go:build ios || android

package terminal

import "github.com/egoist/mygo/ui"

// animationFrame asks for the next frame while the cursor animates. A phone
// draws 60 frames a second, which looks as smooth and saves power on its
// faster displays.
func animationFrame(p *ui.Painter) { p.AnimationFrameRate(60) }
