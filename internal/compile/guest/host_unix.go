//go:build linux || darwin

package guest

import (
	"bytes"
	"encoding/binary"
	"os"
	sys "syscall"
	"unsafe"
)

// Use the inode in the directory stream. Looking up each child by name
// requires search permission and races removal and replacement.
func (f *descriptor) readBatch() ([]dirRecord, error) {
	const (
		ino    = unsafe.Offsetof(sys.Dirent{}.Ino)
		reclen = unsafe.Offsetof(sys.Dirent{}.Reclen)
		kind   = unsafe.Offsetof(sys.Dirent{}.Type)
		name   = unsafe.Offsetof(sys.Dirent{}.Name)
	)
	var buf [8192]byte
	var entries []dirRecord
	for len(entries) == 0 {
		n, err := sys.ReadDirent(int(f.Fd()), buf[:])
		if err != nil || n == 0 {
			return nil, err
		}
		for b := buf[:n]; len(b) > 0; {
			if len(b) <= int(name) {
				return nil, sys.EIO
			}
			length := int(binary.LittleEndian.Uint16(b[reclen:]))
			if length <= int(name) || length > len(b) {
				return nil, sys.EIO
			}
			record := b[:length]
			b = b[length:]
			id := int64(binary.LittleEndian.Uint64(record[ino:]))
			text, _, _ := bytes.Cut(record[name:], []byte{0})
			if id == 0 || string(text) == "." || string(text) == ".." {
				continue
			}
			entries = append(entries, dirRecord{string(text), id, record[kind]})
		}
	}
	return entries, nil
}

func (s *fileStat) fillStat(st *sys.Stat_t) {
	s.uid, s.gid = int64(st.Uid), int64(st.Gid)
	s.rdev, s.blockSize, s.blocks = int64(st.Rdev), int64(st.Blksize), st.Blocks
	s.atime, s.mtime, s.ctime = statTimes(st)
}

func timespec(t sys.Timespec) [2]int64 {
	return [2]int64{int64(t.Sec), int64(t.Nsec)}
}

func allocateRegion(_, n int64) ([]byte, bool) {
	b, err := sys.Mmap(-1, 0, int(n), sys.PROT_READ|sys.PROT_WRITE, sys.MAP_ANON|sys.MAP_PRIVATE)
	return b, err == nil
}
func releaseRegion(m mapping) { _ = sys.Munmap(m.data) }

func openHost(path string, flags int, mode os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flags, mode)
}
func makeDir(path string, mode os.FileMode) error       { return os.Mkdir(path, mode) }
func (f *descriptor) changeMode(mode os.FileMode) error { return f.Chmod(mode) }
