// Package guest implements the runtime embedded in each portable program.
package guest

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/bits"
	"os"
	"runtime"
	"slices"
	sys "syscall"
	"time"

	"ovid/internal/hostfs"
)

func word(x int64) int64 { return x }
func boolean(x bool) int64 {
	if x {
		return 1
	}
	return 0
}
func check(i, n int64) int64 {
	if uint64(i) >= uint64(n) {
		panic("bounds")
	}
	return i
}
func add(a, b int64) int64 {
	x := a + b
	if (a^x)&(b^x) < 0 {
		panic("overflow")
	}
	return x
}
func sub(a, b int64) int64 {
	x := a - b
	if (a^b)&(a^x) < 0 {
		panic("overflow")
	}
	return x
}
func mul(a, b int64) int64 {
	x := a * b
	if a != 0 && (x/a != b || a == -1 && b == math.MinInt64) {
		panic("overflow")
	}
	return x
}
func div(a, b int64) int64 {
	if a == math.MinInt64 && b == -1 {
		panic("overflow")
	}
	return a / b
}
func mod(a, b int64) int64 {
	if a == math.MinInt64 && b == -1 {
		panic("overflow")
	}
	return a % b
}
func shl(a, b int64) int64    { return a << (b & 63) }
func shr(a, b int64) int64    { return a >> (b & 63) }
func ushr(a, b int64) int64   { return int64(uint64(a) >> (b & 63)) }
func udiv(a, b int64) int64   { return int64(uint64(a) / uint64(b)) }
func urem(a, b int64) int64   { return int64(uint64(a) % uint64(b)) }
func ult(a, b int64) int64    { return boolean(uint64(a) < uint64(b)) }
func umulhi(a, b int64) int64 { hi, _ := bits.Mul64(uint64(a), uint64(b)); return int64(hi) }
func bswap16(a int64) int64   { return int64(bits.ReverseBytes16(uint16(a))) }
func bswap32(a int64) int64   { return int64(bits.ReverseBytes32(uint32(a))) }
func bswap64(a int64) int64   { return int64(bits.ReverseBytes64(uint64(a))) }

// Addresses are offsets. Never expose Go pointers to the guest.
const roBase = 4096

var mem []byte
var capBase int64

// The initial image contains rodata, Cap, argv, envp and the first heap.
// Keep later mappings sorted by guest address. Releasing a heap mapping
// must leave independently mapped regions and their addresses intact.
type mapping struct {
	base, size int64
	data       []byte
}

var mappings []mapping

const pageSize = 4096
const addressLimit = 1 << 30

func pageRound(n int64) int64 { return (n + pageSize - 1) &^ (pageSize - 1) }

func mapRegion(n int64) int64 {
	// Bound the Go metadata for sparse WASI mappings as well.
	if n <= 0 || n > addressLimit || (runtime.GOOS == "wasip1" && len(mappings) >= 8192) {
		return -12
	}
	n = pageRound(n)
	p := int64(len(mem))
	i := 0
	for i < len(mappings) {
		m := mappings[i]
		if m.base-p >= n {
			break
		}
		p = m.base + m.size
		i++
	}
	if p+n > addressLimit {
		return -12
	}
	data, ok := allocateRegion(p, n)
	if !ok {
		return -12
	}
	mappings = slices.Insert(mappings, i, mapping{p, n, data})
	return p
}

func unmapRegion(p, n int64) int64 {
	for i, m := range mappings {
		if m.base == p && n > 0 && n <= addressLimit && m.size == pageRound(n) {
			releaseRegion(m)
			mappings = slices.Delete(mappings, i, i+1)
			return 0
		}
	}
	return -22
}

// Limit both length and capacity so a syscall cannot extend its buffer
// into allocation slack or an adjacent mapping.
func segment(p int64, writing bool) []byte {
	if p < roBase {
		panic("invalid address")
	}
	if p < int64(len(mem)) {
		return mem[p:len(mem):len(mem)]
	}
	for _, m := range mappings {
		off := p - m.base
		if uint64(off) < uint64(m.size) {
			return regionBytes(m, p, writing)
		}
	}
	panic("unmapped address")
}
func read(p int64) []byte { return segment(p, false) }
func write(p int64) []byte {
	if p < capBase {
		panic("invalid write")
	}
	return segment(p, true)
}

// Only continue a split access within the original mapping.
func checkSpan(p, n int64) {
	if p >= roBase && p < int64(len(mem)) && n >= 0 && n <= int64(len(mem))-p {
		return
	}
	for _, m := range mappings {
		if p >= m.base && n >= 0 && p-m.base <= m.size-n {
			return
		}
	}
	panic("invalid memory range")
}

// A sparse mapping can split even an unaligned word across two pages.
func load8(p int64) int64 { return int64(read(p)[0]) }
func store8(p, v int64)   { write(p)[0] = byte(v) }
func loadWord(p, n int64) int64 {
	b := read(p)
	if int64(len(b)) < n {
		checkSpan(p, n)
		var word [8]byte
		k := copy(word[:], b)
		copy(word[k:n], read(p + int64(k))[:n-int64(k)])
		b = word[:]
	}
	switch n {
	case 2:
		return int64(binary.LittleEndian.Uint16(b))
	case 4:
		return int64(binary.LittleEndian.Uint32(b))
	default:
		return int64(binary.LittleEndian.Uint64(b))
	}
}
func load16(p int64) int64 { return loadWord(p, 2) }
func load32(p int64) int64 { return loadWord(p, 4) }
func load64(p int64) int64 { return loadWord(p, 8) }
func storeWord(p, v, n int64) {
	var word [8]byte
	binary.LittleEndian.PutUint64(word[:], uint64(v))
	putBytes(p, word[:n])
}
func store16(p, v int64) { storeWord(p, v, 2) }
func store32(p, v int64) { storeWord(p, v, 4) }
func store64(p, v int64) { storeWord(p, v, 8) }
func putBytes(p int64, src []byte) {
	if len(src) == 0 {
		return
	}
	b := write(p)
	if len(src) > len(b) {
		checkSpan(p, int64(len(src)))
	}
	for len(src) > 0 {
		k := copy(b, src)
		src = src[k:]
		p += int64(k)
		if len(src) > 0 {
			b = write(p)
		}
	}
}
func zeroBytes(p, n int64) {
	checkSpan(p, n)
	for n > 0 {
		b := write(p)
		k := min(n, int64(len(b)))
		clear(b[:k])
		p += k
		n -= k
	}
}
func cstr(p int64) string {
	start := p
	var buf []byte
	for {
		b := read(p)
		if i := bytes.IndexByte(b, 0); i >= 0 {
			return string(append(buf, b[:i]...))
		}
		p += int64(len(b))
		checkSpan(start, p-start+1)
		buf = append(buf, b...)
	}
}

func outOfMemory() {
	os.Stderr.WriteString("out of memory\n")
	os.Exit(71)
}

func start(ro string, entry func(int64) int64) {
	if !initImage(ro, os.Args, os.Environ()) {
		outOfMemory()
	}
	os.Exit(int(entry(capBase) & 255))
}

func initImage(ro string, args, env []string) bool {
	for _, m := range mappings {
		releaseRegion(m)
	}
	if mem != nil {
		releaseRegion(mapping{data: mem})
	}
	mem = nil
	mappings = nil
	capBase = (roBase + int64(len(ro)) + 7) &^ 7
	argv := capBase + 48
	// Getenv walks envp immediately after argv's terminating null pointer.
	envp := argv + 8*(int64(len(args))+1)
	p := envp + 8*(int64(len(env))+1)
	heap := p
	for _, vector := range [][]string{args, env} {
		for _, s := range vector {
			heap += int64(len(s)) + 1
		}
	}
	heap = pageRound(heap)
	const size = 1 << 20
	if heap+size > addressLimit {
		return false
	}
	var ok bool
	mem, ok = allocateRegion(0, heap+size)
	if !ok {
		return false
	}
	copy(mem[roBase:], ro)
	putVector := func(base int64, values []string) {
		for i, s := range values {
			store64(base+8*int64(i), p)
			copy(mem[p:], s)
			p += int64(len(s)) + 1
		}
	}
	putVector(argv, args)
	putVector(envp, env)
	// ovid/io.Cap: argc, argv, heap, used, size, maps.
	store64(capBase, int64(len(args)))
	store64(capBase+8, argv)
	store64(capBase+16, heap)
	store64(capBase+32, size)
	return true
}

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
var epoch = time.Now()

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
	// WASI has no mode argument for path_open and no chmod. Do not
	// create a private file with host-selected permissions.
	if runtime.GOOS == "wasip1" && flags&create != 0 && mode&07777 != 0666 {
		return -38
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
		if runtime.GOOS == "windows" {
			// Atomic writes retain the protected DACL even for public output.
			if file.private && (b == 0600 || b == 0644 || b == 0755) {
				return 0
			}
			return -38
		}
		if runtime.GOOS == "wasip1" {
			return -38
		}
		return status(file.Chmod(hostMode(b)))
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
		if runtime.GOOS == "wasip1" && c&07777 != 0777 {
			return -38
		}
		return status(os.Mkdir(cstr(b), hostMode(c)))
	}
	return -38 // ENOSYS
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
