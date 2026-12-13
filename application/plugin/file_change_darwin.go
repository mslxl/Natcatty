//go:build darwin

package plugin

import (
	"os"
	"syscall"
	"time"
)

// fileChangeTime reports the inode metadata-change time (ctime). A stat result
// that did not come from the OS falls back to the modification time so the
// field stays a usable change indicator for an injected transport.
func fileChangeTime(info os.FileInfo) time.Time {
	if info == nil {
		return time.Time{}
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return info.ModTime().UTC()
	}
	return time.Unix(stat.Ctimespec.Sec, stat.Ctimespec.Nsec).UTC()
}
