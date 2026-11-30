//go:build windows

package app

import (
	"sync"
	"syscall"
	"unsafe"
)

var (
	lowPowerOnce sync.Once
	powerStatus  *syscall.LazyProc
)

// systemPowerStatus mirrors the SYSTEM_POWER_STATUS the kernel returns.
type systemPowerStatus struct {
	ACLineStatus        uint8
	BatteryFlag         uint8
	BatteryLifePercent  uint8
	SystemStatusFlag    uint8
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// wallpaperLowPower reports Windows' battery-saver flag (SystemStatusFlag bit
// 0) through GetSystemPowerStatus, so no cgo or new dependency is needed.
func wallpaperLowPower() bool {
	lowPowerOnce.Do(func() {
		powerStatus = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemPowerStatus")
	})
	if powerStatus == nil {
		return false
	}
	var status systemPowerStatus
	result, _, _ := powerStatus.Call(uintptr(unsafe.Pointer(&status)))
	if result == 0 {
		return false
	}
	return status.SystemStatusFlag&0x01 != 0
}
