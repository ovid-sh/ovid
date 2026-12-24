package tool

import (
	"bytes"
	"os"
	"path/filepath"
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
