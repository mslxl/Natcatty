//go:build linux && !android

package app

// wallpaperLowPower reports false: Linux has no standard low-power signal the
// app can read without a desktop-environment dependency, so animations pause
// on the other states only.
func wallpaperLowPower() bool { return false }
