package verify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"ovid/internal/check"
	"ovid/internal/module"
)

func loadTestModule(t *testing.T, files map[string]string) *module.Module {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files["ovid.mod"]; !ok {
		files["ovid.mod"] = "module demo\nentry demo\n"
	}
	for rel, src := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := module.Load(dir)
	if err != nil {
		t.Fatalf("module.Load: %v", err)
	}
	if len(m.Errors) > 0 {
		t.Fatalf("syntax errors: %+v", m.Errors)
	}
	cr := check.Errors(m.Prog)
	if len(cr.Issues) > 0 {
		t.Fatalf("check errors: %+v", cr.Issues)
	}
	return m
}

func verifyMap(t *testing.T, files map[string]string) map[string]FuncResult {
	t.Helper()
	needZ3(t)
	m := loadTestModule(t, files)
	res, err := VerifyModule(m, Options{}, false)
	if err != nil {
		t.Fatalf("VerifyModule: %v", err)
	}
	out := map[string]FuncResult{}
	for _, r := range res {
		b, _ := json.Marshal(r)
		t.Logf("%s", b)
		out[r.Func] = r
	}
	return out
}

func needZ3(t *testing.T) {
	t.Helper()
	if _, err := FindZ3(""); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("z3 required in CI: %v", err)
		}
		t.Skipf("z3 not found; install z3 or set OVID_Z3 (%v)", err)
	}
}

func TestVerifyParseDec(t *testing.T) {
	src := `package demo
import ovid/io

// ParseDecBuggy omits overflow checks completely (like 4/5 Haiku runs in 12-sortn).
// @ensures err != 0 || result >= 0
func ParseDecBuggy(s bytes) (i64, i64) {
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
    v = (v * 10) + d
    i = i + 1
  }
  return v, 0
}

// ParseDecSubtleBug checks v > MaxInt64/10, missing the last digit 8/9 when v == MaxInt64/10 (Haiku run 1).
// @ensures err != 0 || result >= 0
func ParseDecSubtleBug(s bytes) (i64, i64) {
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
    if v > 922337203685477580 {
      return 0, 1
    }
    v = (v * 10) + d
    i = i + 1
  }
  return v, 0
}

// ParseDecSafe checks both quotient boundary and last digit <= 7.
// @ensures err != 0 || result >= 0
func ParseDecSafe(s bytes) (i64, i64) {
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

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})

	if r := res["fn:demo.ParseDecBuggy"]; r.Status != "refuted" {
		t.Fatalf("ParseDecBuggy: want refuted, got %+v", r)
	}
	rSubtle := res["fn:demo.ParseDecSubtleBug"]
	if rSubtle.Status != "refuted" || len(rSubtle.Failures) == 0 || rSubtle.Failures[0].Kind != "overflow" {
		t.Fatalf("ParseDecSubtleBug: want refuted overflow, got %+v", rSubtle)
	}
	if rSubtle.Failures[0].Counterexample["v"] != "922337203685477580" {
		t.Fatalf("ParseDecSubtleBug: expected v=922337203685477580 counterexample, got %+v", rSubtle.Failures[0].Counterexample)
	}
	if r := res["fn:demo.ParseDecSafe"]; r.Status != "proved" {
		t.Fatalf("ParseDecSafe: want proved, got %+v", r)
	}
}

func TestVerifyBinarySearch(t *testing.T) {
	src := `package demo
import ovid/io

// BinarySearchBuggy computes (lo + hi) / 2, which overflows when lo + hi > MaxInt64.
func BinarySearchBuggy(b bytes, target i64) i64 {
  var lo i64 = 0
  var hi i64 = len(b)
  // @invariant 0 <= lo && lo <= hi && hi <= len(b)
  while lo < hi {
    var mid i64 = (lo + hi) / 2
    if b[mid] == target {
      return mid
    }
    if b[mid] < target {
      lo = mid + 1
    } else {
      hi = mid
    }
  }
  return -1
}

// BinarySearchSafe proves no overflow, no bounds failure, and postcondition on found index.
// @ensures result == -1 || (0 <= result && result < len(b) && b[result] == target)
func BinarySearchSafe(b bytes, target i64) i64 {
  var lo i64 = 0
  var hi i64 = len(b)
  // @invariant 0 <= lo && lo <= hi && hi <= len(b)
  while lo < hi {
    var mid i64 = lo + ((hi - lo) / 2)
    if b[mid] == target {
      return mid
    }
    if b[mid] < target {
      lo = mid + 1
    } else {
      hi = mid
    }
  }
  return -1
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})

	if r := res["fn:demo.BinarySearchBuggy"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "overflow" {
		t.Fatalf("BinarySearchBuggy: want refuted overflow, got %+v", r)
	}
	if r := res["fn:demo.BinarySearchSafe"]; r.Status != "proved" {
		t.Fatalf("BinarySearchSafe: want proved, got %+v", r)
	}
}

func TestVerifyAbsAndClamp(t *testing.T) {
	src := `package demo
import ovid/io

func AbsBuggy(x i64) i64 {
  if x < 0 {
    return -x
  }
  return x
}

// @requires x > (-9223372036854775807) - 1
// @ensures result >= 0
func AbsSafe(x i64) i64 {
  if x < 0 {
    return -x
  }
  return x
}

// @requires lo <= hi
// @ensures lo <= result && result <= hi
func Clamp(x i64, lo i64, hi i64) i64 {
  if x < lo {
    return lo
  }
  if x > hi {
    return hi
  }
  return x
}

func BadClampCaller(x i64) i64 {
  return Clamp(x, 10, 5)
}

func GoodClampCaller(x i64) i64 {
  var c i64 = Clamp(x, 0, 100)
  // @assert 0 <= c && c <= 100
  return c
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})

	rAbsBug := res["fn:demo.AbsBuggy"]
	if rAbsBug.Status != "refuted" || len(rAbsBug.Failures) == 0 || rAbsBug.Failures[0].Counterexample["x"] != "-9223372036854775808" {
		t.Fatalf("AbsBuggy: want refuted with x=-9223372036854775808, got %+v", rAbsBug)
	}
	if r := res["fn:demo.AbsSafe"]; r.Status != "proved" {
		t.Fatalf("AbsSafe: want proved, got %+v", r)
	}
	if r := res["fn:demo.Clamp"]; r.Status != "proved" {
		t.Fatalf("Clamp: want proved, got %+v", r)
	}
	if r := res["fn:demo.BadClampCaller"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "requires" {
		t.Fatalf("BadClampCaller: want refuted requires, got %+v", r)
	}
	if r := res["fn:demo.GoodClampCaller"]; r.Status != "proved" {
		t.Fatalf("GoodClampCaller: want proved, got %+v", r)
	}
}

func TestVerifyTrim(t *testing.T) {
	src := `package demo
import ovid/io

// @ensures len(result) >= 0 && len(result) <= len(s)
// @ensures len(result) == 0 || result[0] != 32
func Trim(s bytes) bytes {
  var i i64 = 0
  // @invariant 0 <= i && i <= len(s)
  while i < len(s) && s[i] == 32 {
    i = i + 1
  }
  return s[i:len(s)]
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})
	if r := res["fn:demo.Trim"]; r.Status != "proved" {
		t.Fatalf("Trim: want proved, got %+v", r)
	}
}

func TestVerifyRealOvidCode(t *testing.T) {
	needZ3(t)
	progDir, err := filepath.Abs("../../prog")
	if err != nil {
		t.Fatal(err)
	}
	m, err := module.LoadBuild(progDir)
	if err != nil {
		t.Fatalf("module.LoadBuild(prog): %v", err)
	}
	results, err := VerifyModule(m, Options{TimeoutMS: 2000}, true)
	if err != nil {
		t.Fatalf("VerifyModule: %v", err)
	}

	counts := map[string]int{}
	skipReasons := map[string]int{}
	var provedFuncs []string
	var refutedFuncs []FuncResult
	var totalMS int64
	byID := map[string]FuncResult{}

	for _, r := range results {
		counts[r.Status]++
		totalMS += r.MS
		byID[r.Func] = r
		switch r.Status {
		case "proved":
			provedFuncs = append(provedFuncs, r.Func)
		case "refuted":
			refutedFuncs = append(refutedFuncs, r)
		case "skipped":
			skipReasons[r.SkipReason]++
		}
	}
	sort.Strings(provedFuncs)
	t.Logf("prog/+std/ scan: total=%d proved=%d refuted=%d unknown=%d skipped=%d total_ms=%d",
		len(results), counts["proved"], counts["refuted"], counts["unknown"], counts["skipped"], totalMS)
	t.Logf("proved (0 annotations): %v", provedFuncs)
	for _, rf := range refutedFuncs {
		b, _ := json.Marshal(rf)
		t.Logf("refuted in prog/std: %s", b)
	}
	type kv struct {
		k string
		n int
	}
	var reasons []kv
	for k, n := range skipReasons {
		reasons = append(reasons, kv{k, n})
	}
	sort.Slice(reasons, func(i, j int) bool { return reasons[i].n > reasons[j].n })
	t.Logf("skip reasons: %+v", reasons)

	for _, id := range []string{
		"fn:ovid/crypto.shaHexDig",
		"fn:ovid/crypto.shaAdd32",
		"fn:ovid/io.Code",
		"fn:ovid/io.ErrText",
		"fn:ovid/io.DirLen",
		"fn:ovid/io.Write",
		"fn:ovid/mem.Eq",
		"fn:ovid/mem.EqC",
		"fn:ovid/mem.WBytes",
		"fn:ovid/asm.RodataVAddr",
		"fn:ovid/asm.PutU64",
		"fn:ovid/cg.CalleeReg",
		"fn:ovid/cg.TempCand",
		"fn:ovid/parse.ValidUtf8",
	} {
		if r, ok := byID[id]; !ok || r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v (present=%v)", id, r, ok)
		}
	}
}

func TestVerifyHttpStd(t *testing.T) {
	needZ3(t)
	m := loadTestModule(t, map[string]string{
		"demo/main.ov": `package demo
import ovid/io
import ovid/http

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
	})
	results, err := VerifyModule(m, Options{TimeoutMS: 2000}, true)
	if err != nil {
		t.Fatalf("VerifyModule: %v", err)
	}
	byID := map[string]FuncResult{}
	for _, r := range results {
		byID[r.Func] = r
	}
	for _, id := range []string{
		"fn:ovid/http.Method",
		"fn:ovid/http.Path",
		"fn:ovid/http.Query",
		"fn:ovid/http.Body",
		"fn:ovid/http.Err",
		"fn:ovid/http.SetStatus",
		"fn:ovid/http.Status",
	} {
		if r, ok := byID[id]; !ok || r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v (present=%v)", id, r, ok)
		}
	}
}

func TestVerifyWrapping(t *testing.T) {
	src := `package demo
import ovid/io

func WrapAny(a i64, b i64) i64 {
  var x i64 = wadd(a, b)
  var y i64 = wsub(x, b)
  return wmul(y, a)
}

// @ensures result == -9223372036854775807 - 1
func WrapAddEdge() i64 {
  return wadd(9223372036854775807, 1)
}

// @ensures result == 9223372036854775807
func WrapSubEdge() i64 {
  return wsub(-9223372036854775807 - 1, 1)
}

// @ensures result == -2
func WrapMulEdge() i64 {
  return wmul(9223372036854775807, 2)
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})
	for _, fn := range []string{"fn:demo.WrapAny", "fn:demo.WrapAddEdge", "fn:demo.WrapSubEdge", "fn:demo.WrapMulEdge"} {
		if r := res[fn]; r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v", fn, r)
		}
	}
}

func TestVerifyStructHeap(t *testing.T) {
	src := `package demo
import ovid/io

type Pair struct {
  a i64
  b i64
  tag bytes
}

func UncheckedRead(p *Pair) i64 {
  return p.a
}

func GuardedRead(p *Pair) i64 {
  if p == 0 as *Pair {
    return 0
  }
  return p.a
}

// @requires p != 0 as *Pair
func WriteAndCheck(p *Pair, x i64) i64 {
  var origB i64 = p.b
  p.a = x
  // @assert p.a == x
  // @assert p.b == origB
  return p.a
}

// @requires p != 0 as *Pair
func BranchMerge(p *Pair, cond bool) i64 {
  if cond {
    p.a = 10
  } else {
    p.a = 20
  }
  // @assert p.a == 10 || p.a == 20
  return p.a
}

// @requires p != 0 as *Pair
// @ensures len(result) <= len(p.tag)
func PureSliceTag(p *Pair) bytes {
  if len(p.tag) > 0 {
    return p.tag[0:len(p.tag) - 1]
  }
  return p.tag
}

// @requires p != 0 as *Pair
func UsePureHelper(p *Pair) i64 {
  var t bytes = p.tag
  var sub bytes = PureSliceTag(p)
  // @assert len(sub) <= len(t)
  return len(sub)
}

// @requires p != 0 as *Pair
func MutateA(p *Pair, v i64) i64 {
  p.a = v
  return 0
}

// @requires p != 0 as *Pair
func HavocAfterCall(p *Pair) i64 {
  p.a = 1
  MutateA(p, 2)
  // @assert p.a == 1
  return p.a
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})
	if r := res["fn:demo.UncheckedRead"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "null_deref" {
		t.Fatalf("UncheckedRead: want refuted null_deref, got %+v", r)
	}
	for _, fn := range []string{"fn:demo.GuardedRead", "fn:demo.WriteAndCheck", "fn:demo.BranchMerge", "fn:demo.PureSliceTag", "fn:demo.UsePureHelper"} {
		if r := res[fn]; r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v", fn, r)
		}
	}
	if r := res["fn:demo.HavocAfterCall"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "assert" {
		t.Fatalf("HavocAfterCall: want refuted assert, got %+v", r)
	}
}

func TestVerifyBitwise(t *testing.T) {
	src := `package demo
import ovid/io

func XorSelf(x i64) i64 {
  var z i64 = x ^ x
  // @assert z == 0
  return z
}

func Absorb(x i64, y i64) i64 {
  var z i64 = (x | y) & x
  // @assert z == x
  return z
}

func BnotIdentity(x i64) i64 {
  var z i64 = ^x
  // @assert z == -1 - x
  return z
}

func PackU16(x i64, y i64) i64 {
  var z i64 = ((x & 255) << 8) | (y & 255)
  // @assert 0 <= z && z <= 65535
  return z
}

func UdivBuggy(a i64, b i64) i64 {
  return udiv(a, b)
}

// @requires b != 0
func UdivSafe(a i64, b i64) i64 {
  return udiv(a, b)
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})
	for _, fn := range []string{"fn:demo.XorSelf", "fn:demo.Absorb", "fn:demo.BnotIdentity", "fn:demo.PackU16", "fn:demo.UdivSafe"} {
		if r := res[fn]; r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v", fn, r)
		}
	}
	if r := res["fn:demo.UdivBuggy"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "div_zero" || r.Failures[0].Hint == "" {
		t.Fatalf("UdivBuggy: want refuted div_zero with hint, got %+v", r)
	}
}

func TestVerifyLowLevelBuiltins(t *testing.T) {
	src := `package demo
import ovid/io

type Rec struct {
  a i64
  flag bool
  buf bytes
  next *Rec
}

type Other struct {
  v i64
}

func BytesNeg(p i64, n i64) i64 {
  var b bytes = bytes(p, n)
  return len(b)
}

// @requires n >= 0 && i >= 0 && i < n
func BytesSafe(p i64, n i64, i i64) i64 {
  var b bytes = bytes(p, n)
  // @assert len(b) == n
  return b[i]
}

func PtrSliceBug(b bytes) i64 {
  return ptr(b[0:1])
}

// @requires len(b) >= 1
func PtrSliceSafe(b bytes) i64 {
  return ptr(b[0:1])
}

func CheckMeta() i64 {
  var sz i64 = sizeof(Rec)
  var sl i64 = strlen("hello")
  var sp i64 = strptr("hello")
  // @assert sz == 40
  // @assert sl == 5
  // @assert sp != 0
  return sz + sl
}

func CastUncheckedDeref(x i64) i64 {
  var r *Rec = x as *Rec
  return r.a
}

// @requires x != 0
func CastCheckedDeref(x i64) i64 {
  var r *Rec = x as *Rec
  var back i64 = r as i64
  var b bool = true
  var bi i64 = b as i64
  var bb bool = bi as bool
  // @assert bi == 1 && bb && back == x
  return r.a
}

func CastPunningSkip(r *Rec) *Other {
  return (r as *Other)
}

// @requires 0 <= x && x <= 65535
func CheckBswap(x i64, y i64) i64 {
  var a i64 = bswap16(x)
  var b i64 = bswap16(a)
  var c i64 = bswap32(0x12345678)
  var d i64 = bswap64(bswap64(y))
  var e i64 = bswap16(0x1234)
  // @assert b == x
  // @assert 0 <= a && a <= 65535
  // @assert c == 0x78563412
  // @assert d == y
  // @assert e == 0x3412
  return a + c
}

func CheckUmulhi(x i64) i64 {
  var z i64 = umulhi(0, x)
  var m i64 = umulhi(-1, 2)
  // @assert z == 0 && m == 1
  return z + m
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})
	if r := res["fn:demo.BytesNeg"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "bounds" || r.Failures[0].Hint == "" {
		t.Fatalf("BytesNeg: want refuted bounds with hint, got %+v", r)
	}
	if r := res["fn:demo.PtrSliceBug"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "bounds" || r.Failures[0].Hint == "" {
		t.Fatalf("PtrSliceBug: want refuted bounds with hint, got %+v", r)
	}
	if r := res["fn:demo.CastUncheckedDeref"]; r.Status != "refuted" || len(r.Failures) == 0 || r.Failures[0].Kind != "null_deref" || r.Failures[0].Hint == "" {
		t.Fatalf("CastUncheckedDeref: want refuted null_deref with hint, got %+v", r)
	}
	if r := res["fn:demo.CastPunningSkip"]; r.Status != "skipped" {
		t.Fatalf("CastPunningSkip: want skipped, got %+v", r)
	}
	for _, fn := range []string{
		"fn:demo.BytesSafe",
		"fn:demo.PtrSliceSafe",
		"fn:demo.CheckMeta",
		"fn:demo.CastCheckedDeref",
		"fn:demo.CheckBswap",
		"fn:demo.CheckUmulhi",
	} {
		if r := res[fn]; r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v", fn, r)
		}
	}
}

func TestVerifyVar2DiscardFirst(t *testing.T) {
	src := `package demo
import ovid/io

// @ensures len(result) == len(s) && ((len(s) == 0 && err == 1) || (len(s) > 0 && err == 0))
func NeedNonEmpty(s bytes) (bytes, i64) {
  if len(s) == 0 {
    return bytes(0, 0), 1
  }
  return s, 0
}

// @ensures result == 0 || result == 1
func DiscardFirst(s bytes) i64 {
  var _, err i64 = NeedNonEmpty(s)
  return err
}

// @ensures result == 0 || result == len(s)
func DiscardSecond(s bytes) i64 {
  var b bytes, _ = NeedNonEmpty(s)
  return len(b)
}

func main(io *ovid/io.Cap) i64 {
  return DiscardFirst("ok") + DiscardSecond("ok") - 2
}
`
	res := verifyMap(t, map[string]string{"demo/main.ov": src})
	for _, fn := range []string{
		"fn:demo.NeedNonEmpty",
		"fn:demo.DiscardFirst",
		"fn:demo.DiscardSecond",
		"fn:demo.main",
	} {
		if r := res[fn]; r.Status != "proved" {
			t.Fatalf("%s: want proved, got %+v", fn, r)
		}
	}
}

func TestStdParsersVerified(t *testing.T) {
	needZ3(t)
	m := loadTestModule(t, map[string]string{
		"demo/main.ov": `package demo
import ovid/io
import ovid/http
import ovid/crypto
import ovid/tls

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
	})
	ms, err := ExtractModuleSpecs(m)
	if err != nil {
		t.Fatalf("ExtractModuleSpecs: %v", err)
	}

	wantFuncs := []string{
		// ovid/io DNS & IPv4 parsers
		"fn:ovid/io.ParseIPv4",
		"fn:ovid/io.eqFoldASCII",
		"fn:ovid/io.LookupHosts",
		"fn:ovid/io.skipDNSName",
		"fn:ovid/io.u16BE",
		"fn:ovid/io.parseDNSResp",
		// ovid/http request, reply, URL, header & chunked framing parsers
		"fn:ovid/http.lineEnd",
		"fn:ovid/http.findHeader",
		"fn:ovid/http.value",
		"fn:ovid/http.lowerEq",
		"fn:ovid/http.validName",
		"fn:ovid/http.validValue",
		"fn:ovid/http.parseLen",
		"fn:ovid/http.findHeadEnd",
		"fn:ovid/http.validHostname",
		"fn:ovid/http.hexVal",
		"fn:ovid/http.ParseURL",
		"fn:ovid/http.decodeChunked",
		"fn:ovid/http.resolveLocation",
		"fn:ovid/http.isRedirectStatus",
		"fn:ovid/http.nextHeaders",
		"fn:ovid/http.parseReply",
		"fn:ovid/http.Parse",
		"fn:ovid/http.parse",
		// ovid/crypto ASN.1 DER, PEM/Base64, time, RFC 6125 hostname & chain policy parsers
		"fn:ovid/crypto.asnRead",
		"fn:ovid/crypto.asnExpect",
		"fn:ovid/crypto.dec2",
		"fn:ovid/crypto.isLeapYear",
		"fn:ovid/crypto.monthDays",
		"fn:ovid/crypto.parseASN1Time",
		"fn:ovid/crypto.b64Val",
		"fn:ovid/crypto.decodeBase64",
		"fn:ovid/crypto.trimCR",
		"fn:ovid/crypto.foldASCII",
		"fn:ovid/crypto.eqFoldASCII",
		"fn:ovid/crypto.countDots",
		"fn:ovid/crypto.matchDNSName",
		"fn:ovid/crypto.CertMatchHost",
		"fn:ovid/crypto.parsePSSParams",
		"fn:ovid/crypto.parseSigAlgID",
		"fn:ovid/crypto.isRootAllowed",
		"fn:ovid/crypto.isInterAllowed",
		"fn:ovid/crypto.LoadCertChainPEM",
		"fn:ovid/crypto.LoadPrivateKeyPEM",
		// ovid/tls RFC 8446 wire & handshake parsers
		"fn:ovid/tls.u16",
		"fn:ovid/tls.u24",
		"fn:ovid/tls.recordNonce",
		"fn:ovid/tls.parseServerHello",
		"fn:ovid/tls.parseCertificateList",
		"fn:ovid/tls.parseClientHello",
	}

	wantSet := make(map[string]bool, len(wantFuncs))
	var targets []FuncTarget
	for _, id := range wantFuncs {
		wantSet[id] = true
	}
	for pi := range m.Prog.Packages {
		pkg := &m.Prog.Packages[pi]
		for fi := range pkg.Funcs {
			fn := &pkg.Funcs[fi]
			if wantSet[fn.ID] {
				targets = append(targets, FuncTarget{Pkg: pkg, Fn: fn})
			}
		}
	}
	if len(targets) != len(wantFuncs) {
		t.Fatalf("resolved %d std parser targets, want %d", len(targets), len(wantFuncs))
	}

	// Shared Nix runners can take more than two seconds on a single
	// parser proof. Keep requiring every target to be proved below.
	results, err := VerifyFuncs(m, ms, targets, Options{TimeoutMS: 15000})
	if err != nil {
		t.Fatalf("VerifyFuncs: %v", err)
	}
	byID := make(map[string]FuncResult, len(results))
	for _, r := range results {
		byID[r.Func] = r
	}
	for _, id := range wantFuncs {
		r, ok := byID[id]
		if !ok || r.Status != "proved" || len(r.Failures) > 0 {
			b, _ := json.Marshal(r)
			t.Fatalf("%s: want proved with 0 failures, got %s (present=%v)", id, b, ok)
		}
	}
}
