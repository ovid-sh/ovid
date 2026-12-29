//go:build !windows

package hostfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

func BuildDir() (string, error) {
	if runtime.GOOS == "wasip1" {
		return "", fmt.Errorf("private executable staging on %s: %w", runtime.GOOS, errors.ErrUnsupported)
	}
	return os.MkdirTemp("", "ovid-build-*")
}
func Stage(path string) (*os.File, error) {
	return os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.ovid-tmp")
}
func Publish(from, to string) error { return os.Rename(from, to) }
