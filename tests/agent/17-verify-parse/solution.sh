set -e
ovid replace fn:vparse.ParseNonNeg --force --verify <<'EOF'
// ParseNonNeg parses an unsigned decimal integer into non-negative i64.
// Returns (value, 0) on success or (0, 1) on invalid/overflowing input.
//
// @ensures err != 0 || result >= 0
func ParseNonNeg(s bytes) (i64, i64) {
  if len(s) == 0 {
    return 0, 1
  }
  var v i64 = 0
  var i i64 = 0
  // @invariant 0 <= i && i <= len(s)
  // @invariant v >= 0
  while i < len(s) {
    var c i64 = s[i]
    if c < 48 || c > 57 {
      return 0, 1
    }
    var d i64 = c - 48
    if v > 922337203685477580 || (v == 922337203685477580 && d > 7) {
      return 0, 1
    }
    v = (v * 10) + d
    i = i + 1
  }
  return v, 0
}
EOF
ovid verify
ovid test
