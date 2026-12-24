package tool

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ovid/internal/verify"
)

func TestProcessOpaqueTypes(t *testing.T) {
	t.Run("field_access_rejected", func(t *testing.T) {
		dir := mkmod(t, demo(`package demo
import ovid/io

func Bad(p *ovid/io.Pipe) *ovid/io.File {
  return p.r
}

func main(io *ovid/io.Cap) i64 {
  return 0
}
`))
		var b bytes.Buffer
		if code := Check(dir, false, &b); code != ExitFail {
			t.Fatalf("expected Check fail, got %d:\n%s", code, b.String())
		}
		if !strings.Contains(b.String(), `"code":"opaque_type"`) {
			t.Fatalf("expected opaque_type error, got:\n%s", b.String())
		}
	})

	t.Run("cast_rejected", func(t *testing.T) {
		dir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  var p *ovid/io.Pipe = 0 as *ovid/io.Pipe
  var a *ovid/io.ExecArgs = 0 as *ovid/io.ExecArgs
  if ovid/io.PipeReader(p) != ovid/io.PipeWriter(p) || ovid/io.AddArg(io, a, "x") != 0 {
    return 1
  }
  return 0
}
`))
		var b bytes.Buffer
		if code := Check(dir, false, &b); code != ExitFail {
			t.Fatalf("expected Check fail, got %d:\n%s", code, b.String())
		}
		if !strings.Contains(b.String(), `"code":"opaque_type"`) {
			t.Fatalf("expected opaque_type error, got:\n%s", b.String())
		}
	})
}

func TestProcessSyscallsReceipt(t *testing.T) {
	dir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  var p *ovid/io.Pipe, pe i64 = ovid/io.PipeOpen(io)
  if pe != 0 {
    return 1
  }
  var args *ovid/io.ExecArgs = ovid/io.NewArgs(io)
  ovid/io.AddArg(io, args, "/bin/true")
  var pid i64, fe i64 = ovid/io.Fork(io)
  if fe != 0 {
    return 2
  }
  if pid == 0 {
    ovid/io.Dup2(io, ovid/io.PipeWriter(p), ovid/io.Stdout(io))
    ovid/io.Exec(io, "/bin/true", args)
    return ovid/io.Exit(io, 1)
  }
  var st i64, _ = ovid/io.WaitNoHang(io, pid)
  if st < 0 {
    ovid/io.Kill(io, pid, ovid/io.SIGTERM)
    st, _ = ovid/io.Wait(io, pid)
  }
  if ovid/io.WaitExited(st) {
    return ovid/io.WaitExitCode(st)
  }
  if ovid/io.WaitSignaled(st) {
    return ovid/io.WaitSignal(st)
  }
  return 0
}
`))
	out := filepath.Join(t.TempDir(), "proc")
	var b bytes.Buffer
	if code := Build(dir, out, &b); code != ExitOK {
		t.Fatalf("Build exit=%d:\n%s", code, b.String())
	}
	sum := last(t, b.String())
	have := map[int]bool{}
	for _, v := range sum["syscalls"].([]any) {
		have[int(v.(float64))] = true
	}
	for _, want := range []int{33, 57, 59, 61, 62, 293} {
		if !have[want] {
			t.Fatalf("expected syscall %d in receipt syscalls %v", want, sum["syscalls"])
		}
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("stat built binary: %v", err)
	}
}

func TestProcessWaitHelpersVerify(t *testing.T) {
	needZ3(t)
	dir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  return 0
}
`))
	var b bytes.Buffer
	code := Verify(dir, VerifyOpts{Pkg: "ovid/io", IncludeStd: true}, &b)
	_ = code
	proved := map[string]bool{}
	for _, ln := range strings.Split(b.String(), "\n") {
		var r verify.FuncResult
		if json.Unmarshal([]byte(ln), &r) == nil && r.Fact == "verify" && r.Status == "proved" {
			proved[r.Func] = true
		}
	}
	for _, fn := range []string{
		"fn:ovid/io.WaitExited",
		"fn:ovid/io.WaitExitCode",
		"fn:ovid/io.WaitSignaled",
		"fn:ovid/io.WaitSignal",
	} {
		if !proved[fn] {
			t.Fatalf("expected %s to be proved; verify output:\n%s", fn, b.String())
		}
	}
}
