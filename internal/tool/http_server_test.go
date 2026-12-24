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

func TestListenerOpaqueType(t *testing.T) {
	t.Run("field_access_rejected", func(t *testing.T) {
		dir := mkmod(t, demo(`package demo
import ovid/io

func Bad(l *ovid/io.Listener) i64 {
  return l.fd + l.port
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
  var l *ovid/io.Listener = 0 as *ovid/io.Listener
  return ovid/io.ListenerClose(l)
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

func TestListenerSyscallsReceipt(t *testing.T) {
	srvDir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  var l *ovid/io.Listener, le i64 = ovid/io.ListenTCP4(io, ovid/io.IPv4(127, 0, 0, 1), 0, 8)
  if le != 0 {
    return 1
  }
  var c *ovid/io.Conn, ae i64 = ovid/io.AcceptTCP4(io, l, 10)
  if ae == 0 {
    ovid/io.ConnClose(c)
  }
  return ovid/io.ListenerClose(l)
}
`))
	srvBin := filepath.Join(t.TempDir(), "srv")
	var sb bytes.Buffer
	if code := Build(srvDir, srvBin, &sb); code != ExitOK {
		t.Fatalf("Build srv exit=%d:\n%s", code, sb.String())
	}
	ssum := last(t, sb.String())
	have := map[int]bool{}
	for _, v := range ssum["syscalls"].([]any) {
		have[int(v.(float64))] = true
	}
	for _, want := range []int{49, 50, 51, 54, 288} {
		if !have[want] {
			t.Fatalf("expected syscall %d in listener receipt %v", want, ssum["syscalls"])
		}
	}
	if _, err := os.Stat(srvBin); err != nil {
		t.Fatalf("stat built binary: %v", err)
	}

	plainDir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  ovid/io.Print(io, "hi\n")
  return 0
}
`))
	plainBin := filepath.Join(t.TempDir(), "plain")
	var pb bytes.Buffer
	if code := Build(plainDir, plainBin, &pb); code != ExitOK {
		t.Fatalf("Build plain exit=%d:\n%s", code, pb.String())
	}
	psum := last(t, pb.String())
	for _, v := range psum["syscalls"].([]any) {
		n := int(v.(float64))
		if n == 49 || n == 50 || n == 288 {
			t.Fatalf("plain program unexpectedly lists listener syscall %d: %v", n, psum["syscalls"])
		}
	}
}

func TestListenerVerify(t *testing.T) {
	needZ3(t)
	dir := mkmod(t, demo(`package demo
import ovid/io

func main(io *ovid/io.Cap) i64 {
  return 0
}
`))
	var b bytes.Buffer
	_ = Verify(dir, VerifyOpts{Pkg: "ovid/io", IncludeStd: true}, &b)
	proved := map[string]bool{}
	for _, ln := range strings.Split(b.String(), "\n") {
		var r verify.FuncResult
		if json.Unmarshal([]byte(ln), &r) == nil && r.Fact == "verify" && r.Status == "proved" {
			proved[r.Func] = true
		}
	}
	if !proved["fn:ovid/io.ListenerPort"] {
		t.Fatalf("expected fn:ovid/io.ListenerPort to be proved; output:\n%s", b.String())
	}
}
