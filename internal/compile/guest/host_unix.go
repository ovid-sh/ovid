//go:build !windows

package guest

import (
	"os"
	sys "syscall"
)

func hostErrno(sys.Errno, error) int64 { return 0 }

func entryInode(_ string, entry os.DirEntry) (int64, error) {
	info, err := entry.Info()
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*sys.Stat_t)
	if !ok || st.Ino == 0 {
		return 0, sys.ENOSYS
	}
	return int64(st.Ino), nil
}
