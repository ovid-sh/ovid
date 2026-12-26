package guest

import (
	"os"
	sys "syscall"

	"ovid/internal/hostfs"
)

func openHost(path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&os.O_CREATE == 0 || mode == 0666 {
		return os.OpenFile(path, flags, mode)
	}
	// Only exclusive creation guarantees that our DACL is applied. Never
	// open an existing, potentially shared file as a private temporary.
	if mode != 0600 || flags != os.O_CREATE|os.O_EXCL|os.O_WRONLY {
		return nil, sys.ENOSYS
	}
	return hostfs.CreatePrivate(path)
}
