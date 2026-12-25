package verify

import (
	"testing"
)

func computeElisionsFor(t *testing.T, src string) *ElisionPlan {
	t.Helper()
	needZ3(t)
	m := loadTestModule(t, map[string]string{"demo/main.ov": src})
	plan, err := ComputeElisions(m, nil, m.Prog, m.Entry+".main", Options{})
	if err != nil {
		t.Fatalf("ComputeElisions: %v", err)
	}
	return plan
}

func TestComputeElisions(t *testing.T) {
	t.Run("unconditional_proved_elided", func(t *testing.T) {
		src := `package demo
import ovid/io

func SafeAdd(x i64) i64 {
  if x >= 9223372036854775807 {
    return x
  }
  return x + 1
}

func main(io *ovid/io.Cap) i64 {
  var p i64 = ovid/io.Alloc(io, 8)
  store64(p, SafeAdd(41))
  return load64(p) - 42
}
`
		plan := computeElisionsFor(t, src)
		if !plan.Funcs["fn:demo.SafeAdd"] {
			t.Fatalf("expected SafeAdd to be elided, got %+v", plan)
		}
		if plan.Funcs["fn:demo.main"] {
			t.Fatalf("skipped main must not be elided, got %+v", plan)
		}
	})

	t.Run("requires_elided_when_all_callers_proved", func(t *testing.T) {
		src := `package demo
import ovid/io

// @requires 0 <= i && i < len(b)
func ByteAt(b bytes, i i64) i64 {
  return b[i]
}

func UseByteAt() i64 {
  return ByteAt("abc", 1)
}

func main(io *ovid/io.Cap) i64 {
  if UseByteAt() == 98 {
    return 0
  }
  return 1
}
`
		plan := computeElisionsFor(t, src)
		if !plan.Funcs["fn:demo.ByteAt"] {
			t.Fatalf("expected ByteAt (called only from proved UseByteAt) to be elided, got %+v", plan)
		}
		if !plan.Funcs["fn:demo.UseByteAt"] || !plan.Funcs["fn:demo.main"] {
			t.Fatalf("expected UseByteAt and main to be elided, got %+v", plan)
		}
	})

	t.Run("requires_not_elided_with_unverified_caller", func(t *testing.T) {
		src := `package demo
import ovid/io

// @requires 0 <= i && i < len(b)
func ByteAt(b bytes, i i64) i64 {
  return b[i]
}

func main(io *ovid/io.Cap) i64 {
  var p i64 = ovid/io.Alloc(io, 8)
  store64(p, 1)
  var idx i64 = load64(p)
  return ByteAt("abc", idx) - 98
}
`
		plan := computeElisionsFor(t, src)
		if plan.Funcs["fn:demo.ByteAt"] {
			t.Fatalf("ByteAt with @requires called from skipped main must NOT be elided, got %+v", plan)
		}
	})

	t.Run("requires_transitive_unverified_caller", func(t *testing.T) {
		src := `package demo
import ovid/io

// @requires x > 0 && x < 100
func Leaf(x i64) i64 {
  return x + 1
}

// @requires x > 0 && x < 50
func Mid(x i64) i64 {
  return Leaf(x)
}

func main(io *ovid/io.Cap) i64 {
  var p i64 = ovid/io.Alloc(io, 8)
  store64(p, 10)
  return Mid(load64(p))
}
`
		plan := computeElisionsFor(t, src)
		if plan.Funcs["fn:demo.Mid"] || plan.Funcs["fn:demo.Leaf"] {
			t.Fatalf("neither Mid nor Leaf should be elided when main is unverified, got %+v", plan)
		}
	})

	t.Run("unproved_ensures_blocks_caller_elision", func(t *testing.T) {
		src := `package demo
import ovid/io

// @ensures 0 <= result && result <= 10
func RawRead(p i64) i64 {
  var v i64 = load8(p)
  if v > 10 {
    return 10
  }
  return v
}

func Caller(p i64) i64 {
  var v i64 = RawRead(p)
  return v + 1
}

func main(io *ovid/io.Cap) i64 {
  var p i64 = ovid/io.Alloc(io, 8)
  store64(p, 5)
  return Caller(p) - 6
}
`
		plan := computeElisionsFor(t, src)
		if plan.Funcs["fn:demo.Caller"] {
			t.Fatalf("Caller relies on unproved @ensures of RawRead and must NOT be elided, got %+v", plan)
		}
	})

	t.Run("entry_main_with_requires_not_elided", func(t *testing.T) {
		src := `package demo
import ovid/io

// @requires 1 == 2
func main(io *ovid/io.Cap) i64 {
  var x i64 = 1
  return x + 1 - 2
}
`
		plan := computeElisionsFor(t, src)
		if plan.Funcs["fn:demo.main"] {
			t.Fatalf("entry main with @requires must NOT be elided, got %+v", plan)
		}
	})
}

func TestComputeElisionsPerStmt(t *testing.T) {
	t.Run("refuted_func_elides_proved_stmts_keeps_refuted", func(t *testing.T) {
		needZ3(t)
		src := `package demo
import ovid/io

const Lut [4]i64 = {10, 20, 30, 40}

func Mixed(s bytes, x i64, trap bool) i64 {
  var y i64 = 0
  if len(s) > 0 {
    var b i64 = s[0]
    if b >= 0 && b < 4 {
      y = Lut[b] + 5
    }
  }
  if trap {
    return x + 1
  }
  return y
}

func main(io *ovid/io.Cap) i64 {
  return Mixed("a", 0, false) - Mixed("a", 0, false)
}
`
		m := loadTestModule(t, map[string]string{"demo/main.ov": src})
		plan, err := ComputeElisions(m, nil, m.Prog, m.Entry+".main", Options{})
		if err != nil {
			t.Fatalf("ComputeElisions: %v", err)
		}
		if plan.Funcs["fn:demo.Mixed"] {
			t.Fatalf("Mixed has a refuted statement and must not be in plan.Funcs")
		}
		if plan.ElidedStmts == 0 {
			t.Fatalf("expected proved statements in Mixed to be in plan.Stmts, got %+v", plan)
		}
		// Find return x + 1 statement inside Mixed and confirm it is NOT elided.
		var unsafeRetID string
		for i := range m.Prog.Packages {
			for fi := range m.Prog.Packages[i].Funcs {
				fn := &m.Prog.Packages[i].Funcs[fi]
				if fn.Name != "Mixed" {
					continue
				}
				for _, s := range fn.Body {
					if s != nil && s.Op == "if" {
						for _, ts := range s.Then {
							if ts != nil && ts.Op == "return" {
								unsafeRetID = ts.ID
							}
						}
					}
				}
			}
		}
		if unsafeRetID == "" {
			t.Fatal("could not locate return x + 1 statement ID")
		}
		if plan.Stmts[unsafeRetID] {
			t.Fatalf("refuted statement %s must NOT be in plan.Stmts", unsafeRetID)
		}
	})

	t.Run("broken_invariant_disqualifies_stmt_elision", func(t *testing.T) {
		src := `package demo
import ovid/io

func BadInv(n i64) i64 {
  var safe i64 = 1 + 2
  var i i64 = 0
  // @invariant i < 0
  while i < n && i < 10 {
    i = i + 1
  }
  return safe + i
}

func main(io *ovid/io.Cap) i64 {
  return BadInv(3) - 6
}
`
		plan := computeElisionsFor(t, src)
		for stID := range plan.Stmts {
			if len(stID) > len("st:demo.BadInv:") && stID[:len("st:demo.BadInv:")] == "st:demo.BadInv:" {
				t.Fatalf("broken invariant must disqualify all stmts in BadInv, got %s", stID)
			}
		}
	})

	t.Run("broken_assert_disqualifies_stmt_elision", func(t *testing.T) {
		src := `package demo
import ovid/io

func BadAssert(x i64) i64 {
  var safe i64 = 1 + 2
  // @assert x > 0
  return safe
}

func main(io *ovid/io.Cap) i64 {
  return BadAssert(0) - 3
}
`
		plan := computeElisionsFor(t, src)
		for stID := range plan.Stmts {
			if len(stID) > len("st:demo.BadAssert:") && stID[:len("st:demo.BadAssert:")] == "st:demo.BadAssert:" {
				t.Fatalf("broken assert must disqualify all stmts in BadAssert, got %s", stID)
			}
		}
	})

	t.Run("broken_requires_disqualifies_stmt_elision", func(t *testing.T) {
		src := `package demo
import ovid/io

// @requires x > 0
func NeedPos(x i64) i64 {
  return x - 1
}

func BadCaller(x i64) i64 {
  var safe i64 = 1 + 2
  var r i64 = NeedPos(x)
  return safe + r
}

func main(io *ovid/io.Cap) i64 {
  return BadCaller(1) - 3
}
`
		plan := computeElisionsFor(t, src)
		for stID := range plan.Stmts {
			if len(stID) > len("st:demo.BadCaller:") && stID[:len("st:demo.BadCaller:")] == "st:demo.BadCaller:" {
				t.Fatalf("broken @requires must disqualify all stmts in BadCaller, got %s", stID)
			}
		}
	})

	t.Run("unproved_ensures_disqualifies_stmt_elision", func(t *testing.T) {
		src := `package demo
import ovid/io

// @ensures 0 <= result && result <= 10
func RawRead(p i64) i64 {
  var v i64 = load8(p)
  if v > 10 {
    return 10
  }
  return v
}

func PartialCaller(p i64, y i64) i64 {
  var safe i64 = 1 + 2
  var v i64 = RawRead(p)
  var z i64 = v + 1
  return y + z + safe
}

func main(io *ovid/io.Cap) i64 {
  var p i64 = ovid/io.Alloc(io, 8)
  store64(p, 5)
  return PartialCaller(p, 0) - 9
}
`
		plan := computeElisionsFor(t, src)
		for stID := range plan.Stmts {
			if len(stID) > len("st:demo.PartialCaller:") && stID[:len("st:demo.PartialCaller:")] == "st:demo.PartialCaller:" {
				t.Fatalf("unproved callee @ensures must disqualify stmts in PartialCaller, got %s", stID)
			}
		}
	})
}

func TestComputeElisionsStd(t *testing.T) {
	src := `package demo
import ovid/io
import ovid/mem
import ovid/http
import ovid/crypto

func CheckHelpers(io *ovid/io.Cap) i64 {
  if !ovid/mem.Eq("ok", "ok") {
    return 1
  }
  if !ovid/crypto.ConstEq("abc", "abc") {
    return 2
  }
  var c *ovid/http.Client = ovid/http.NewClient(io)
  if c == 0 as *ovid/http.Client {
    return 3
  }
  ovid/http.SetTimeoutMs(c, 5000)
  return 0
}

func main(io *ovid/io.Cap) i64 {
  return CheckHelpers(io)
}
`
	plan := computeElisionsFor(t, src)
	for _, fn := range []string{
		"fn:ovid/mem.Eq",
		"fn:ovid/crypto.ConstEq",
		"fn:ovid/http.SetTimeoutMs",
		"fn:demo.CheckHelpers",
	} {
		if !plan.Funcs[fn] {
			t.Fatalf("expected proved %s in plan.Funcs, got %+v", fn, plan)
		}
	}
	for _, skippedFn := range []string{
		"fn:ovid/io.Alloc",
		"fn:ovid/io.ReadFile",
	} {
		if plan.Funcs[skippedFn] {
			t.Fatalf("skipped %s must NOT be in plan.Funcs", skippedFn)
		}
	}
	if len(plan.ElidedFuncs) == 0 || plan.Proved == 0 {
		t.Fatalf("expected non-zero ElidedFuncs and Proved, got %+v", plan)
	}
}
