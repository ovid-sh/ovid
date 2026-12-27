package tool

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"ovid/internal/module"
)

func TestReadOnlyPlanning(t *testing.T) {
	const src = "package demo\n\nimport ovid/io\n\nfunc Sum() i64 {\n  return 0\n}\n\nfunc main(io *ovid/io.Cap) i64 {\n  return Sum()\n}\n"
	dir := mkmod(t, demo(src))
	var b bytes.Buffer
	edit := func(dry bool) int {
		return runEdit(dir, &EditReq{Ops: []EditOp{{Op: "replace", ID: "st:demo.Sum:1", Text: "return 1"}}}, EditOpts{Force: true, DryRun: dry}, &b)
	}
	t.Setenv(module.LockTimeoutEnv, "invalid")
	for name, run := range map[string]func() int{
		"edit":     func() int { return edit(true) },
		"rename":   func() int { return Rename(dir, "Sum", "Total", "", true, &b) },
		"move":     func() int { return Move(dir, "Sum", "other", "", true, &b) },
		"moveMany": func() int { return MoveMany(dir, []string{"Sum"}, "other", "", true, &b) },
	} {
		b.Reset()
		if code := run(); code != ExitOK || last(t, b.String())["written"] != false {
			t.Errorf("%s: %d %s", name, code, b.String())
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "demo", "main.ov")); err != nil || string(data) != src {
		t.Fatal("preview modified source", err)
	}
	if runtime.GOOS == "wasip1" {
		t.Setenv(module.LockTimeoutEnv, "")
		b.Reset()
		if code := edit(false); code != ExitFail || last(t, b.String())["error"] != "unsupported_host" {
			t.Fatal(b.String())
		}
		b.Reset()
		if code := Rename(t.TempDir(), "Sum", "Total", "", false, &b); code != ExitFail || last(t, b.String())["error"] != "load" {
			t.Fatal(b.String())
		}
	}
}

// Simulate a writer growing a non-default file after the preview loaded it.
func TestAppendPreviewSnapshot(t *testing.T) {
	const original = "package demo\n\nfunc One() i64 { return 1 }\n"
	files := demo("package demo\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { return 0 }\n")
	files["demo/other.ov"] = original
	dir := mkmod(t, files)
	m, err := load(dir)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "demo", "other.ov")
	if err := os.WriteFile(file, []byte(original+"\nfunc Two() i64 { return 2 }\n\n"), 0644); err != nil {
		t.Fatal(err)
	}
	op := EditOp{Op: "append", Into: "demo", File: "demo/other.ov", Text: "func Three() i64 { return 3 }"}
	sp, e := planOp(m, 0, op, false, false)
	if e != nil {
		t.Fatal(e)
	}
	if len(sp) != 1 {
		t.Fatalf("got %d splices", len(sp))
	}
	if sp[0].off != len(original) || sp[0].end != len(original) || sp[0].text != "\n"+op.Text+"\n" {
		t.Fatalf("append should use the loaded file: %+v", sp[0])
	}
}
