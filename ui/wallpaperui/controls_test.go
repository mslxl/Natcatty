package wallpaperui

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/mslxl/natcatty/domain/model"
	domainpreferences "github.com/mslxl/natcatty/domain/preferences"
	"github.com/mslxl/natcatty/ui/locales"
	"github.com/mslxl/natcatty/ui/wallpaper"
)

// fakeWallpaperController is the shared controls' seam: it serves one view
// model and applies every edit to it, as the app runtime writes the changed
// block to preferences.
type fakeWallpaperController struct {
	view       wallpaper.ViewModel
	edits      int
	chosen     int
	cleared    int
	override   bool
	usedGlobal int
}

func (f *fakeWallpaperController) View(wallpaper.Target) wallpaper.ViewModel {
	return f.view
}

func (f *fakeWallpaperController) Set(_ wallpaper.Target, edit func(*domainpreferences.Wallpaper)) {
	f.edits++
	edit(&f.view.Block)
}

func (f *fakeWallpaperController) Choose(wallpaper.Target) { f.chosen++ }

func (f *fakeWallpaperController) ClearImage(wallpaper.Target) { f.cleared++ }

func (f *fakeWallpaperController) HasOverride(model.HostID) bool { return f.override }

func (f *fakeWallpaperController) UseGlobalDefault(wallpaper.Target) {
	f.override = false
	f.usedGlobal++
}

// readyWallpaperView is a still with the default display settings.
func readyWallpaperView() wallpaper.ViewModel {
	return wallpaper.ViewModel{
		Block: domainpreferences.Wallpaper{
			File: "wallpaper.png", Opacity: domainpreferences.DefaultWallpaperOpacity,
			Fill:   domainpreferences.WallpaperFillScale,
			Anchor: domainpreferences.WallpaperAnchorCenter,
		},
		State: wallpaper.StateOK,
	}
}

// newControlsHarness renders the controls alone, as the Settings section and
// the later override surfaces embed them.
func newControlsHarness(t *testing.T, ctl wallpaper.Controller, opts Options) *ui.Tester {
	t.Helper()
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(16).Gap(12).Children(func() {
			Controls(c, ctl, opts)
		})
	}, 720, 900)
	tester.SetLocale("en")
	return tester
}

// TestControlsNameTheirAccessibleSettings checks the names and roles the
// controls expose: the labelled opacity slider reading its percentage, the
// two named radio groups, the flip toggles, and the described thumbnail.
func TestControlsNameTheirAccessibleSettings(t *testing.T) {
	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{Aspect: func() float64 { return 1.5 }})
	m := locales.In("en")

	slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity())
	if !ok {
		t.Fatal("the opacity slider has no accessible name")
	}
	if !slider.Focusable {
		t.Error("the opacity slider is not focusable")
	}
	if slider.Value != m.SettingsWallpaperOpacityValue("15") {
		t.Fatalf("slider value = %q, want the announced 15%%", slider.Value)
	}
	if slider.Min != 0 || slider.Max != 1 || math.Abs(slider.Now-0.15) > 1e-6 {
		t.Fatalf("slider range = %.2f..%.2f at %.2f", slider.Min, slider.Max, slider.Now)
	}

	if _, ok := tester.AccessByRole(ui.RoleRadioGroup, m.SettingsWallpaperFill()); !ok {
		t.Error("the Fill radios have no group name")
	}
	scale, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperFillScale())
	if !ok || !scale.Checked {
		t.Errorf("Scale radio = %+v, %v", scale, ok)
	}
	for _, name := range []string{m.SettingsWallpaperFillPlain(), m.SettingsWallpaperFillTile()} {
		if _, ok := tester.AccessByRole(ui.RoleRadio, name); !ok {
			t.Errorf("the %q fill radio has no accessible name", name)
		}
	}

	if _, ok := tester.AccessByRole(ui.RoleRadioGroup, m.SettingsWallpaperAnchor()); !ok {
		t.Error("the anchor grid has no group name")
	}
	anchors := []string{
		m.SettingsWallpaperAnchorTopLeft(), m.SettingsWallpaperAnchorTop(), m.SettingsWallpaperAnchorTopRight(),
		m.SettingsWallpaperAnchorLeft(), m.SettingsWallpaperAnchorCenter(), m.SettingsWallpaperAnchorRight(),
		m.SettingsWallpaperAnchorBottomLeft(), m.SettingsWallpaperAnchorBottom(), m.SettingsWallpaperAnchorBottomRight(),
	}
	for _, name := range anchors {
		radio, ok := tester.AccessByRole(ui.RoleRadio, name)
		if !ok {
			t.Fatalf("the %q anchor radio has no accessible name", name)
		}
		if radio.Checked != (name == m.SettingsWallpaperAnchorCenter()) {
			t.Errorf("anchor %q checked = %v", name, radio.Checked)
		}
	}

	for _, name := range []string{m.SettingsWallpaperFlipHorizontal(), m.SettingsWallpaperFlipVertical()} {
		flip, ok := tester.AccessByRole(ui.RoleCheckBox, name)
		if !ok || flip.Checked {
			t.Errorf("flip %q = %+v, %v", name, flip, ok)
		}
	}

	description := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(), m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("15"))
	preview, ok := tester.AccessByRole(ui.RoleButton, description)
	if !ok {
		t.Fatalf("the thumbnail is not described as %q", description)
	}
	if math.Abs(float64(preview.Bounds.W)-240) > 1 || math.Abs(float64(preview.Bounds.H)-160) > 1 {
		t.Fatalf("thumbnail = %v, want the 1.5 aspect at 160 high", preview.Bounds)
	}
}

// TestOpacitySliderEditsAtDrawTime clicks and keys the slider; each change is
// one edit of the block's two-decimal opacity, and the percentage text and
// announced value follow it.
func TestOpacitySliderEditsAtDrawTime(t *testing.T) {
	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{})
	m := locales.In("en")

	slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity())
	if !ok {
		t.Fatal("the opacity slider has no accessible name")
	}
	tester.ClickAt(slider.Bounds.X+slider.Bounds.W/2, slider.Bounds.Y+slider.Bounds.H/2)
	if ctl.edits != 1 {
		t.Fatalf("the click made %d edits", ctl.edits)
	}
	if got := ctl.view.Block.Opacity; math.Abs(got-0.5) > 0.05 {
		t.Fatalf("clicking the middle set opacity %.2f", got)
	}
	percent := strconv.Itoa(int(math.Round(ctl.view.Block.Opacity * 100)))
	if !tester.HasText(m.SettingsWallpaperOpacityValue(percent)) {
		t.Fatalf("the frame does not show %s%%", percent)
	}
	if slider, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity()); !ok ||
		slider.Value != m.SettingsWallpaperOpacityValue(percent) {
		t.Fatalf("the slider reads %q after the click", slider.Value)
	}

	// The slider is one Tab stop and the arrows move it.
	if !tester.Focused(m.SettingsWallpaperOpacity()) {
		t.Fatal("clicking the opacity slider did not focus it")
	}
	before := ctl.view.Block.Opacity
	tester.Key(0, ui.KeyRight)
	if ctl.edits != 2 || ctl.view.Block.Opacity != math.Round((before+0.01)*100)/100 {
		t.Fatalf("Right: %d edits, opacity %.2f from %.2f", ctl.edits, ctl.view.Block.Opacity, before)
	}
}

// TestFillAndAnchorRadiosEditTheBlock clicks a fill, then moves the anchor
// grid with the arrows from the chosen Center.
func TestFillAndAnchorRadiosEditTheBlock(t *testing.T) {
	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{})
	m := locales.In("en")

	if err := tester.Click(m.SettingsWallpaperFillPlain()); err != nil {
		t.Fatal(err)
	}
	if ctl.edits != 1 || ctl.view.Block.Fill != domainpreferences.WallpaperFillPlain {
		t.Fatalf("Plain fill: %d edits, fill %q", ctl.edits, ctl.view.Block.Fill)
	}
	if radio, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperFillPlain()); !ok || !radio.Checked {
		t.Fatalf("Plain radio = %+v, %v", radio, ok)
	}

	// Enter the group at the chosen Center, then Right and Down choose the
	// next radios in reading order: Right, then Bottom left.
	if err := tester.Click(m.SettingsWallpaperAnchorCenter()); err != nil {
		t.Fatal(err)
	}
	if !tester.Focused(m.SettingsWallpaperAnchorCenter()) {
		t.Fatal("clicking the chosen anchor did not focus the radio group")
	}
	tester.Key(0, ui.KeyRight)
	if ctl.view.Block.Anchor != domainpreferences.WallpaperAnchorRight {
		t.Fatalf("Right chose anchor %d", ctl.view.Block.Anchor)
	}
	tester.Key(0, ui.KeyDown)
	if ctl.view.Block.Anchor != domainpreferences.WallpaperAnchorBottomLeft {
		t.Fatalf("Down chose anchor %d", ctl.view.Block.Anchor)
	}
	if radio, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperAnchorBottomLeft()); !ok || !radio.Checked {
		t.Fatalf("Bottom left radio = %+v, %v", radio, ok)
	}
}

// TestTileDisablesTheAnchorGrid proves the pattern's origin rule: Tile
// disables the anchor choices while the flips stay editable.
func TestTileDisablesTheAnchorGrid(t *testing.T) {
	view := readyWallpaperView()
	view.Block.Fill = domainpreferences.WallpaperFillTile
	ctl := &fakeWallpaperController{view: view}
	tester := newControlsHarness(t, ctl, Options{})
	m := locales.In("en")

	if _, ok := tester.AccessByRole(ui.RoleRadioGroup, m.SettingsWallpaperAnchor()); !ok {
		t.Fatal("the Tile anchor group is missing")
	}
	radio, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperAnchorTopLeft())
	if !ok || !radio.Disabled {
		t.Fatalf("the Tile anchor radio = %+v, %v, want disabled", radio, ok)
	}
	tester.ClickAt(radio.Bounds.X+radio.Bounds.W/2, radio.Bounds.Y+radio.Bounds.H/2)
	if ctl.edits != 0 {
		t.Fatalf("a disabled anchor made %d edits", ctl.edits)
	}

	// The flips stay editable with Tile.
	flip, ok := tester.AccessByRole(ui.RoleCheckBox, m.SettingsWallpaperFlipHorizontal())
	if !ok || flip.Disabled {
		t.Fatalf("the Tile flip = %+v, %v, want enabled", flip, ok)
	}
	if err := tester.Click(m.SettingsWallpaperFlipHorizontal()); err != nil {
		t.Fatal(err)
	}
	if !ctl.view.Block.FlipH || ctl.edits != 1 {
		t.Fatalf("Tile flip: %d edits, block %+v", ctl.edits, ctl.view.Block)
	}

	// Scale enables the anchors again.
	ctl.view.Block.Fill = domainpreferences.WallpaperFillScale
	tester.Frame()
	if radio, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperAnchorTopLeft()); !ok || radio.Disabled {
		t.Fatalf("the Scale anchor radio = %+v, %v, want enabled", radio, ok)
	}
}

// TestProblemMessagesNameEachFailure checks the inline import and load reasons,
// including the animated budget a cap rejection reports.
func TestProblemMessagesNameEachFailure(t *testing.T) {
	m := locales.In("en")
	tooLarge := m.SettingsWallpaperTooManyPixels()
	cases := []struct {
		problem wallpaper.Problem
		want    string
	}{
		{wallpaper.ProblemTooLarge, m.SettingsWallpaperTooLarge()},
		{wallpaper.ProblemTooManyPixels, tooLarge},
		{wallpaper.ProblemDimension, tooLarge},
		{wallpaper.ProblemAnimationBudget, m.SettingsWallpaperAnimationBudget()},
		{wallpaper.ProblemVideoBudget, m.SettingsWallpaperVideoBudget()},
		{wallpaper.ProblemVideoUnsupported, m.SettingsWallpaperVideoUnsupported()},
		{wallpaper.ProblemVideoOnPhone, m.SettingsWallpaperVideoOnPhone()},
		{wallpaper.ProblemUnsupported, m.SettingsWallpaperUnsupported()},
		{wallpaper.ProblemCorrupt, m.SettingsWallpaperCorrupt()},
		{wallpaper.ProblemRead, m.SettingsWallpaperRead()},
		{wallpaper.ProblemMissing, m.SettingsWallpaperMissing()},
		{wallpaper.ProblemSave, m.SettingsWallpaperSave()},
		{wallpaper.Problem("unknown"), m.SettingsWallpaperCorrupt()},
	}
	for _, c := range cases {
		if got := ProblemMessage(m, c.problem); got != c.want {
			t.Errorf("ProblemMessage(%q) = %q, want %q", c.problem, got, c.want)
		}
	}
}

// TestAnimatedRefusesTileAndShowsThePosterBadge covers the animated rules: a
// stored Tile draws as Scale, the Tile radio is disabled with its reason, the
// stored value is untouched, the anchor grid stays enabled, and the thumbnail
// draws the poster with the Animated pill.
func TestAnimatedRefusesTileAndShowsThePosterBadge(t *testing.T) {
	view := readyWallpaperView()
	view.Block.File = "wallpaper.gif"
	view.Block.Fill = domainpreferences.WallpaperFillTile
	view.Block.Opacity = 1
	view.Kind = wallpaper.MediaAnimated
	view.Preview = solidBitmap(2, 2, color.RGBA{R: 220, A: 255})
	ctl := &fakeWallpaperController{view: view}
	tester := newControlsHarness(t, ctl, Options{Aspect: func() float64 { return 1.5 }})
	m := locales.In("en")

	tile, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperFillTile())
	if !ok || !tile.Disabled {
		t.Fatalf("the animated Tile radio = %+v, %v, want disabled", tile, ok)
	}
	scale, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperFillScale())
	if !ok || !scale.Checked {
		t.Fatalf("the animated fill radios = %+v, %v, want Scale checked", scale, ok)
	}
	tester.ClickAt(tile.Bounds.X+tile.Bounds.W/2, tile.Bounds.Y+tile.Bounds.H/2)
	if ctl.edits != 0 || ctl.view.Block.Fill != domainpreferences.WallpaperFillTile {
		t.Fatalf("a refused Tile: %d edits, stored fill %q", ctl.edits, ctl.view.Block.Fill)
	}
	if !tester.HasText(m.SettingsWallpaperTileAnimated()) {
		t.Error("the disabled Tile has no reason")
	}

	// Scale, not Tile, keeps the anchor choices usable.
	if radio, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperAnchorTopLeft()); !ok || radio.Disabled {
		t.Fatalf("the animated anchor radio = %+v, %v, want enabled", radio, ok)
	}

	if !tester.HasText(m.SettingsWallpaperAnimated()) {
		t.Error("the thumbnail has no Animated badge")
	}
	description := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(), m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("100"))
	preview, ok := tester.AccessByRole(ui.RoleButton, description)
	if !ok {
		t.Fatalf("the animated thumbnail is not described as %q", description)
	}
	// The poster is drawn through the Scale path: no PreviewTile exists, so a
	// Tile draw would have left only the theme base.
	want := color.RGBA{R: 220, A: 255}
	if got := tester.Image().RGBAAt(int(preview.Bounds.X+preview.Bounds.W/2), int(preview.Bounds.Y+preview.Bounds.H/2)); got != want {
		t.Fatalf("the animated thumbnail center = %v, want the poster's %v", got, want)
	}
}

// TestVideoRefusesTileAndShowsTheBadge covers a video's thumbnail and fill
// rules: there is no preview frame, so the thumbnail is the base plus a Video
// badge, and Tile is disabled.
func TestVideoRefusesTileAndShowsTheBadge(t *testing.T) {
	view := readyWallpaperView()
	view.Block.File = "wallpaper.mp4"
	view.Block.Fill = domainpreferences.WallpaperFillTile
	view.Kind = wallpaper.MediaVideo
	ctl := &fakeWallpaperController{view: view}
	tester := newControlsHarness(t, ctl, Options{Aspect: func() float64 { return 1.5 }})
	m := locales.In("en")

	tile, ok := tester.AccessByRole(ui.RoleRadio, m.SettingsWallpaperFillTile())
	if !ok || !tile.Disabled {
		t.Fatalf("the video Tile radio = %+v, %v, want disabled", tile, ok)
	}
	if _, ok := tester.Find(m.SettingsWallpaperVideo()); !ok {
		t.Error("the thumbnail has no Video badge")
	}
	if _, ok := tester.Find(m.SettingsWallpaperAnimated()); ok {
		t.Error("a video thumbnail shows the animated badge")
	}
	if _, ok := tester.Find(m.SettingsWallpaperTileVideo()); !ok {
		t.Error("the disabled Tile has no video reason")
	}
	if _, ok := tester.Find(m.SettingsWallpaperTileAnimated()); ok {
		t.Error("a video uses the animated Tile reason")
	}
}

// TestFlipCheckboxesEditTheBlock toggles each axis on and off.
func TestFlipCheckboxesEditTheBlock(t *testing.T) {
	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{})
	m := locales.In("en")

	if err := tester.Click(m.SettingsWallpaperFlipHorizontal()); err != nil {
		t.Fatal(err)
	}
	if !ctl.view.Block.FlipH || ctl.edits != 1 {
		t.Fatalf("Flip horizontal: %d edits, block %+v", ctl.edits, ctl.view.Block)
	}
	if err := tester.Click(m.SettingsWallpaperFlipVertical()); err != nil {
		t.Fatal(err)
	}
	if !ctl.view.Block.FlipV || ctl.edits != 2 {
		t.Fatalf("Flip vertical: %d edits, block %+v", ctl.edits, ctl.view.Block)
	}
	if err := tester.Click(m.SettingsWallpaperFlipHorizontal()); err != nil {
		t.Fatal(err)
	}
	if ctl.view.Block.FlipH || ctl.edits != 3 {
		t.Fatalf("unchecking: %d edits, block %+v", ctl.edits, ctl.view.Block)
	}
}

// TestThumbnailComposesThePreview checks the thumbnail draws the media for
// real: the still at its opacity, then the precomposed tile pattern.
func TestThumbnailComposesThePreview(t *testing.T) {
	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{Aspect: func() float64 { return 1.5 }})
	m := locales.In("en")
	description := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(), m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("15"))
	preview, ok := tester.AccessByRole(ui.RoleButton, description)
	if !ok {
		t.Fatal("the thumbnail button is missing")
	}
	center := func() color.RGBA {
		return tester.Image().RGBAAt(int(preview.Bounds.X+preview.Bounds.W/2), int(preview.Bounds.Y+preview.Bounds.H/2))
	}
	background := center()

	// The still at full opacity fills the thumbnail.
	ctl.view.Block.Opacity = 1
	ctl.view.Preview = solidBitmap(2, 2, color.RGBA{R: 220, G: 20, B: 20, A: 255})
	tester.Frame()
	red := color.RGBA{R: 220, G: 20, B: 20, A: 255}
	if got := center(); got != red {
		t.Fatalf("full-opacity thumbnail pixel = %v, want %v", got, red)
	}

	// Half opacity blends the image over the theme's base.
	ctl.view.Block.Opacity = 0.5
	tester.Frame()
	got := center()
	between := func(base, image, v uint8) bool {
		lo, hi := min(base, image), max(base, image)
		return v >= lo && v <= hi
	}
	if got == background || got == red ||
		!between(background.R, red.R, got.R) || !between(background.G, red.G, got.G) ||
		!between(background.B, red.B, got.B) {
		t.Fatalf("half-opacity thumbnail pixel = %v, want between %v and %v", got, background, red)
	}

	// Tile draws the pattern the runtime precomposed for the thumbnail's
	// device size; the controls ask for the size they draw at.
	wantW, wantH := int(math.Round(float64(preview.Bounds.W))), int(math.Round(float64(preview.Bounds.H)))
	var gotW, gotH int
	ctl.view.Block.Fill = domainpreferences.WallpaperFillTile
	ctl.view.Block.Opacity = 1
	ctl.view.PreviewTile = func(deviceW, deviceH int, scale float32) *ui.Bitmap {
		gotW, gotH = deviceW, deviceH
		pattern := image.NewRGBA(image.Rect(0, 0, deviceW, deviceH))
		for y := 0; y < deviceH; y++ {
			for x := 0; x < deviceW; x++ {
				pattern.SetRGBA(x, y, color.RGBA{R: 220, G: 20, B: 20, A: 255})
				if x >= deviceW/2 {
					pattern.SetRGBA(x, y, color.RGBA{R: 20, G: 20, B: 220, A: 255})
				}
			}
		}
		return ui.NewBitmap(pattern)
	}
	tester.Frame()
	if gotW != wantW || gotH != wantH {
		t.Fatalf("thumbnail tile = %dx%d, want %dx%d", gotW, gotH, wantW, wantH)
	}
	tileDescription := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillTile(), m.SettingsWallpaperAnchorCenter(), m.SettingsWallpaperOpacityValue("100"))
	if _, ok := tester.AccessByRole(ui.RoleButton, tileDescription); !ok {
		t.Fatalf("the tiled thumbnail is not described as %q", tileDescription)
	}
	image := tester.Image()
	left := image.RGBAAt(int(preview.Bounds.X+preview.Bounds.W/4), int(preview.Bounds.Y+preview.Bounds.H/2))
	right := image.RGBAAt(int(preview.Bounds.X+preview.Bounds.W*3/4), int(preview.Bounds.Y+preview.Bounds.H/2))
	if left != red {
		t.Fatalf("tile left pixel = %v, want %v", left, red)
	}
	if right != (color.RGBA{R: 20, G: 20, B: 220, A: 255}) {
		t.Fatalf("tile right pixel = %v", right)
	}
}

// TestThumbnailPlaceholdersAndActions covers the empty, importing, missing,
// and failed states and the picker and clear actions.
func TestThumbnailPlaceholdersAndActions(t *testing.T) {
	m := locales.In("en")

	// No image: the thumbnail opens the picker.
	ctl := &fakeWallpaperController{view: wallpaper.ViewModel{Block: readyWallpaperView().Block}}
	ctl.view.Block.File = ""
	tester := newControlsHarness(t, ctl, Options{})
	empty, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperNoImage())
	if !ok {
		t.Fatalf("the empty thumbnail is not named %q", m.SettingsWallpaperNoImage())
	}
	tester.ClickAt(empty.Bounds.X+empty.Bounds.W/2, empty.Bounds.Y+empty.Bounds.H/2)
	if ctl.chosen != 1 {
		t.Fatalf("clicking the empty thumbnail made %d picker calls", ctl.chosen)
	}
	if err := tester.Click(m.SettingsWallpaperChoose()); err != nil {
		t.Fatal(err)
	}
	if ctl.chosen != 2 {
		t.Fatalf("the choose button made %d picker calls", ctl.chosen)
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperClear()); ok {
		t.Error("the empty state shows a Clear button")
	}

	// Importing: the picker is disabled and the empty thumbnail does not open
	// it, so a double import cannot start.
	ctl = &fakeWallpaperController{view: wallpaper.ViewModel{State: wallpaper.StateImporting}}
	tester = newControlsHarness(t, ctl, Options{})
	choose, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperChoose())
	if !ok || !choose.Disabled {
		t.Fatalf("the importing choose button = %+v, %v", choose, ok)
	}
	if empty, ok := tester.AccessByRole(ui.RoleButton, m.SettingsWallpaperNoImage()); ok {
		tester.ClickAt(empty.Bounds.X+empty.Bounds.W/2, empty.Bounds.Y+empty.Bounds.H/2)
	}
	if ctl.chosen != 0 {
		t.Fatalf("the importing state made %d picker calls", ctl.chosen)
	}
	if !tester.HasText(m.SettingsWallpaperImporting()) {
		t.Error("the importing state does not say so")
	}

	// A set image can be cleared, and its preview also reopens the picker, so
	// replacing an image never depends on finding the button.
	ctl = &fakeWallpaperController{view: readyWallpaperView()}
	tester = newControlsHarness(t, ctl, Options{})
	if err := tester.Click(m.SettingsWallpaperClear()); err != nil {
		t.Fatal(err)
	}
	if ctl.cleared != 1 {
		t.Fatalf("Clear made %d calls", ctl.cleared)
	}
	setDescription := m.SettingsWallpaperPreview(
		m.SettingsWallpaperFillScale(), m.SettingsWallpaperAnchorCenter(),
		m.SettingsWallpaperOpacityValue("15"))
	set, ok := tester.AccessByRole(ui.RoleButton, setDescription)
	if !ok {
		t.Fatalf("the set thumbnail is not described as %q", setDescription)
	}
	tester.ClickAt(set.Bounds.X+set.Bounds.W/2, set.Bounds.Y+set.Bounds.H/2)
	if ctl.chosen != 1 {
		t.Fatalf("clicking the set thumbnail made %d picker calls", ctl.chosen)
	}

	// Importing: the set thumbnail does not start a second import.
	ctl = &fakeWallpaperController{view: readyWallpaperView()}
	ctl.view.State = wallpaper.StateImporting
	tester = newControlsHarness(t, ctl, Options{})
	if set, ok := tester.AccessByRole(ui.RoleButton, setDescription); ok {
		tester.ClickAt(set.Bounds.X+set.Bounds.W/2, set.Bounds.Y+set.Bounds.H/2)
	} else {
		t.Fatalf("the importing thumbnail is not described as %q", setDescription)
	}
	if ctl.chosen != 0 {
		t.Fatalf("the importing set thumbnail made %d picker calls", ctl.chosen)
	}

	// A set image whose still is still decoding says so instead of showing an
	// empty well.
	ctl = &fakeWallpaperController{view: readyWallpaperView()}
	tester = newControlsHarness(t, ctl, Options{})
	if !tester.HasText(m.SettingsWallpaperLoading()) {
		t.Error("the decoding state does not say it is loading")
	}

	// Missing and failed media show their placeholders instead of a preview.
	for _, state := range []wallpaper.State{wallpaper.StateMissing, wallpaper.StateFailed} {
		view := readyWallpaperView()
		view.State = state
		view.Preview = solidBitmap(2, 2, color.RGBA{A: 255})
		ctl = &fakeWallpaperController{view: view}
		tester = newControlsHarness(t, ctl, Options{})
		text, role := m.SettingsWallpaperMissing(), ui.RoleButton
		if state == wallpaper.StateFailed {
			text = m.SettingsWallpaperFailed()
		}
		if _, ok := tester.AccessByRole(role, text); !ok {
			t.Errorf("state %d: the thumbnail is not named %q", state, text)
		}
		if !tester.HasText(text) {
			t.Errorf("state %d: the frame does not show %q", state, text)
		}
	}
}

// TestControlsSpeakTheLocale checks the controls take every name from the
// locale catalog, so each shipped language is fully translated.
func TestControlsSpeakTheLocale(t *testing.T) {
	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{})
	m := locales.In("zh-CN")
	tester.SetLocale("zh-CN")

	if _, ok := tester.AccessByRole(ui.RoleSlider, m.SettingsWallpaperOpacity()); !ok {
		t.Errorf("the opacity slider is not named %q", m.SettingsWallpaperOpacity())
	}
	for _, name := range []string{
		m.SettingsWallpaperOpacity(), m.SettingsWallpaperFill(), m.SettingsWallpaperAnchor(),
		m.SettingsWallpaperFlipHorizontal(), m.SettingsWallpaperFlipVertical(),
		m.SettingsWallpaperAnchorTopLeft(), m.SettingsWallpaperAnchorCenter(), m.SettingsWallpaperAnchorBottomRight(),
	} {
		if !tester.HasText(name) {
			t.Errorf("the frame does not show %q", name)
		}
	}
}

// TestOverrideTargetAddsTheGlobalDefaultAffordances checks the one part of
// the controls that a Host target adds: the global-default note before the
// first edit, and the button back to it afterwards. The app-wide target draws
// neither.
func TestOverrideTargetAddsTheGlobalDefaultAffordances(t *testing.T) {
	m := locales.In("en")
	target := wallpaper.Target{Host: "host-1"}

	ctl := &fakeWallpaperController{view: readyWallpaperView()}
	tester := newControlsHarness(t, ctl, Options{Target: target})
	tester.Frame()
	if !tester.HasText(m.SettingsWallpaperUsingGlobal()) {
		t.Fatal("a Host without an override does not say it uses the global default")
	}
	if tester.HasText(m.SettingsWallpaperUseGlobal()) {
		t.Fatal("a Host without an override offers Use Global Default")
	}

	// Once the Host has its own block, the button removes it through the
	// shared controller.
	ctl.override = true
	tester.Frame()
	if tester.HasText(m.SettingsWallpaperUsingGlobal()) {
		t.Fatal("a Host with an override still says it uses the global default")
	}
	if err := tester.Click(m.SettingsWallpaperUseGlobal()); err != nil {
		t.Fatalf("Use Global Default: %v", err)
	}
	if ctl.usedGlobal != 1 || ctl.override {
		t.Fatalf("Use Global Default: %d calls, override %v", ctl.usedGlobal, ctl.override)
	}
	tester.Frame()
	if !tester.HasText(m.SettingsWallpaperUsingGlobal()) {
		t.Fatal("the controls did not return to the global-default note")
	}

	// The app-wide target never shows either override affordance.
	global := &fakeWallpaperController{view: readyWallpaperView()}
	globalTester := newControlsHarness(t, global, Options{})
	globalTester.Frame()
	if globalTester.HasText(m.SettingsWallpaperUsingGlobal()) ||
		globalTester.HasText(m.SettingsWallpaperUseGlobal()) {
		t.Fatal("the app-wide controls show a Host override affordance")
	}
}

// solidBitmap is a preview bitmap of one color.
func solidBitmap(width, height int, c color.RGBA) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return ui.NewBitmap(img)
}
