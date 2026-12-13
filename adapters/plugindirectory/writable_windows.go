//go:build windows

package plugindirectory

import "golang.org/x/sys/windows"

// directoryWritable reports whether the current user has write access to the
// install root. Opening the directory for write access is a probe only and
// changes nothing.
func directoryWritable(directory string) bool {
	path, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		return false
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(handle)
	return true
}
