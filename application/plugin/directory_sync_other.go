//go:build !windows

package plugin

import "os"

const directorySyncFlags = os.O_RDONLY
