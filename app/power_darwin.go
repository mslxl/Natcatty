//go:build darwin && !ios

package app

import (
	"sync"

	"github.com/ebitengine/purego"
)

var (
	lowPowerOnce sync.Once
	lowPowerFn   func() bool
)

// wallpaperLowPower reports macOS's Low Power Mode through NSProcessInfo,
// loaded at run time so no cgo is needed. The Foundation class is a singleton,
// so no autorelease pool is involved.
func wallpaperLowPower() bool {
	lowPowerOnce.Do(setUpLowPowerDarwin)
	if lowPowerFn == nil {
		return false
	}
	return lowPowerFn()
}

func setUpLowPowerDarwin() {
	lib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return
	}
	getClassAddr, err := purego.Dlsym(lib, "objc_getClass")
	if err != nil {
		return
	}
	registerSelectorAddr, err := purego.Dlsym(lib, "sel_registerName")
	if err != nil {
		return
	}
	messageSendAddr, err := purego.Dlsym(lib, "objc_msgSend")
	if err != nil {
		return
	}

	var getClass func(string) uintptr
	var registerSelector func(string) uintptr
	var messageSend func(uintptr, uintptr) uintptr
	purego.RegisterFunc(&getClass, getClassAddr)
	purego.RegisterFunc(&registerSelector, registerSelectorAddr)
	purego.RegisterFunc(&messageSend, messageSendAddr)

	class := getClass("NSProcessInfo")
	if class == 0 {
		return
	}
	processInfo := messageSend(class, registerSelector("processInfo"))
	if processInfo == 0 {
		return
	}
	isLowPower := registerSelector("isLowPowerModeEnabled")
	lowPowerFn = func() bool { return messageSend(processInfo, isLowPower) != 0 }
}
