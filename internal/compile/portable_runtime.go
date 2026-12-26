//go:build ignore

// Embedded in the generated program by portable.go.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"io"
	"math"
	"math/bits"
	"os"
	"time"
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

func read(p int64) []byte {
	if p < roBase {
		panic("invalid address")
	}
	return mem[p:]
}
func write(p int64) []byte {
	if p < capBase {
		panic("invalid write")
	}
	return mem[p:]
}
func load8(p int64) int64  { return int64(read(p)[0]) }
func load16(p int64) int64 { return int64(binary.LittleEndian.Uint16(read(p))) }
func load32(p int64) int64 { return int64(binary.LittleEndian.Uint32(read(p))) }
func load64(p int64) int64 { return int64(binary.LittleEndian.Uint64(read(p))) }
func store8(p, v int64)    { write(p)[0] = byte(v) }
func store16(p, v int64)   { binary.LittleEndian.PutUint16(write(p), uint16(v)) }
func store32(p, v int64)   { binary.LittleEndian.PutUint32(write(p), uint32(v)) }
func store64(p, v int64)   { binary.LittleEndian.PutUint64(write(p), uint64(v)) }
func cstr(p int64) string  { b := read(p); return string(b[:bytes.IndexByte(b, 0)]) }

func start(ro string, entry func(int64) int64) {
	capBase = (roBase + int64(len(ro)) + 7) &^ 7
	argc := int64(len(os.Args))
	argv := capBase + 48
	p := argv + 8*(argc+1)
	heap := p
	for _, arg := range os.Args {
		heap += int64(len(arg)) + 1
	}
	heap = (heap + 4095) &^ 4095
	const size = 8 << 20
	mem = make([]byte, heap+size)
	copy(mem[roBase:], ro)
	for i, arg := range os.Args {
		store64(argv+8*int64(i), p)
		copy(mem[p:], arg)
		p += int64(len(arg)) + 1
	}
	// ovid/io.Cap: argc, argv, heap, used, size, maps.
	store64(capBase, argc)
	store64(capBase+8, argv)
	store64(capBase+16, heap)
	store64(capBase+32, size)
	os.Exit(int(entry(capBase) & 255))
}

var files = map[int64]*os.File{0: os.Stdin, 1: os.Stdout, 2: os.Stderr}
var pending = map[int64][]os.DirEntry{}
var nextFD int64 = 3
var epoch = time.Now()

func status(err error) int64 {
	switch {
	case err == nil || err == io.EOF:
		return 0
	case os.IsNotExist(err):
		return -2
	case os.IsPermission(err):
		return -13
	case os.IsExist(err):
		return -17
	default:
		return -5
	}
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
		if c == 0 {
			return 0
		}
		var count int
		var err error
		switch n {
		case 0:
			count, err = file.Read(write(b)[:c])
		case 1:
			count, err = file.Write(read(b)[:c])
		case 17:
			count, err = file.ReadAt(write(b)[:c], d)
		case 18:
			count, err = file.WriteAt(read(b)[:c], d)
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
		delete(pending, a)
		return status(file.Close())
	case 5, 262:
		var info os.FileInfo
		var err error
		if n == 5 {
			info, err = file.Stat()
		} else {
			info, err = os.Stat(cstr(b))
			b = c
		}
		if err != nil {
			return status(err)
		}
		clear(write(b)[:144])
		mode := int64(0100000)
		if info.IsDir() {
			mode = 0040000
		}
		store32(b+24, mode|int64(info.Mode().Perm()))
		store64(b+48, info.Size())
		return 0
	case 9: // anonymous mmap
		if d&32 == 0 {
			return -38
		}
		p := int64(len(mem))
		if b <= 0 || b > 1<<30-p {
			return -12
		}
		mem = append(mem, make([]byte, b)...)
		return p
	case 11: // ResetHeap unmaps in reverse allocation order
		if a < capBase || b <= 0 || a != int64(len(mem))-b {
			return -22
		}
		mem = mem[:a:a]
		return 0
	case 28:
		clear(write(a)[:b])
		return 0
	case 39:
		return int64(os.Getpid())
	case 60:
		os.Exit(int(a & 255))
	case 74, 75:
		return status(file.Sync())
	case 77:
		return status(file.Truncate(b))
	case 82:
		return status(os.Rename(cstr(a), cstr(b)))
	case 87:
		path := cstr(a)
		info, err := os.Lstat(path)
		if err != nil {
			return status(err)
		}
		if info.IsDir() {
			return -21
		}
		return status(os.Remove(path))
	case 91:
		return status(file.Chmod(os.FileMode(b)))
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
		flags := int(c & 3)
		if c&64 != 0 {
			flags |= os.O_CREATE
		}
		if c&128 != 0 {
			flags |= os.O_EXCL
		}
		if c&512 != 0 {
			flags |= os.O_TRUNC
		}
		opened, err := os.OpenFile(cstr(b), flags, os.FileMode(d))
		if err != nil {
			return status(err)
		}
		fd := nextFD
		nextFD++
		files[fd] = opened
		return fd
	case 318:
		count, err := rand.Read(write(a)[:b])
		if err != nil {
			return status(err)
		}
		return int64(count)
	case 258:
		return status(os.Mkdir(cstr(b), os.FileMode(c)))
	}
	return -38 // ENOSYS
}

// Getdents uses packed linux_dirent64 records even on other hosts.
// Keep the unread tail of a batch for the next call on this descriptor.
func getdents(fd, p, size int64) int64 {
	entries := pending[fd]
	if len(entries) == 0 {
		var err error
		entries, err = files[fd].ReadDir(128)
		if len(entries) == 0 {
			return status(err)
		}
	}
	var used int64
	for len(entries) > 0 {
		entry := entries[0]
		name := entry.Name()
		n := (int64(len(name)) + 20 + 7) &^ 7
		if n > size-used {
			break
		}
		at := p + used
		clear(write(at)[:n])
		store16(at+16, n)
		switch {
		case entry.IsDir():
			store8(at+18, 4)
		case entry.Type()&os.ModeSymlink != 0:
			store8(at+18, 10)
		case entry.Type().IsRegular():
			store8(at+18, 8)
		}
		copy(write(at+19), name)
		used += n
		entries = entries[1:]
	}
	pending[fd] = entries
	if used == 0 {
		return -22
	}
	return used
}
