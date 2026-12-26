//go:build !windows

package guest

import sys "syscall"

func hostErrno(sys.Errno, error) int64 { return 0 }
