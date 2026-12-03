package terminal

import (
	stdcolor "image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// animTheme is a light theme whose cursor is pure red, so a test can tell the
// cursor from every other pixel, and whose text under it is pure blue.
func animTheme() *Theme {
	th := LightTheme()
	th.Cursor = ui.RGB(255, 0, 0)
	th.CursorText = ui.RGB(0, 0, 255)
	return th
}

func isRed(c stdcolor.RGBA) bool  { return c.R > 200 && c.G < 80 && c.B < 80 }
func isBlue(c stdcolor.RGBA) bool { return c.B > 150 && c.R < 100 && c.G < 100 }

// redBand returns the columns of the red cursor on row across the image.
func redBand(tt *ui.Tester, v *view, row int) (min, max int, ok bool) {
	img := tt.Image()
	y := v.oy + row*v.cellH + v.cellH/2
	min = -1
	for x := 0; x < img.Bounds().Dx(); x++ {
		if isRed(img.RGBAAt(x, y)) {
			if min < 0 {
				min = x
			}
			max = x
		}
	}
	return min, max, min >= 0
}

// redColumnInRow returns a column of the row that has a red pixel anywhere
// in the row's cells, or -1.
func redColumnInRow(tt *ui.Tester, v *view, row int) int {
	img := tt.Image()
	y0 := v.oy + row*v.cellH
	for x := 0; x < img.Bounds().Dx(); x++ {
		for y := y0; y < y0+v.cellH; y++ {
			if isRed(img.RGBAAt(x, y)) {
				return x
			}
		}
	}
	return -1
}

// redRows returns the rows of red pixels at column x within row.
func redRows(tt *ui.Tester, v *view, row, x int) (min, max int, ok bool) {
	img := tt.Image()
	y0 := v.oy + row*v.cellH
	min = -1
	for y := y0; y < y0+v.cellH; y++ {
		if isRed(img.RGBAAt(x, y)) {
			if min < 0 {
				min = y
			}
			max = y
		}
	}
	return min, max, min >= 0
}

// A moving cursor's band advances across the frames and lands on its target
// cell, and the view asks for frames only while it moves.
func TestCursorAnimationMovesAndSettles(t *testing.T) {
	loadLib(t)
	term, err := New(Options{
		Conn:            newPipe(),
		Theme:           animTheme(),
		Cursor:          CursorBlock,
		NoBlink:         true,
		CursorAnimation: CursorAnimation{Enabled: true, Length: 150 * time.Millisecond, TrailSize: 1.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 500, 200)
	term.Feed([]byte("hello"))
	tt.Frame()
	v := term.v
	if v.scale == 0 {
		t.Fatal("the terminal did not lay out")
	}
	startMin, _, ok := redBand(tt, v, 0)
	if !ok {
		t.Fatal("no cursor drawn at rest")
	}
	if want := v.ox + 5*v.cellW; absInt(startMin-want) > 3 {
		t.Fatalf("cursor starts at x %d, want its cell at %d", startMin, want)
	}
	if tt.FramePending() {
		t.Fatal("a cursor at rest asked for frames")
	}

	// Move the cursor twelve cells right, off-screen from its old cell.
	term.Feed([]byte("\x1b[1;16H"))
	tt.Frame()
	if !tt.FramePending() {
		t.Fatal("the moving cursor asked for no frames")
	}
	tt.Advance(50 * time.Millisecond)
	midMin, _, ok := redBand(tt, v, 0)
	if !ok {
		t.Fatal("no cursor drawn mid-move")
	}
	if midMin <= startMin {
		t.Errorf("the cursor's leading edge did not advance: %d, then %d", startMin, midMin)
	}
	tt.Advance(time.Second)
	if tt.FramePending() {
		t.Error("the settled cursor still asks for frames")
	}
	endMin, endMax, ok := redBand(tt, v, 0)
	if !ok {
		t.Fatal("no cursor drawn at the target")
	}
	if want := v.ox + 15*v.cellW; absInt(endMin-want) > 3 {
		t.Errorf("cursor settles at x %d, want its target cell at %d", endMin, want)
	}
	if want := v.ox + 16*v.cellW; absInt(endMax+1-want) > 3 {
		t.Errorf("cursor's right edge ends at %d, want %d", endMax+1, want)
	}
}

// A block cursor at rest recolors the text under it again once it settles.
func TestCursorAnimationAtRestRecolorsText(t *testing.T) {
	loadLib(t)
	term, err := New(Options{
		Conn:            newPipe(),
		Theme:           animTheme(),
		Cursor:          CursorBlock,
		NoBlink:         true,
		CursorAnimation: CursorAnimation{Enabled: true, Length: 150 * time.Millisecond, TrailSize: 1.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 400, 200)
	term.Feed([]byte("abc"))
	tt.Frame()
	// Put the cursor back over the first letter.
	term.Feed([]byte("\x1b[1;1H"))
	tt.Frame()
	tt.Advance(time.Second)
	if tt.FramePending() {
		t.Fatal("the settled cursor still asks for frames")
	}
	v := term.v
	img := tt.Image()
	y0 := v.oy
	blue, red := false, false
	for y := y0; y < y0+v.cellH; y++ {
		for x := v.ox; x < v.ox+v.cellW; x++ {
			c := img.RGBAAt(x, y)
			blue = blue || isBlue(c)
			red = red || isRed(c)
		}
	}
	if !red {
		t.Error("the block cursor did not paint its cell")
	}
	if !blue {
		t.Error("the text under the resting block cursor kept its own color")
	}
}

// Bar and underline cursors keep their thickness while moving and at rest.
func TestCursorAnimationBarAndUnderlineSize(t *testing.T) {
	loadLib(t)
	for _, tc := range []struct {
		name  string
		style CursorStyle
	}{
		{"bar", CursorBar},
		{"underline", CursorUnderline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term, err := New(Options{
				Conn:            newPipe(),
				Theme:           animTheme(),
				Cursor:          tc.style,
				NoBlink:         true,
				CursorAnimation: CursorAnimation{Enabled: true, Length: 150 * time.Millisecond, TrailSize: 1.0},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 500, 200)
			tt.Frame()
			v := term.v
			thick := int(math.Round(float64(1.5 * v.scale)))
			thick = max(thick, 1)
			measure := func(label string) {
				t.Helper()
				if tc.style == CursorBar {
					min, max, ok := redBand(tt, v, 0)
					if !ok {
						t.Fatalf("%s: no bar drawn", label)
					}
					if got := max - min + 1; got != thick {
						t.Errorf("%s: bar is %d px wide, want %d", label, got, thick)
					}
					return
				}
				x := redColumnInRow(tt, v, 0)
				if x < 0 {
					t.Fatalf("%s: no underline drawn", label)
				}
				min, max, ok := redRows(tt, v, 0, x)
				if !ok {
					t.Fatalf("%s: no underline drawn", label)
				}
				if got := max - min + 1; got != thick {
					t.Errorf("%s: underline is %d px high, want %d", label, got, thick)
				}
				if want := v.oy + v.cellH; max+1 != want {
					t.Errorf("%s: underline's bottom is %d, want %d", label, max+1, want)
				}
			}
			measure("at rest")
			term.Feed([]byte("\x1b[1;11H"))
			tt.Frame()
			measure("moving")
			tt.Advance(time.Second)
			measure("settled")
		})
	}
}

// With animation off and the cursor steady, no frame is ever asked for.
func TestCursorAnimationDisabledNoFrames(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), Theme: animTheme(), NoBlink: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 400, 200)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("a steady cursor with animation off asked for frames")
	}
	term.Feed([]byte("\x1b[1;40H"))
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("a moved cursor with animation off asked for frames")
	}
	tt.Advance(time.Second)
	if tt.FramePending() {
		t.Fatal("a still cursor with animation off asked for frames")
	}
}

// A cursor a program hides or scrolls away reappears in its cell: the hidden
// frames snapped it to the origin, and the first shown frame snaps it back
// without gliding in or asking for frames.
func TestCursorAnimationReshownInPlace(t *testing.T) {
	loadLib(t)
	term, err := New(Options{
		Conn:            newPipe(),
		Theme:           animTheme(),
		Cursor:          CursorBlock,
		NoBlink:         true,
		CursorAnimation: CursorAnimation{Enabled: true, Length: 150 * time.Millisecond, TrailSize: 1.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 500, 200)
	term.Feed([]byte("hello"))
	tt.Frame()
	v := term.v
	want := v.ox + 5*v.cellW

	term.Feed([]byte("\x1b[?25l"))
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if tt.FramePending() {
		t.Fatal("a hidden cursor asked for frames")
	}
	if _, _, ok := redBand(tt, v, 0); ok {
		t.Fatal("a hidden cursor still drew")
	}

	term.Feed([]byte("\x1b[?25h"))
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("a reshown cursor asked for frames")
	}
	min, _, ok := redBand(tt, v, 0)
	if !ok {
		t.Fatal("a reshown cursor did not draw")
	}
	if absInt(min-want) > 3 {
		t.Errorf("the reshown cursor starts at x %d, want its cell at %d (it glided in)", min, want)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
