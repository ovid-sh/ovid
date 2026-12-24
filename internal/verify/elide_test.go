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
