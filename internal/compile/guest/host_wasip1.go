package guest

import (
	"encoding/binary"
	"os"
	"path/filepath"
	sys "syscall"
)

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
				info, err := os.Lstat(filepath.Join(f.Name(), name))
				if os.IsNotExist(err) {
					continue
				}
				if err != nil {
					return nil, err
				}
				id = int64(info.Sys().(*sys.Stat_t).Ino)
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
