package tool

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ovid/internal/verify"
)

func needZ3(t *testing.T) {
	t.Helper()
	if _, err := verify.FindZ3(""); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("z3 required in CI: %v", err)
		}
		t.Skipf("z3 not found; install z3 or set OVID_Z3 (%v)", err)
	}
}

func TestVerifyCommand(t *testing.T) {
	t.Run("proved", func(t *testing.T) {
		needZ3(t)
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
import ovid/io

// @requires 0 <= x && x <= 100
// @ensures result == x + 1
func Inc(x i64) i64 {
  return x + 1
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
		})
		var buf bytes.Buffer
		code := Verify(dir, VerifyOpts{}, &buf)
		if code != ExitOK {
			t.Fatalf("Verify exit=%d, out:\n%s", code, buf.String())
		}
		rs := lines(t, buf.String())
		if len(rs) < 2 {
			t.Fatalf("expected verify and summary records, got:\n%s", buf.String())
		}
		var sawInc bool
		for _, r := range rs[:len(rs)-1] {
			if r["fact"] == "verify" && r["func"] == "fn:demo.Inc" {
				sawInc = true
				if r["status"] != "proved" {
					t.Fatalf("Inc status=%v, want proved", r["status"])
				}
			}
		}
		if !sawInc {
			t.Fatalf("missing fn:demo.Inc record in:\n%s", buf.String())
		}
		sum := rs[len(rs)-1]
		if sum["fact"] != "summary" || sum["ok"] != true || sum["proved"] != float64(2) || sum["refuted"] != float64(0) {
			t.Fatalf("unexpected summary: %v", sum)
		}
	})

	t.Run("refuted", func(t *testing.T) {
		needZ3(t)
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
import ovid/io

func BadAdd(a i64, b i64) i64 {
  return a + b
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
		})
		var buf bytes.Buffer
		code := Verify(dir, VerifyOpts{}, &buf)
		if code != ExitFail {
			t.Fatalf("Verify exit=%d, want %d; out:\n%s", code, ExitFail, buf.String())
		}
		rs := lines(t, buf.String())
		var sawBad bool
		for _, r := range rs[:len(rs)-1] {
			if r["fact"] == "verify" && r["func"] == "fn:demo.BadAdd" {
				sawBad = true
				if r["status"] != "refuted" {
					t.Fatalf("BadAdd status=%v, want refuted", r["status"])
				}
				fs, ok := r["failures"].([]any)
				if !ok || len(fs) == 0 {
					t.Fatalf("BadAdd missing failures: %v", r)
				}
				f0 := fs[0].(map[string]any)
				ce, ok := f0["counterexample"].(map[string]any)
				if !ok || len(ce) == 0 {
					t.Fatalf("BadAdd missing counterexample: %v", f0)
				}
			}
		}
		if !sawBad {
			t.Fatalf("missing fn:demo.BadAdd record in:\n%s", buf.String())
		}
		sum := rs[len(rs)-1]
		if sum["fact"] != "summary" || sum["ok"] != false || sum["refuted"] != float64(1) {
			t.Fatalf("unexpected summary: %v", sum)
		}
	})

	t.Run("filter_and_not_found", func(t *testing.T) {
		needZ3(t)
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
import ovid/io

// @requires 0 <= x && x <= 10
func Safe(x i64) i64 {
  return x + 1
}

func Unsafe(x i64) i64 {
  return x + 1
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
		})
		var buf bytes.Buffer
		code := Verify(dir, VerifyOpts{Pkg: "demo", Func: "Safe"}, &buf)
		if code != ExitOK {
			t.Fatalf("Verify filtered Safe exit=%d, out:\n%s", code, buf.String())
		}
		rs := lines(t, buf.String())
		if len(rs) != 2 || rs[0]["func"] != "fn:demo.Safe" || rs[1]["proved"] != float64(1) {
			t.Fatalf("unexpected filtered output: %s", buf.String())
		}

		buf.Reset()
		code = Verify(dir, VerifyOpts{Func: "DoesNotExist"}, &buf)
		if code != ExitFail {
			t.Fatalf("Verify unmatched filter exit=%d, want %d", code, ExitFail)
		}
		sum := last(t, buf.String())
		if sum["ok"] != false || sum["error"] != "not_found" {
			t.Fatalf("unexpected not_found response: %v", sum)
		}
	})

	t.Run("check_error", func(t *testing.T) {
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
func main() i64 {
  return "bad"
}
`,
		})
		var buf bytes.Buffer
		code := Verify(dir, VerifyOpts{}, &buf)
		if code != ExitFail {
			t.Fatalf("Verify broken exit=%d, want %d", code, ExitFail)
		}
		rs := lines(t, buf.String())
		if len(rs) < 2 || rs[0]["fact"] != "error" || rs[len(rs)-1]["ok"] != false {
			t.Fatalf("expected check errors + summary ok:false, got:\n%s", buf.String())
		}
	})

	t.Run("missing_z3", func(t *testing.T) {
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
import ovid/io

func Add(a i64, b i64) i64 {
  return a + b
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
		})
		var buf bytes.Buffer
		code := Verify(dir, VerifyOpts{Func: "Add", Z3Path: "/nonexistent/z3-bin"}, &buf)
		if code != ExitFail {
			t.Fatalf("Verify missing z3 exit=%d, want %d", code, ExitFail)
		}
		sum := last(t, buf.String())
		if sum["ok"] != false || sum["error"] != "verify" {
			t.Fatalf("expected error:verify, got: %v", sum)
		}
	})

	t.Run("bad_spec", func(t *testing.T) {
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
import ovid/io

// @requires x +
func Bad(x i64) i64 {
  return x
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`,
		})
		var buf bytes.Buffer
		code := Verify(dir, VerifyOpts{}, &buf)
		if code != ExitFail {
			t.Fatalf("Verify bad spec exit=%d, want %d", code, ExitFail)
		}
		sum := last(t, buf.String())
		if sum["ok"] != false || sum["error"] != "spec" {
			t.Fatalf("expected error:spec, got: %v", sum)
		}
	})
}

func TestEditVerify(t *testing.T) {
	mainPath := func(dir string) string {
		return filepath.Join(dir, "demo", "main.ov")
	}

	t.Run("refuses_overflow", func(t *testing.T) {
		needZ3(t)
		orig := `package demo
import ovid/io

func Inc(x i64) i64 {
  return 0
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": orig})
		var buf bytes.Buffer
		f := filepath.Join(dir, "edit.txt")
		if err := os.WriteFile(f, []byte("func Inc(x i64) i64 {\n  return x + 1\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		code := EditOne(dir, EditOp{Op: "replace", ID: "fn:demo.Inc"}, f, EditOpts{Force: true, Verify: true}, &buf)
		if code != ExitFail {
			t.Fatalf("EditOne exit=%d, want %d; out:\n%s", code, ExitFail, buf.String())
		}
		sum := last(t, buf.String())
		if sum["ok"] != false || sum["error"] != "verify" {
			t.Fatalf("expected error:verify, got: %v", sum)
		}
		gotSrc, err := os.ReadFile(mainPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotSrc) != orig {
			t.Fatalf("file should be unchanged on disk; got:\n%s", gotSrc)
		}
	})

	t.Run("accepts_proved", func(t *testing.T) {
		needZ3(t)
		orig := `package demo
import ovid/io

func Inc(x i64) i64 {
  return 0
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": orig})
		f := filepath.Join(dir, "edit.txt")
		newFn := "func Inc(x i64) i64 {\n  if x >= 9223372036854775807 {\n    return x\n  }\n  return x + 1\n}\n"
		if err := os.WriteFile(f, []byte(newFn), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		code := EditOne(dir, EditOp{Op: "replace", ID: "fn:demo.Inc"}, f, EditOpts{Force: true, Verify: true}, &buf)
		if code != ExitOK {
			t.Fatalf("EditOne exit=%d, out:\n%s", code, buf.String())
		}
		sum := last(t, buf.String())
		vm, ok := sum["verify"].(map[string]any)
		if sum["ok"] != true || sum["written"] != true || !ok || vm["ok"] != true || vm["proved"].(float64) < 1 {
			t.Fatalf("unexpected receipt: %v", sum)
		}
		gotSrc, err := os.ReadFile(mainPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(gotSrc), "return x + 1") {
			t.Fatalf("expected updated source on disk, got:\n%s", gotSrc)
		}
	})

	t.Run("catches_broken_caller", func(t *testing.T) {
		needZ3(t)
		orig := `package demo
import ovid/io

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

func UseClamp(x i64) i64 {
  return Clamp(x, 0, 10)
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": orig})
		f := filepath.Join(dir, "edit.txt")
		tighter := "// @requires lo <= hi && hi <= 5\n// @ensures lo <= result && result <= hi\nfunc Clamp(x i64, lo i64, hi i64) i64 {\n  if x < lo {\n    return lo\n  }\n  if x > hi {\n    return hi\n  }\n  return x\n}\n"
		if err := os.WriteFile(f, []byte(tighter), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		code := EditOne(dir, EditOp{Op: "replace", ID: "fn:demo.Clamp"}, f, EditOpts{Force: true, Verify: true}, &buf)
		if code != ExitFail {
			t.Fatalf("EditOne exit=%d, want %d; out:\n%s", code, ExitFail, buf.String())
		}
		rs := lines(t, buf.String())
		var sawCallerRefuted bool
		for _, r := range rs {
			if r["fact"] == "verify" && r["func"] == "fn:demo.UseClamp" && r["status"] == "refuted" {
				sawCallerRefuted = true
			}
		}
		if !sawCallerRefuted {
			t.Fatalf("expected fn:demo.UseClamp to be refuted in:\n%s", buf.String())
		}
		gotSrc, err := os.ReadFile(mainPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotSrc) != orig {
			t.Fatalf("file should be unchanged on disk; got:\n%s", gotSrc)
		}
	})

	t.Run("dry_run_verify", func(t *testing.T) {
		needZ3(t)
		orig := `package demo
import ovid/io

func Inc(x i64) i64 {
  return 0
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": orig})
		f := filepath.Join(dir, "edit.txt")
		if err := os.WriteFile(f, []byte("func Inc(x i64) i64 {\n  return 1\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		code := EditOne(dir, EditOp{Op: "replace", ID: "fn:demo.Inc"}, f, EditOpts{Force: true, DryRun: true, Verify: true}, &buf)
		if code != ExitOK {
			t.Fatalf("EditOne dry-run exit=%d, out:\n%s", code, buf.String())
		}
		sum := last(t, buf.String())
		vm, ok := sum["verify"].(map[string]any)
		if sum["ok"] != true || sum["written"] != false || !ok || vm["ok"] != true {
			t.Fatalf("unexpected dry-run receipt: %v", sum)
		}
		gotSrc, err := os.ReadFile(mainPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotSrc) != orig {
			t.Fatalf("dry-run should not modify disk")
		}
	})

	t.Run("bad_spec_refused", func(t *testing.T) {
		orig := `package demo
import ovid/io

func Inc(x i64) i64 {
  return 0
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": orig})
		f := filepath.Join(dir, "edit.txt")
		if err := os.WriteFile(f, []byte("// @requires x +\nfunc Inc(x i64) i64 {\n  return 0\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		code := EditOne(dir, EditOp{Op: "replace", ID: "fn:demo.Inc"}, f, EditOpts{Force: true, Verify: true}, &buf)
		if code != ExitFail {
			t.Fatalf("EditOne bad spec exit=%d, want %d; out:\n%s", code, ExitFail, buf.String())
		}
		sum := last(t, buf.String())
		if sum["ok"] != false || sum["error"] != "spec" {
			t.Fatalf("expected error:spec, got: %v", sum)
		}
		gotSrc, err := os.ReadFile(mainPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotSrc) != orig {
			t.Fatalf("file should be unchanged on disk")
		}
	})
}

func TestBuildVerifyElide(t *testing.T) {
	t.Run("elides_proved_keeps_unproved_traps", func(t *testing.T) {
		needZ3(t)
		src := `package demo
import ovid/io

const Dig [4]i64 = {10, 20, 30, 40}

// @ensures result >= 0 && result <= 400
func SumSafe(s bytes) i64 {
  var acc i64 = 0
  var i i64 = 0
  // @invariant 0 <= i && i <= len(s) && i <= 4
  // @invariant 0 <= acc && acc <= i * 40
  while i < len(s) {
    if i >= 4 {
      break
    }
    var b i64 = s[i]
    if b >= 0 && b < 4 {
      acc = acc + Dig[b]
    }
    i = i + 1
  }
  return acc
}

func Boom(x i64) i64 {
  return x + 1
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) > 1 {
    return Boom(9223372036854775807)
  }
  var total i64 = SumSafe("\x00\x01\x02\x03")
  ovid/io.PrintInt(io, total)
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": src})
		defOut := filepath.Join(t.TempDir(), "def.bin")
		elideOut := filepath.Join(t.TempDir(), "elide.bin")

		var defBuf bytes.Buffer
		if code := Build(dir, defOut, &defBuf); code != ExitOK {
			t.Fatalf("default Build exit=%d, out:\n%s", code, defBuf.String())
		}
		defSum := last(t, defBuf.String())
		if _, has := defSum["verify_elide"]; has {
			t.Fatalf("default Build should not emit verify_elide receipt: %v", defSum)
		}

		var elideBuf bytes.Buffer
		if code := BuildWith(dir, BuildOpts{Out: elideOut, VerifyElide: true}, &elideBuf); code != ExitOK {
			t.Fatalf("BuildWith --verify-elide exit=%d, out:\n%s", code, elideBuf.String())
		}
		elideSum := last(t, elideBuf.String())
		ve, ok := elideSum["verify_elide"].(map[string]any)
		if !ok {
			t.Fatalf("missing verify_elide in receipt: %v", elideSum)
		}
		t.Logf("verify_elide receipt: %v", ve)

		defBytes := int(defSum["bytes"].(float64))
		elideBytes := int(elideSum["bytes"].(float64))
		if elideBytes >= defBytes {
			t.Fatalf("expected elided binary (%d B) < default binary (%d B)", elideBytes, defBytes)
		}
		if elidedChecks := int(ve["elided_checks"].(float64)); elidedChecks <= 0 {
			t.Fatalf("expected elided_checks > 0, got %d", elidedChecks)
		}
		var hasSumSafe, hasBoom bool
		for _, fn := range ve["elided_funcs"].([]any) {
			switch fn.(string) {
			case "fn:demo.SumSafe":
				hasSumSafe = true
			case "fn:demo.Boom":
				hasBoom = true
			}
		}
		if !hasSumSafe {
			t.Fatalf("expected fn:demo.SumSafe in elided_funcs: %v", ve["elided_funcs"])
		}
		if hasBoom {
			t.Fatalf("unproved fn:demo.Boom must NOT be in elided_funcs: %v", ve["elided_funcs"])
		}

		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
			return
		}
		gotDef, err := exec.Command(defOut).Output()
		if err != nil {
			t.Fatalf("run default binary: %v", err)
		}
		gotElide, err := exec.Command(elideOut).Output()
		if err != nil {
			t.Fatalf("run elided binary: %v", err)
		}
		t.Logf("default bytes=%d elided bytes=%d", defBytes, elideBytes)
		if string(gotDef) != "100" || string(gotElide) != string(gotDef) {
			t.Fatalf("stdout mismatch: default=%q elided=%q", gotDef, gotElide)
		}

		// Boom is unproved so its overflow check MUST still trap (SIGILL) even in elided build.
		err = exec.Command(elideOut, "trap").Run()
		if err == nil {
			t.Fatalf("expected Boom overflow in elided binary to trap, exited 0")
		}
	})

	t.Run("bad_spec_fails_without_output", func(t *testing.T) {
		dir := mkmod(t, map[string]string{
			"demo/main.ov": `package demo
import ovid/io

// @requires x +
func Bad(x i64) i64 {
  return x
}

func main(io *ovid/io.Cap) i64 {
  return Bad(0)
}
`,
		})
		outPath := filepath.Join(t.TempDir(), "bad.bin")
		var buf bytes.Buffer
		code := BuildWith(dir, BuildOpts{Out: outPath, VerifyElide: true}, &buf)
		if code != ExitFail {
			t.Fatalf("expected ExitFail, got %d; out:\n%s", code, buf.String())
		}
		sum := last(t, buf.String())
		if sum["ok"] != false || sum["error"] != "spec" {
			t.Fatalf("expected error:spec, got: %v", sum)
		}
		if _, err := os.Stat(outPath); !os.IsNotExist(err) {
			t.Fatalf("expected no binary written on spec failure, stat err=%v", err)
		}
	})

	t.Run("partial_func_elides_safe_stmt_traps_unsafe_stmt", func(t *testing.T) {
		needZ3(t)
		src := `package demo
import ovid/io

const Weights [4]i64 = {1, 2, 3, 4}

func Mixed(s bytes, x i64, trap bool) i64 {
  var acc i64 = 0
  if len(s) > 0 {
    var b i64 = s[0]
    if b >= 0 && b < 4 {
      acc = Weights[b] + 10
    }
  }
  if trap {
    return x + 1
  }
  return acc
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) > 1 {
    return Mixed("a", 9223372036854775807, true)
  }
  var r i64 = Mixed("\x02", 0, false)
  ovid/io.PrintInt(io, r)
  return 0
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": src})
		defOut := filepath.Join(t.TempDir(), "def.bin")
		elideOut := filepath.Join(t.TempDir(), "elide.bin")

		var defBuf bytes.Buffer
		if code := Build(dir, defOut, &defBuf); code != ExitOK {
			t.Fatalf("default Build exit=%d, out:\n%s", code, defBuf.String())
		}
		defSum := last(t, defBuf.String())

		var elideBuf bytes.Buffer
		if code := BuildWith(dir, BuildOpts{Out: elideOut, VerifyElide: true}, &elideBuf); code != ExitOK {
			t.Fatalf("BuildWith --verify-elide exit=%d, out:\n%s", code, elideBuf.String())
		}
		elideSum := last(t, elideBuf.String())
		ve := elideSum["verify_elide"].(map[string]any)
		t.Logf("partial func verify_elide: %v", ve)

		for _, fn := range ve["elided_funcs"].([]any) {
			if fn.(string) == "fn:demo.Mixed" {
				t.Fatalf("refuted fn:demo.Mixed must NOT be in elided_funcs: %v", ve["elided_funcs"])
			}
		}
		if elidedStmts := int(ve["elided_stmts"].(float64)); elidedStmts <= 0 {
			t.Fatalf("expected elided_stmts > 0 for Mixed safe statements, got %d", elidedStmts)
		}
		if elidedChecks := int(ve["elided_checks"].(float64)); elidedChecks <= 0 {
			t.Fatalf("expected elided_checks > 0, got %d", elidedChecks)
		}
		defBytes := int(defSum["bytes"].(float64))
		elideBytes := int(elideSum["bytes"].(float64))
		if elideBytes >= defBytes {
			t.Fatalf("expected elided binary (%d B) < default binary (%d B)", elideBytes, defBytes)
		}

		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
			return
		}
		gotDef, err := exec.Command(defOut).Output()
		if err != nil {
			t.Fatalf("run default binary: %v", err)
		}
		gotElide, err := exec.Command(elideOut).Output()
		if err != nil {
			t.Fatalf("run elided binary: %v", err)
		}
		if string(gotDef) != "13" || string(gotElide) != string(gotDef) {
			t.Fatalf("stdout mismatch: default=%q elided=%q", gotDef, gotElide)
		}
		if err := exec.Command(elideOut, "trap").Run(); err == nil {
			t.Fatalf("expected unproved statement in Mixed to trap on overflow")
		}
	})

	t.Run("elides_std_helpers_and_matches_runtime", func(t *testing.T) {
		needZ3(t)
		src := `package demo
import ovid/io
import ovid/mem
import ovid/http
import ovid/crypto

func main(io *ovid/io.Cap) i64 {
  var ok1 bool = ovid/mem.Eq("ovid", "ovid")
  var ok2 bool = ovid/crypto.ConstEq("secret", "secret")
  var c *ovid/http.Client = ovid/http.NewClient(io)
  var t0 i64 = ovid/http.SetTimeoutMs(c, 5000)
  if ok1 && ok2 && t0 == 0 {
    ovid/io.Print(io, "std-elide-ok")
    return 0
  }
  return 1
}
`
		dir := mkmod(t, map[string]string{"demo/main.ov": src})
		defOut := filepath.Join(t.TempDir(), "def.bin")
		elideOut := filepath.Join(t.TempDir(), "elide.bin")

		var defBuf, elideBuf bytes.Buffer
		if code := Build(dir, defOut, &defBuf); code != ExitOK {
			t.Fatalf("default Build exit=%d, out:\n%s", code, defBuf.String())
		}
		if code := BuildWith(dir, BuildOpts{Out: elideOut, VerifyElide: true}, &elideBuf); code != ExitOK {
			t.Fatalf("BuildWith --verify-elide exit=%d, out:\n%s", code, elideBuf.String())
		}
		elideSum := last(t, elideBuf.String())
		ve, ok := elideSum["verify_elide"].(map[string]any)
		if !ok {
			t.Fatalf("missing verify_elide receipt: %v", elideSum)
		}
		if int(ve["elided_checks"].(float64)) <= 0 {
			t.Fatalf("expected elided_checks > 0, got %v", ve)
		}
		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
			return
		}
		gotDef, err := exec.Command(defOut).Output()
		if err != nil {
			t.Fatalf("run default binary: %v", err)
		}
		gotElide, err := exec.Command(elideOut).Output()
		if err != nil {
			t.Fatalf("run elided binary: %v", err)
		}
		if string(gotDef) != "std-elide-ok" || string(gotElide) != string(gotDef) {
			t.Fatalf("stdout mismatch: default=%q elided=%q", gotDef, gotElide)
		}
	})
}
