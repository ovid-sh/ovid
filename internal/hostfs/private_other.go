package hostfs

import (
	"errors"
	"fmt"
	"os"
	"runtime"
)

func BuildDir() (string, error) {
	if runtime.GOOS == "windows" || runtime.GOOS == "wasip1" {
		return "", fmt.Errorf("private executable staging on %s: %w", runtime.GOOS, errors.ErrUnsupported)
	}
	return os.MkdirTemp("", "ovid-build-*")
}
