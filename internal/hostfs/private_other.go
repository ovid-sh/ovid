package hostfs

import (
	"os"

	"runtime"
)

func BuildDir() (string, error) {
	if runtime.GOOS == "windows" || runtime.GOOS == "wasip1" {
		return "", os.ErrPermission
	}
	return os.MkdirTemp("", "ovid-build-*")
}
