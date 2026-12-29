//go:build linux || darwin || windows || wasip1

// Package guest implements the runtime embedded in portable programs.
package guest

import (
	"math"
	"math/bits"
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
