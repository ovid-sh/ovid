package guest

import (
	"encoding/binary"
	"os"
	sys "syscall"
	"unsafe"
)

//go:wasmimport wasi_snapshot_preview1 path_filestat_get
//go:noescape
func pathStat(fd int32, flags uint32, name *byte, length uint32, result unsafe.Pointer) sys.Errno

// Preview 1 fd_readdir can end with a partial record. Resume at the
// cookie of the last complete record, including skipped dot entries.
func (f *descriptor) readBatch() ([]dirRecord, error) {
	const header = 24
	kinds := [...]byte{
		sys.FILETYPE_BLOCK_DEVICE:     6,
		sys.FILETYPE_CHARACTER_DEVICE: 2,
		sys.FILETYPE_DIRECTORY:        4,
		sys.FILETYPE_REGULAR_FILE:     8,
		sys.FILETYPE_SOCKET_DGRAM:     12,
		sys.FILETYPE_SOCKET_STREAM:    12,
		sys.FILETYPE_SYMBOLIC_LINK:    10,
	}
	var buf [8192]byte
	var entries []dirRecord
	for len(entries) == 0 {
		n, err := sys.ReadDir(int(f.Fd()), buf[:], f.cookie)
		if err != nil || n == 0 {
			return nil, err
		}
		start := f.cookie
		for b := buf[:n]; len(b) >= header; {
			length := int(binary.LittleEndian.Uint32(b[16:]))
			if length > len(b)-header {
				break
			}
			f.cookie = binary.LittleEndian.Uint64(b)
			id := int64(binary.LittleEndian.Uint64(b[8:]))
			typ := b[20]
			name := string(b[header : header+length])
			b = b[header+length:]
			if name == "." || name == ".." {
				continue
			}
			// Some Preview 1 hosts, including Node, omit d_ino. Only
			// those hosts need a separate lookup.
			if id == 0 {
				var st sys.Stat_t
				errno := pathStat(int32(f.Fd()), 0, unsafe.StringData(name), uint32(length), unsafe.Pointer(&st))
				if errno == sys.ENOENT {
					continue
				}
				if errno != 0 {
					return nil, errno
				}
				id = int64(st.Ino)
				if id == 0 {
					return nil, sys.ENOSYS
				}
			}
			if int(typ) >= len(kinds) {
				typ = 0
			}
			entries = append(entries, dirRecord{name, id, kinds[typ]})
		}
		if start == f.cookie {
			return nil, sys.EIO
		}
	}
	return entries, nil
}

func (s *fileStat) fillStat(st *sys.Stat_t) {
	s.uid, s.gid, s.rdev, s.blockSize, s.blocks = -1, -1, -1, -1, -1
	split := func(ns uint64) [2]int64 { return [2]int64{int64(ns / 1e9), int64(ns % 1e9)} }
	s.atime, s.mtime, s.ctime = split(st.Atime), split(st.Mtime), split(st.Ctime)
}

// Preview 1 cannot enforce Unix permission bits on creation.
func openHost(path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&os.O_CREATE != 0 && mode != 0666 {
		return nil, sys.ENOSYS
	}
	return os.OpenFile(path, flags, mode)
}
func makeDir(path string, mode os.FileMode) error {
	if mode != 0777 {
		return sys.ENOSYS
	}
	return os.Mkdir(path, mode)
}
func (f *descriptor) changeMode(os.FileMode) error { return sys.ENOSYS }
