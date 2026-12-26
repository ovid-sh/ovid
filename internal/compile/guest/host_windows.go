package guest

import (
	"errors"
	"os"
	"path/filepath"
	sys "syscall"
	"time"
	"unsafe"
)

const directoryFlag = 0

func hostErrno(code sys.Errno, err error) int64 {
	switch code {
	case sys.ERROR_PATH_NOT_FOUND:
		// Windows uses the same code for a missing path and a file
		// used as a parent directory. Check the closest existing parent.
		if pe, ok := errors.AsType[*os.PathError](err); ok {
			for path := pe.Path; ; {
				parent := filepath.Dir(path)
				if parent == path {
					break
				}
				info, statErr := os.Stat(parent)
				if statErr == nil {
					if !info.IsDir() {
						return 20
					}
					break
				}
				if !os.IsNotExist(statErr) {
					break
				}
				path = parent
			}
		}
		return 2
	case sys.ERROR_BROKEN_PIPE:
		return 32
	case sys.ERROR_DIR_NOT_EMPTY:
		return 39
	case 6:
		return 9 // ERROR_INVALID_HANDLE
	case 87:
		return 22 // ERROR_INVALID_PARAMETER
	case 39, 112:
		return 28 // ERROR_HANDLE_DISK_FULL, ERROR_DISK_FULL
	case 267:
		return 20 // ERROR_DIRECTORY
	}
	return 0
}

func entryInode(dir string, entry os.DirEntry) (int64, error) {
	path, err := sys.UTF16PtrFromString(filepath.Join(dir, entry.Name()))
	if err != nil {
		return 0, err
	}
	h, err := sys.CreateFile(path, 0, sys.FILE_SHARE_READ|sys.FILE_SHARE_WRITE|sys.FILE_SHARE_DELETE, nil, sys.OPEN_EXISTING, sys.FILE_FLAG_BACKUP_SEMANTICS|sys.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, err
	}
	defer sys.CloseHandle(h)
	var info sys.ByHandleFileInformation
	if err = sys.GetFileInformationByHandle(h, &info); err != nil {
		return 0, err
	}
	ino := int64(info.FileIndexHigh)<<32 | int64(info.FileIndexLow)
	if ino == 0 {
		return 0, sys.ENOSYS
	}
	return ino, nil
}

func windowsDirLen(p, n int64) int64 {
	for n > 0 && !os.IsPathSeparator(byte(load8(p+n-1))) {
		n--
	}
	return n
}

func (f *descriptor) readBatch() ([]dirRecord, error) {
	for {
		batch, err := f.ReadDir(128)
		if len(batch) == 0 {
			return nil, err
		}
		var entries []dirRecord
		for _, entry := range batch {
			ino, err := entryInode(f.Name(), entry)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			entries = append(entries, dirRecord{entry.Name(), ino, byte(statMode(entry.Type()) >> 12)})
		}
		if len(entries) > 0 {
			return entries, nil
		}
	}
}

var getFileInfoEx = sys.NewLazyDLL("kernel32.dll").NewProc("GetFileInformationByHandleEx")

func hostStat(file *descriptor, path string) (fileStat, error) {
	if file == nil {
		p, err := sys.UTF16PtrFromString(path)
		if err != nil {
			return fileStat{}, err
		}
		const readAttributes = 0x80
		h, err := sys.CreateFile(p, readAttributes, sys.FILE_SHARE_READ|sys.FILE_SHARE_WRITE|sys.FILE_SHARE_DELETE, nil, sys.OPEN_EXISTING, sys.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return fileStat{}, &os.PathError{Op: "stat", Path: path, Err: err}
		}
		file = &descriptor{File: os.NewFile(uintptr(h), path)}
		defer file.Close()
	}
	info, err := file.Stat()
	if err != nil {
		return fileStat{}, err
	}
	s := fileStat{mode: statMode(info.Mode()), size: info.Size(), uid: -1, gid: -1, rdev: -1, blocks: -1, blockSize: -1}
	if !info.IsDir() && !info.Mode().IsRegular() {
		s.dev, s.ino, s.links = -1, -1, -1
		s.atime, s.mtime, s.ctime = [2]int64{-1, -1}, [2]int64{-1, -1}, [2]int64{-1, -1}
		return s, nil
	}
	var id sys.ByHandleFileInformation
	if err = sys.GetFileInformationByHandle(sys.Handle(file.Fd()), &id); err != nil {
		return fileStat{}, err
	}
	s.dev = int64(id.VolumeSerialNumber)
	s.ino = int64(id.FileIndexHigh)<<32 | int64(id.FileIndexLow)
	s.links = int64(id.NumberOfLinks)
	// FILE_BASIC_INFO includes change time, distinct from creation time.
	var basic struct {
		creation, access, write, change sys.Filetime
		attributes, padding             uint32
	}
	ok, _, err := getFileInfoEx.Call(file.Fd(), 0, uintptr(unsafe.Pointer(&basic)), unsafe.Sizeof(basic))
	if ok == 0 {
		return fileStat{}, err
	}
	split := func(ft sys.Filetime) [2]int64 {
		t := time.Unix(0, ft.Nanoseconds())
		return [2]int64{t.Unix(), int64(t.Nanosecond())}
	}
	s.atime, s.mtime, s.ctime = split(basic.access), split(basic.write), split(basic.change)
	return s, nil
}

// The native virtual memory calls return a status and an output pointer.
// Keep guest allocations outside the non-recoverable Go heap allocator.
var ntdll = sys.NewLazyDLL("ntdll.dll")
var allocateVM = ntdll.NewProc("NtAllocateVirtualMemory")
var freeVM = ntdll.NewProc("NtFreeVirtualMemory")

func allocateRegion(_, n int64) ([]byte, bool) {
	var p *byte
	size := uintptr(n)
	const reserveCommit = 0x3000
	const readWrite = 4
	status, _, _ := allocateVM.Call(^uintptr(0), uintptr(unsafe.Pointer(&p)), 0, uintptr(unsafe.Pointer(&size)), reserveCommit, readWrite)
	if status != 0 {
		return nil, false
	}
	return unsafe.Slice(p, n), true
}
func releaseRegion(m mapping) {
	p := unsafe.SliceData(m.data)
	var size uintptr
	const release = 0x8000
	freeVM.Call(^uintptr(0), uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&size)), release)
}
