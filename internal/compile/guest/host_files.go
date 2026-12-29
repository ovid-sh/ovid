//go:build linux || darwin || windows || wasip1

package guest

import (
	"errors"
	"io"
	"os"
	"runtime"
	sys "syscall"
)

type descriptor struct {
	*os.File
	appendMode bool
	private    bool
	pending    []dirRecord
	cookie     uint64
	offset     int64
}

var files = map[int64]*descriptor{0: {File: os.Stdin}, 1: {File: os.Stdout}, 2: {File: os.Stderr}}
var nextFD int64 = 3

// Host errno numbers differ between Linux, Darwin, Windows and WASI.
func status(err error) int64 {
	if err == nil || err == io.EOF {
		return 0
	}
	if code, ok := errors.AsType[sys.Errno](err); ok {
		if n := hostErrno(code, err); n != 0 {
			return -n
		}
		switch code {
		case sys.EPERM:
			return -1
		case sys.ENOENT:
			return -2
		case sys.EINTR:
			return -4
		case sys.EBADF:
			return -9
		case sys.EAGAIN:
			return -11
		case sys.ENOMEM:
			return -12
		case sys.EACCES:
			return -13
		case sys.EBUSY:
			return -16
		case sys.EEXIST:
			return -17
		case sys.EXDEV:
			return -18
		case sys.ENODEV:
			return -19
		case sys.ENOTDIR:
			return -20
		case sys.EISDIR:
			return -21
		case sys.EINVAL:
			return -22
		case sys.ENFILE:
			return -23
		case sys.EMFILE:
			return -24
		case sys.EFBIG:
			return -27
		case sys.ENOSPC:
			return -28
		case sys.ESPIPE:
			return -29
		case sys.EROFS:
			return -30
		case sys.EPIPE:
			return -32
		case sys.ENAMETOOLONG:
			return -36
		case sys.ENOSYS:
			return -38
		case sys.ENOTEMPTY:
			return -39
		case sys.ELOOP:
			return -40
		case sys.EOVERFLOW:
			return -75
		}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return -2
	case errors.Is(err, os.ErrClosed):
		return -9
	case errors.Is(err, os.ErrPermission):
		return -13
	case errors.Is(err, os.ErrExist):
		return -17
	case errors.Is(err, os.ErrInvalid):
		return -22
	default:
		return -5
	}
}

// Linux x86-64 struct stat, independent of host word size and layout.
type fileStat struct {
	dev, ino, links, mode, uid, gid, rdev, size, blockSize, blocks int64
	atime, mtime, ctime                                            [2]int64
}

func (s fileStat) store(p int64) {
	zeroBytes(p, 144)
	store64(p, s.dev)
	store64(p+8, s.ino)
	store64(p+16, s.links)
	store32(p+24, s.mode)
	store32(p+28, s.uid)
	store32(p+32, s.gid)
	store64(p+40, s.rdev)
	store64(p+48, s.size)
	store64(p+56, s.blockSize)
	store64(p+64, s.blocks)
	for i, ts := range [][2]int64{s.atime, s.mtime, s.ctime} {
		store64(p+72+16*int64(i), ts[0])
		store64(p+80+16*int64(i), ts[1])
	}
}

func statMode(m os.FileMode) int64 {
	mode := int64(m.Perm())
	if m&os.ModeSetuid != 0 {
		mode |= 04000
	}
	if m&os.ModeSetgid != 0 {
		mode |= 02000
	}
	if m&os.ModeSticky != 0 {
		mode |= 01000
	}
	switch {
	case m.IsRegular():
		mode |= 0100000
	case m.IsDir():
		mode |= 0040000
	case m&os.ModeCharDevice != 0:
		mode |= 0020000
	case m&os.ModeDevice != 0:
		mode |= 0060000
	case m&os.ModeNamedPipe != 0:
		mode |= 0010000
	case m&os.ModeSocket != 0:
		mode |= 0140000
	case m&os.ModeSymlink != 0:
		mode |= 0120000
	}
	return mode
}

func hostMode(mode int64) os.FileMode {
	m := os.FileMode(mode & 0777)
	if mode&04000 != 0 {
		m |= os.ModeSetuid
	}
	if mode&02000 != 0 {
		m |= os.ModeSetgid
	}
	if mode&01000 != 0 {
		m |= os.ModeSticky
	}
	return m
}

func openFile(path string, flags, mode int64) int64 {
	const (
		create     = 64
		excl       = 128
		trunc      = 512
		appendFlag = 1024
		directory  = 65536
		cloexec    = 524288 // Go opens descriptors close-on-exec.
		supported  = 3 | create | excl | trunc | appendFlag | directory | cloexec
	)
	if flags&^supported != 0 || flags&3 == 3 {
		return -22
	}
	// Never pass destructive flags to the host before checking the type.
	if flags&directory != 0 && flags&(create|trunc) != 0 {
		return -22
	}
	host := int(flags & 3)
	if flags&create != 0 {
		host |= os.O_CREATE
	}
	if flags&excl != 0 {
		host |= os.O_EXCL
	}
	if flags&trunc != 0 {
		host |= os.O_TRUNC
	}
	if flags&appendFlag != 0 {
		host |= os.O_APPEND
	}
	if flags&directory != 0 {
		host |= directoryFlag
	}
	opened, err := openHost(path, host, hostMode(mode))
	if err != nil {
		return status(err)
	}
	if flags&directory != 0 {
		info, err := opened.Stat()
		if err != nil || !info.IsDir() {
			opened.Close()
			if err != nil {
				return status(err)
			}
			return -20
		}
	}
	fd := nextFD
	nextFD++
	files[fd] = &descriptor{File: opened, private: runtime.GOOS == "windows" && flags&create != 0 && mode&07777 == 0600, appendMode: flags&appendFlag != 0}
	return fd
}

type dirRecord struct {
	name string
	ino  int64
	kind byte
}

// Getdents emits whole linux_dirent64 records. Keep an unconsumed
// record for the next call when the caller's buffer fills up.
func getdents(fd, p, size int64) int64 {
	file := files[fd]
	if len(file.pending) == 0 {
		entries, err := file.readBatch()
		if len(entries) == 0 {
			return status(err)
		}
		file.pending = entries
	}
	var used int64
	for len(file.pending) > 0 {
		entry := file.pending[0]
		n := (int64(len(entry.name)) + 20 + 7) &^ 7
		if n > size-used {
			break
		}
		at := p + used
		zeroBytes(at, n)
		file.offset++
		store64(at, entry.ino)
		store64(at+8, file.offset)
		store16(at+16, n)
		store8(at+18, int64(entry.kind))
		putBytes(at+19, []byte(entry.name))
		used += n
		file.pending = file.pending[1:]
	}
	if used == 0 {
		return -22
	}
	return used
}
