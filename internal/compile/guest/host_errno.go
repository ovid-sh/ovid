//go:build !windows

package guest

import (
	"os"
	sys "syscall"
)

const directoryFlag = sys.O_DIRECTORY

func hostErrno(sys.Errno, error) int64 { return 0 }

func hostStat(file *descriptor, path string) (fileStat, error) {
	var info os.FileInfo
	var err error
	if file == nil {
		info, err = os.Stat(path)
	} else {
		info, err = file.Stat()
	}
	if err != nil {
		return fileStat{}, err
	}
	st := info.Sys().(*sys.Stat_t)
	result := fileStat{dev: int64(st.Dev), ino: int64(st.Ino), links: int64(st.Nlink), mode: statMode(info.Mode()), size: info.Size()}
	result.fillStat(st)
	return result, nil
}

func openHost(path string, flags int, mode os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flags, mode)
}
