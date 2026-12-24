package tool

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
)

const procHelper = `package demo
import ovid/io
import ovid/mem

func CmdExec(io *ovid/io.Cap, self bytes) i64 {
  var p *ovid/io.Pipe, pe i64 = ovid/io.PipeOpen(io)
  if pe != 0 {
    return 10
  }
  var pid i64, fe i64 = ovid/io.Fork(io)
  if fe != 0 {
    return 11
  }
  if pid == 0 {
    ovid/io.Close(ovid/io.PipeReader(p))
    if ovid/io.Dup2(io, ovid/io.PipeWriter(p), ovid/io.Stdout(io)) != 0 {
      return ovid/io.Exit(io, 12)
    }
    ovid/io.Close(ovid/io.PipeWriter(p))
    var args *ovid/io.ExecArgs = ovid/io.NewArgs(io)
    ovid/io.AddArg(io, args, self)
    ovid/io.AddArg(io, args, "child")
    ovid/io.AddArg(io, args, "hello-from-child")
    ovid/io.Exec(io, self, args)
    return ovid/io.Exit(io, 13)
  }
  ovid/io.Close(ovid/io.PipeWriter(p))
  var r *ovid/io.File = ovid/io.PipeReader(p)
  var out *ovid/mem.Buf = ovid/mem.New(io, 64)
  var buf bytes = ovid/io.AllocBytes(io, 64)
  var n i64, re i64 = ovid/io.Read(r, buf)
  while re == 0 && n > 0 {
    ovid/mem.WBytes(io, out, buf[0:n])
    n, re = ovid/io.Read(r, buf)
  }
  ovid/io.Close(r)
  if re != 0 {
    return 14
  }
  var st i64, we i64 = ovid/io.Wait(io, pid)
  if we != 0 {
    return 15
  }
  if !ovid/io.WaitExited(st) || ovid/io.WaitExitCode(st) != 42 {
    return 16
  }
  ovid/io.Print(io, ovid/mem.Bytes(out))
  return 0
}

func CmdKill(io *ovid/io.Cap) i64 {
  var p *ovid/io.Pipe, pe i64 = ovid/io.PipeOpen(io)
  if pe != 0 {
    return 20
  }
  var pid i64, fe i64 = ovid/io.Fork(io)
  if fe != 0 {
    return 21
  }
  if pid == 0 {
    ovid/io.Close(ovid/io.PipeWriter(p))
    var b bytes = ovid/io.AllocBytes(io, 8)
    var rn i64, re i64 = ovid/io.Read(ovid/io.PipeReader(p), b)
    if re != 0 || rn < 0 {
      return ovid/io.Exit(io, 1)
    }
    return ovid/io.Exit(io, 0)
  }
  var st0 i64, we0 i64 = ovid/io.WaitNoHang(io, pid)
  if we0 != 0 || st0 != -1 {
    ovid/io.Kill(io, pid, ovid/io.SIGKILL)
    return 22
  }
  if ovid/io.Kill(io, pid, ovid/io.SIGKILL) != 0 {
    return 23
  }
  var st i64, we i64 = ovid/io.Wait(io, pid)
  ovid/io.Close(ovid/io.PipeReader(p))
  ovid/io.Close(ovid/io.PipeWriter(p))
  if we != 0 || !ovid/io.WaitSignaled(st) || ovid/io.WaitSignal(st) != ovid/io.SIGKILL {
    return 24
  }
  ovid/io.Print(io, "killed:")
  ovid/io.PrintInt(io, ovid/io.WaitSignal(st))
  return 0
}

func CmdEnoent(io *ovid/io.Cap) i64 {
  var args *ovid/io.ExecArgs = ovid/io.NewArgs(io)
  var e i64 = ovid/io.Exec(io, "/nonexistent/ovid-test-bin", args)
  if e != ovid/io.E_NOENT {
    return 30
  }
  return 0
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 2 {
    return 1
  }
  var cmd bytes = ovid/io.Arg(io, 1)
  if ovid/mem.Eq(cmd, "exec") {
    return CmdExec(io, ovid/io.Arg(io, 2))
  } else if ovid/mem.Eq(cmd, "child") {
    ovid/io.Print(io, ovid/io.Arg(io, 2))
    return 42
  } else if ovid/mem.Eq(cmd, "kill") {
    return CmdKill(io)
  } else if ovid/mem.Eq(cmd, "enoent") {
    return CmdEnoent(io)
  }
  return 2
}
`

func buildProcHelper(t *testing.T) string {
	t.Helper()
	dir := mkmod(t, demo(procHelper))
	bin := filepath.Join(dir, "bin", "demo")
	var b bytes.Buffer
	if code := Build(dir, bin, &b); code != ExitOK {
		t.Fatalf("build procHelper exit=%d:\n%s", code, b.String())
	}
	needExec(t)
	return bin
}

func TestProcessPrimitives(t *testing.T) {
	bin := buildProcHelper(t)

	t.Run("fork_pipe_dup2_exec_wait", func(t *testing.T) {
		out, err := exec.Command(bin, "exec", bin).CombinedOutput()
		if err != nil {
			t.Fatalf("exec subcommand failed: %v\n%s", err, out)
		}
		if string(out) != "hello-from-child" {
			t.Fatalf("got %q, want %q", out, "hello-from-child")
		}
	})

	t.Run("wait_nohang_kill_signal", func(t *testing.T) {
		out, err := exec.Command(bin, "kill").CombinedOutput()
		if err != nil {
			t.Fatalf("kill subcommand failed: %v\n%s", err, out)
		}
		if string(out) != "killed:9" {
			t.Fatalf("got %q, want %q", out, "killed:9")
		}
	})

	t.Run("exec_enoent", func(t *testing.T) {
		out, err := exec.Command(bin, "enoent").CombinedOutput()
		if err != nil {
			t.Fatalf("enoent subcommand failed: %v\n%s", err, out)
		}
	})
}
