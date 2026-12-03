package phoneshell

// Layer D of the cursor-animation test plan: the phone's Appearance document
// converts to the same terminal.CursorAnimation the desktop uses, with the
// phone's own particle budget.

import (
	"slices"
	"testing"
	"time"

	"github.com/mslxl/natcatty/ui/terminal"
	"github.com/mslxl/natcatty/ui/terminal/cursoranim"
)

func TestPhoneCursorAnimation(t *testing.T) {
	appearance := TerminalAppearance{
		CursorAnimationEnabled:       true,
		CursorAnimationLengthSeconds: 0.25,
		CursorTrailSize:              0.5,
		CursorVfxModes:               []string{"sonicboom", "not-a-mode"},
	}
	got := phoneCursorAnimation(appearance)
	if !got.Enabled {
		t.Fatal("phoneCursorAnimation did not carry Enabled")
	}
	if got.Length != 250*time.Millisecond {
		t.Fatalf("phone length = %v, want 250ms", got.Length)
	}
	if got.TrailSize != 0.5 {
		t.Fatalf("phone trail size = %v, want 0.5", got.TrailSize)
	}
	if !slices.Equal(got.VfxModes, []string{"sonicboom", "not-a-mode"}) {
		t.Fatalf("phone VFX modes = %v, want the Appearance list", got.VfxModes)
	}
	if got.ParticleLimit != 24 {
		t.Fatalf("phone particle limit = %d, want 24", got.ParticleLimit)
	}

	opts := terminal.CursorAnimationOptions(got)
	want := cursoranim.DefaultOptions()
	want.AnimationLength = 250 * time.Millisecond
	want.TrailSize = 0.5
	want.VfxModes = []cursoranim.Mode{cursoranim.ModeSonicboom}
	want.ParticleLimit = 24
	if !terminal.SameCursorAnimationOptions(opts, want) {
		t.Fatalf("phone options = %+v, want %+v", opts, want)
	}

	off := terminal.CursorAnimationOptions(phoneCursorAnimation(TerminalAppearance{}))
	if off.AnimationLength != 0 {
		t.Fatalf("disabled animation length = %v, want 0 (snap every frame)", off.AnimationLength)
	}
	if off.ParticleLimit != 24 {
		t.Fatalf("disabled phone particle limit = %d, want 24", off.ParticleLimit)
	}
}
