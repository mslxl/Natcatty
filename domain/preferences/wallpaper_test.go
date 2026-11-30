package preferences

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// wallpaperFixtureName is a canonical stored name: 64 lowercase hex digits and
// a sniffed extension.
var wallpaperFixtureName = strings.Repeat("a", 64) + ".png"

func TestWallpaperDefaults(t *testing.T) {
	got := Defaults().Appearance.Wallpaper
	want := Wallpaper{
		Opacity: DefaultWallpaperOpacity,
		Fill:    WallpaperFillScale,
		Anchor:  WallpaperAnchorCenter,
	}
	if got != want {
		t.Fatalf("default Wallpaper = %+v, want %+v", got, want)
	}
}

func TestWallpaperNormalize(t *testing.T) {
	validFile := strings.Repeat("b", 64) + ".webp"
	cases := []struct {
		name string
		in   Wallpaper
		want Wallpaper
	}{
		{
			name: "opacity zero is a real choice",
			in:   Wallpaper{Opacity: 0},
			want: Wallpaper{Opacity: 0, Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "NaN takes the default",
			in:   Wallpaper{Opacity: math.NaN()},
			want: Wallpaper{Opacity: DefaultWallpaperOpacity, Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "negative clamps to zero",
			in:   Wallpaper{Opacity: -0.4},
			want: Wallpaper{Opacity: 0, Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "above one clamps to one",
			in:   Wallpaper{Opacity: 3},
			want: Wallpaper{Opacity: 1, Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "unknown fill becomes scale",
			in:   Wallpaper{Fill: "stretch"},
			want: Wallpaper{Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "anchor out of range becomes center",
			in:   Wallpaper{Anchor: 9},
			want: Wallpaper{Fill: WallpaperFillScale, Anchor: WallpaperAnchorCenter},
		},
		{
			name: "negative anchor becomes center",
			in:   Wallpaper{Anchor: -1},
			want: Wallpaper{Fill: WallpaperFillScale, Anchor: WallpaperAnchorCenter},
		},
		{
			name: "file is trimmed and validated by syntax",
			in:   Wallpaper{File: "  " + validFile + "  "},
			want: Wallpaper{File: validFile, Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "a non-canonical file is dropped",
			in:   Wallpaper{File: "../../etc/passwd"},
			want: Wallpaper{Fill: WallpaperFillScale, Anchor: WallpaperAnchorTopLeft},
		},
		{
			name: "a kept block is untouched",
			in: Wallpaper{
				File: wallpaperFixtureName, Opacity: 0.42, Fill: WallpaperFillPlain,
				Anchor: WallpaperAnchorBottomRight, FlipH: true,
			},
			want: Wallpaper{
				File: wallpaperFixtureName, Opacity: 0.42, Fill: WallpaperFillPlain,
				Anchor: WallpaperAnchorBottomRight, FlipH: true,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.in.normalized(); got != c.want {
				t.Fatalf("normalized = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestWallpaperRoundTripsJSON(t *testing.T) {
	settings := Defaults()
	settings.Appearance.Wallpaper = Wallpaper{
		File:    wallpaperFixtureName,
		Opacity: 0.35,
		Fill:    WallpaperFillPlain,
		Anchor:  WallpaperAnchorTopRight,
		FlipH:   true,
		FlipV:   true,
	}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Settings
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	got := Normalize(loaded).Appearance.Wallpaper
	if got != settings.Appearance.Wallpaper {
		t.Fatalf("round-trip Wallpaper = %+v, want %+v", got, settings.Appearance.Wallpaper)
	}
}

func TestWallpaperIsDeviceLocal(t *testing.T) {
	local := Defaults()
	local.Appearance.Wallpaper = Wallpaper{
		File: wallpaperFixtureName, Opacity: 0.6, Fill: WallpaperFillTile,
		Anchor: WallpaperAnchorBottom, FlipV: true,
	}
	local.Appearance.TerminalFontSize = 18

	portable := Portable(local)
	if portable.Appearance.Wallpaper != (Wallpaper{}) {
		t.Fatalf("Portable kept the Wallpaper: %+v", portable.Appearance.Wallpaper)
	}
	if portable.Appearance.TerminalFontSize != 18 {
		t.Fatalf("Portable dropped a portable field: %v", portable.Appearance.TerminalFontSize)
	}

	remote := portable
	remote.Appearance.Wallpaper = Wallpaper{File: strings.Repeat("c", 64) + ".jpg", Opacity: 1}
	remote.Appearance.TerminalFontSize = 22
	merged := MergePortable(local, remote)
	if !reflect.DeepEqual(merged.Appearance.Wallpaper, local.Appearance.Wallpaper) {
		t.Fatalf("MergePortable Wallpaper = %+v, want the local value %+v",
			merged.Appearance.Wallpaper, local.Appearance.Wallpaper)
	}
	if merged.Appearance.TerminalFontSize != 22 {
		t.Fatalf("MergePortable font size = %v, want the remote value", merged.Appearance.TerminalFontSize)
	}
}

func TestResetGroupAppearanceClearsWallpaper(t *testing.T) {
	settings := Defaults()
	settings.Appearance.Wallpaper = Wallpaper{
		File: wallpaperFixtureName, Opacity: 0.9, Fill: WallpaperFillPlain,
		Anchor: WallpaperAnchorTopLeft, FlipH: true,
	}

	got := ResetGroup(settings, GroupAppearance)
	if got.Appearance.Wallpaper != Defaults().Appearance.Wallpaper {
		t.Fatalf("Wallpaper after the appearance reset = %+v, want the defaults",
			got.Appearance.Wallpaper)
	}
}
