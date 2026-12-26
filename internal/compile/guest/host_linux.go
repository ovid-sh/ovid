package guest

import sys "syscall"

func statTimes(st *sys.Stat_t) ([2]int64, [2]int64, [2]int64) {
	return timespec(st.Atim), timespec(st.Mtim), timespec(st.Ctim)
}
