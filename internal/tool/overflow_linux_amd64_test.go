package tool

import (
	"bytes"
	"testing"
)

func TestOverflowTraps(t *testing.T) {
	needExec(t)
	src := `package demo
import ovid/io

func ParseDec(s bytes) i64 {
  var v i64 = 0
  var i i64 = 0
  while i < len(s) {
    v = (v * 10) + (s[i] - 48)
    i = i + 1
  }
  return v
}

func main(io *ovid/io.Cap) i64 {
  return ParseDec("9223372036854775808") & 127
}

func TestAddOverflow(io *ovid/io.Cap) i64 {
  var a i64 = 0x7FFFFFFFFFFFFFFF
  var b i64 = a + 1
  return b & 1
}

func TestSubOverflow(io *ovid/io.Cap) i64 {
  var a i64 = 1 << 63
  var b i64 = a - 1
  return b & 1
}

func TestMulOverflow(io *ovid/io.Cap) i64 {
  var a i64 = 0x7FFFFFFFFFFFFFFF
  var b i64 = a * 2
  return b & 1
}

func TestNegOverflow(io *ovid/io.Cap) i64 {
  var a i64 = 1 << 63
  var b i64 = -a
  return b & 1
}

func TestBoundsTrap(io *ovid/io.Cap) i64 {
  var b bytes = "hi"
  return b[10]
}
`
	dir := mkmod(t, demo(src))

	// run --json hits decimal parse overflow in ParseDec.
	rs, code := runJSON(t, dir, RunOpts{})
	r := rs[len(rs)-1]
	if code != ExitOK || r["ok"] != true || r["signal"] != "illegal instruction" {
		t.Fatalf("run: expected illegal instruction, got code=%d %v", code, r)
	}
	if r["hint"] != "signed i64 arithmetic overflow (+, -, *, or unary -)" {
		t.Fatalf("run: unexpected hint: %v", r)
	}
	at, _ := r["at"].(map[string]any)
	if at["id"] != "st:demo.ParseDec:4" {
		t.Fatalf("run: expected st:demo.ParseDec:4, got %v", at)
	}

	// test verifies each overflow test and distinguishes bounds traps.
	var tb bytes.Buffer
	tcode := TestWith(dir, TestOpts{}, &tb)
	trs := lines(t, tb.String())
	if tcode != ExitFail {
		t.Fatalf("test: expected ExitFail, got %d (%v)", tcode, trs)
	}
	byID := map[string]map[string]any{}
	for _, rec := range trs {
		if rec["fact"] == "test" {
			byID[rec["id"].(string)] = rec
		}
	}
	for _, id := range []string{"fn:demo.TestAddOverflow", "fn:demo.TestSubOverflow", "fn:demo.TestMulOverflow", "fn:demo.TestNegOverflow"} {
		rec := byID[id]
		if rec == nil || rec["signal"] != "illegal instruction" || rec["hint"] != "signed i64 arithmetic overflow (+, -, *, or unary -)" {
			t.Fatalf("%s: unexpected test record: %v", id, rec)
		}
	}
	brec := byID["fn:demo.TestBoundsTrap"]
	if brec == nil || brec["signal"] != "illegal instruction" || brec["hint"] != "index or slice bound out of range" {
		t.Fatalf("TestBoundsTrap: unexpected test record: %v", brec)
	}
}
