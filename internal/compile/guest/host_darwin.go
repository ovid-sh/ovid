package guest

import sys "syscall"

func statTimes(st *sys.Stat_t) ([2]int64, [2]int64, [2]int64) {
	return timespec(st.Atimespec), timespec(st.Mtimespec), timespec(st.Ctimespec)
}
