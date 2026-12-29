//go:build linux || darwin || windows || wasip1

package guest

import (
	"bytes"
	"encoding/binary"
	"os"
	"runtime"
	"slices"
)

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
