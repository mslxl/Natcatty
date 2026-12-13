package plugin

import (
	"os"
	"syscall"
)

// FlushFileBuffers needs a writable handle, and CreateFile only opens
// directories with FILE_FLAG_BACKUP_SEMANTICS.
const directorySyncFlags = os.O_WRONLY | syscall.FILE_FLAG_BACKUP_SEMANTICS
