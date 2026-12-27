package tool

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ovid/internal/module"
)

func lastJSONObj(t *testing.T, out []byte) map[string]any {
	t.Helper()
	recs := parseJSONLines(t, out)
	if len(recs) == 0 {
		t.Fatalf("empty output")
	}
	return recs[len(recs)-1]
}

func TestSelfHostedRenameCommand(t *testing.T) {
	self := filepath.Join(t.TempDir(), "ovid-self")
	var buildOut bytes.Buffer
	if code := Build("../../prog", self, &buildOut); code != ExitOK {
		t.Fatalf("build self-hosted compiler exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	t.Run("multi_file_doc_and_revision", func(t *testing.T) {
		aSrc := `package a

// Helper adds one to x.
func Helper(x i64) i64 {
  return x + 1
}

func UseHere(x i64) i64 {
  return Helper(x)
}
`
		bSrc := `package b
import ovid/io
import a

func CallHelper() i64 {
  return a.Helper(41)
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 0 || a.UseHere(0) != 1 || CallHelper() != 42 {
    return 1
  }
  return 0
}
`
		dir := mkmod(t, map[string]string{
			"ovid.mod": "module app\nentry b\n",
			"a/a.ov":   aSrc,
			"b/b.ov":   bSrc,
		})
		out, err := exec.Command(self, "rename", "Helper", "Compute", dir, "--std", "../../std").CombinedOutput()
		if err != nil {
			t.Fatalf("self rename failed: %v\n%s", err, out)
		}
		res := lastJSONObj(t, out)
		if res["ok"] != true || res["written"] != true || res["from"] != "fn:a.Helper" || res["to"] != "Compute" || res["id"] != "fn:a.Compute" {
			t.Fatalf("unexpected header: %v", res)
		}
		if res["doc"] != true || res["refs"] != float64(2) || res["edits"] != float64(4) || res["check_ok"] != true {
			t.Fatalf("unexpected counts: %v", res)
		}
		files, _ := res["files"].([]any)
		if len(files) != 2 || files[0] != "a/a.ov" || files[1] != "b/b.ov" {
			t.Fatalf("unexpected files: %v", res["files"])
		}
		reloaded, err := module.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := res["revision"], reloaded.Revision()[:16]; got != want {
			t.Fatalf("revision mismatch: got %v want %v", got, want)
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a/a.ov"))
		if !strings.Contains(string(gotA), "// Compute adds one to x.\nfunc Compute(x i64)") || !strings.Contains(string(gotA), "return Compute(x)") {
			t.Fatalf("a/a.ov not updated as expected:\n%s", gotA)
		}
		gotB, _ := os.ReadFile(filepath.Join(dir, "b/b.ov"))
		if !strings.Contains(string(gotB), "return a.Compute(41)") {
			t.Fatalf("b/b.ov not updated as expected:\n%s", gotB)
		}
		var chk bytes.Buffer
		if code := Check(dir, false, &chk); code != ExitOK {
			t.Fatalf("Check after rename failed (%d):\n%s", code, chk.String())
		}
	})

	t.Run("dry_run_leaves_files_untouched", func(t *testing.T) {
		src := `package demo
func Alpha() i64 { return 1 }
func main() i64 { return Alpha() }
`
		dir := mkmod(t, map[string]string{"demo/demo.ov": src})
		marker := filepath.Join(dir, ".ovid-write.lock")
		if err := os.WriteFile(marker, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(self, "rename", "Alpha", "Beta", dir, "--std", "../../std").CombinedOutput(); err == nil || lastJSONObj(t, out)["error"] != "lock" || !strings.Contains(string(out), ".ovid-write.lock exists") {
			t.Fatalf("ignored shared marker: %s", out)
		}
		out, err := exec.Command(self, "rename", "Alpha", "Beta", dir, "--dry-run", "--std", "../../std").CombinedOutput()
		if err != nil {
			t.Fatalf("dry-run rename failed: %v\n%s", err, out)
		}
		res := lastJSONObj(t, out)
		if res["ok"] != true || res["written"] != false || res["id"] != "fn:demo.Beta" {
			t.Fatalf("unexpected dry-run result: %v", res)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "demo/demo.ov"))
		if string(got) != src {
			t.Fatalf("dry-run modified file:\n%s", got)
		}
	})

	t.Run("var2_with_name", func(t *testing.T) {
		src := `package demo
func pair() (i64, i64) { return 1, 2 }
func main() i64 {
  var x i64, y i64 = pair()
  return x + y
}
`
		dir := mkmod(t, map[string]string{"demo/demo.ov": src})
		out, err := exec.Command(self, "rename", "st:demo.main:1", "z", dir, "--std", "../../std").CombinedOutput()
		if err == nil {
			t.Fatalf("expected error without --name, got:\n%s", out)
		}
		out2, err := exec.Command(self, "rename", "st:demo.main:1", "z", dir, "--name", "x", "--std", "../../std").CombinedOutput()
		if err != nil {
			t.Fatalf("var2 rename with --name failed: %v\n%s", err, out2)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "demo/demo.ov"))
		if !strings.Contains(string(got), "var z i64, y i64 = pair()") || !strings.Contains(string(got), "return z + y") {
			t.Fatalf("unexpected var2 file:\n%s", got)
		}
	})

	t.Run("rejections", func(t *testing.T) {
		src := `package demo
import ovid/io
func Alpha() i64 { return 1 }
func Beta() i64 { return 2 }
func main(io *ovid/io.Cap) i64 {
  ovid/io.Print(io, "hi\n")
  return Alpha() + Beta()
}
`
		dir := mkmod(t, map[string]string{"demo/demo.ov": src})
		cases := []struct {
			args     []string
			wantCode int
			wantErr  string
		}{
			{[]string{"rename", "Alpha", "func", dir, "--std", "../../std"}, 1, "bad_name"},
			{[]string{"rename", "Alpha", "Beta", dir, "--std", "../../std"}, 1, "conflict"},
			{[]string{"rename", "main", "entry", dir, "--std", "../../std"}, 1, "bad_name"},
			{[]string{"rename", "fn:ovid/io.Print", "Write", dir, "--std", "../../std"}, 1, "std"},
			{[]string{"rename", "Alpha", "Gamma", dir, "--name", "", "--std", "../../std"}, 64, "usage"},
		}
		for _, tc := range cases {
			out, err := exec.Command(self, tc.args...).CombinedOutput()
			exitErr, ok := err.(*exec.ExitError)
			if !ok || exitErr.ExitCode() != tc.wantCode {
				t.Fatalf("%v: got err=%v (want exit %d)\n%s", tc.args, err, tc.wantCode, out)
			}
			var m map[string]any
			if jerr := json.Unmarshal(bytes.TrimSpace(out), &m); jerr != nil || m["error"] != tc.wantErr {
				t.Fatalf("%v: got %q, want error=%q", tc.args, out, tc.wantErr)
			}
		}
	})

	t.Run("module_lock_blocks_until_released", func(t *testing.T) {
		src := `package demo
func Alpha() i64 { return 1 }
func main() i64 { return Alpha() }
`
		dir := mkmod(t, map[string]string{"demo/demo.ov": src})
		unlock, err := module.LockWait(dir, 5*time.Second, nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		var out []byte
		go func() {
			var cmdErr error
			out, cmdErr = exec.Command(self, "rename", "Alpha", "LockedOk", dir, "--std", "../../std").CombinedOutput()
			done <- cmdErr
		}()
		select {
		case err := <-done:
			unlock()
			t.Fatalf("self rename finished while Go held flock lock: err=%v\n%s", err, out)
		case <-time.After(120 * time.Millisecond):
		}
		unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("self rename after unlock failed: %v\n%s", err, out)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("self rename deadlocked after unlock")
		}
		got, _ := os.ReadFile(filepath.Join(dir, "demo/demo.ov"))
		if !strings.Contains(string(got), "func LockedOk() i64") {
			t.Fatalf("file not renamed after lock release:\n%s", got)
		}
	})
}
