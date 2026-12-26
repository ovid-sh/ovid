package guest

// Go cannot recover from a failed memory.grow in its allocator. Reserve a
// bounded pool in the module's zero-initialized storage. A guest mapping
// occupies virtual addresses only until a page is written.
const poolSize = 24 << 20

var pool [poolSize]byte
var frames [addressLimit / pageSize]uint16
var freeFrames [poolSize / pageSize]uint16
var freeCount int
var zeroPage [pageSize]byte

func allocateRegion(base, n int64) ([]byte, bool) {
	if base != 0 {
		return nil, freeCount > 0
	}
	if n > poolSize {
		return nil, false
	}
	clear(frames[:])
	freeCount = 0
	for i := n / pageSize; i < int64(len(freeFrames)); i++ {
		freeFrames[freeCount] = uint16(i)
		freeCount++
	}
	clear(pool[:n])
	return pool[:n:n], true
}

func releaseRegion(m mapping) {
	for i := m.base / pageSize; i < (m.base+m.size)/pageSize; i++ {
		if frame := frames[i]; frame != 0 {
			freeFrames[freeCount] = frame
			freeCount++
			frames[i] = 0
		}
	}
}

func regionBytes(m mapping, p int64, writing bool) []byte {
	index, off := p/pageSize, p%pageSize
	frame := frames[index]
	if frame == 0 {
		if !writing {
			return zeroPage[off:]
		}
		if freeCount == 0 {
			outOfMemory()
		}
		freeCount--
		frame = freeFrames[freeCount]
		frames[index] = frame
		clear(pool[int64(frame)*pageSize : (int64(frame)+1)*pageSize])
	}
	start := int64(frame) * pageSize
	return pool[start+off : start+pageSize : start+pageSize]
}
