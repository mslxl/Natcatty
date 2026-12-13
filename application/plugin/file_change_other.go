//go:build !darwin && !linux

package plugin

import (
	"os"
	"time"
)

// fileChangeTime falls back to the modification time on platforms whose stat
// result does not expose a portable metadata-change timestamp.
func fileChangeTime(info os.FileInfo) time.Time {
	if info == nil {
		return time.Time{}
	}
	return info.ModTime().UTC()
}
