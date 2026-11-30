//go:build ios || android

package app

import "github.com/egoist/mygo"

// wallpaperLowPower reports the device's low-power mode. It is read from the
// UI thread, as the phone power module requires.
func wallpaperLowPower() bool {
	return mygo.Power.Battery().LowPower
}
