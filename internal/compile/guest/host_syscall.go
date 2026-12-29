//go:build linux || darwin || windows || wasip1

package guest

import (
	"crypto/rand"
	"io"
	"os"
	"ovid/internal/hostfs"
	"runtime"
	sys "syscall"
	"time"
)

var epoch = time.Now()

// Translate ovid/io's Linux ABI at the boundary. Never forward arbitrary
// syscall numbers or guest file descriptors to the host.
func syscall(n, a, b, c, d, e, f int64) int64 {
	file := files[a]
	switch n {
	case 0, 1, 3, 5, 17, 18, 74, 75, 77, 91, 217:
		if file == nil {
			return -9
		}
	}
	switch n {
	case 0, 1, 17, 18:
		if (n == 17 || n == 18) && d < 0 {
			return -22
		}
		if c == 0 {
			return 0
		}
		// Linux permits short reads and writes at a page boundary.
		buf := read(b)
		if n == 0 || n == 17 {
			buf = write(b)
		}
		buf = buf[:min(c, int64(len(buf)))]
		var count int
		var err error
		switch n {
		case 0:
			count, err = file.Read(buf)
		case 1:
			count, err = file.Write(buf)
		case 17:
			count, err = file.ReadAt(buf, d)
		case 18:
			// Linux pwrite on an O_APPEND descriptor appends even when
			// given an explicit offset. Go rejects WriteAt in this mode.
			if file.appendMode {
				// Pwrite must leave the read position unchanged.
				pos, seekErr := file.Seek(0, io.SeekCurrent)
				if seekErr != nil {
					return status(seekErr)
				}
				count, err = file.Write(buf)
				if _, seekErr = file.Seek(pos, io.SeekStart); seekErr != nil && count == 0 && err == nil {
					return status(seekErr)
				}
			} else {
				count, err = file.WriteAt(buf, d)
			}
		}
		if count > 0 {
			return int64(count)
		}
		if err != nil && n == 0 {
			if info, x := file.Stat(); x == nil && info.IsDir() {
				return -21
			}
		}
		return status(err)
	case 3:
		delete(files, a)
		return status(file.Close())
	case 5, 262:
		var path string
		if n == 262 {
			if a != -100 || d != 0 {
				return -38
			}
			path, b, file = cstr(b), c, nil
		}
		st, err := hostStat(file, path)
		if err != nil {
			return status(err)
		}
		st.store(b)
		return 0
	case 9: // anonymous mmap
		if d&32 == 0 {
			return -38
		}
		return mapRegion(b)
	case 11:
		return unmapRegion(a, b)
	case 28:
		if runtime.GOOS == "wasip1" && a >= int64(len(mem)) && a%pageSize == 0 && b%pageSize == 0 && b > 0 && b <= addressLimit && a <= addressLimit-b {
			checkSpan(a, b)
			releaseRegion(mapping{base: a, size: b})
		} else {
			zeroBytes(a, b)
		}
		return 0
	case 39:
		return int64(os.Getpid())
	case 60:
		os.Exit(int(a & 255))
	case 74, 75:
		return status(file.Sync())
	case 77:
		if b < 0 {
			return -22
		}
		return status(file.Truncate(b))
	case 82:
		return status(hostfs.Rename(cstr(a), cstr(b)))
	case 87:
		// os.Remove can retry as rmdir, even if the name was replaced.
		return status(sys.Unlink(cstr(a)))
	case 91:
		return status(file.changeMode(hostMode(b)))
	case 217:
		return getdents(a, b, c)
	case 228:
		t := time.Since(epoch).Nanoseconds()
		if a == 0 {
			t = time.Now().UnixNano()
		}
		store64(b, t/1e9)
		store64(b+8, t%1e9)
		return 0
	case 257:
		return openFile(cstr(b), c, d)
	case 318:
		buf := write(a)
		count, err := rand.Read(buf[:min(b, int64(len(buf)))])
		if err != nil {
			return status(err)
		}
		return int64(count)
	case 258:
		return status(makeDir(cstr(b), hostMode(c)))
	}
	return -38 // ENOSYS
}
