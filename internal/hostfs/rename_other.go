//go:build !windows

package hostfs

import "os"

func Rename(from, to string) error { return os.Rename(from, to) }
