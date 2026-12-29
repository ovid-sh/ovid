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

func makeDir(path string, mode os.FileMode) error {
	if mode == 0777 {
		return os.Mkdir(path, mode)
	}
	return hostfs.CreateDir(path, mode)
}

func (f *descriptor) changeMode(mode os.FileMode) error {
	// Keep the protected DACL on publication even for public output.
	if f.private && (mode == 0600 || mode == 0644 || mode == 0755) {
		return nil
	}
	return sys.ENOSYS
}
