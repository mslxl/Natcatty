//go:build unix

package plugindirectory

import "golang.org/x/sys/unix"

// directoryWritable reports whether the current user may create or remove an
// entry in directory. It performs an access check and never writes a probe
// file into the install root.
func directoryWritable(directory string) bool {
	return unix.Access(directory, unix.W_OK) == nil
}
