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

func TestConnOpaqueType(t *testing.T) {
	t.Run("field_access_rejected", func(t *testing.T) {
		dir := mkmod(t, demo(`package demo
import ovid/io

func Bad(c *ovid/io.Conn) i64 {
  return c.fd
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
  var c *ovid/io.Conn = 0 as *ovid/io.Conn
  return ovid/io.ConnClose(c)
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

func TestHTTPSyscallsReceipt(t *testing.T) {
	httpDir := mkmod(t, demo(`package demo
import ovid/io
import ovid/http

func main(io *ovid/io.Cap) i64 {
  var c *ovid/http.Client = ovid/http.NewClient(io)
  var r *ovid/http.Reply = ovid/http.Get(io, c, "http://127.0.0.1:1/")
  return ovid/http.ReplyErr(r)
}
`))
	httpBin := filepath.Join(t.TempDir(), "httpprog")
	var hb bytes.Buffer
	if code := Build(httpDir, httpBin, &hb); code != ExitOK {
		t.Fatalf("Build httpprog exit=%d:\n%s", code, hb.String())
	}
	hsum := last(t, hb.String())
	have := map[int]bool{}
	for _, v := range hsum["syscalls"].([]any) {
		have[int(v.(float64))] = true
	}
	for _, want := range []int{7, 41, 42, 55, 228} {
		if !have[want] {
			t.Fatalf("expected syscall %d in HTTP client receipt %v", want, hsum["syscalls"])
		}
	}
	if _, err := os.Stat(httpBin); err != nil {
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
		if n == 41 || n == 42 {
			t.Fatalf("plain program unexpectedly lists socket/connect syscall %d: %v", n, psum["syscalls"])
		}
	}
}

func TestHTTPClientVerify(t *testing.T) {
	needZ3(t)
	dir := mkmod(t, demo(`package demo
import ovid/io
import ovid/http

func UseContracts(io *ovid/io.Cap) i64 {
  var c *ovid/http.Client = ovid/http.NewClient(io)
  if c == 0 as *ovid/http.Client {
    return 1
  }
  ovid/http.SetTimeoutMs(c, 500)
  ovid/http.SetMaxBytes(c, 1024)
  ovid/http.SetMaxRedirects(c, 3)
  ovid/http.SetDNSServer(c, ovid/io.IPv4(127, 0, 0, 1), 53)
  return ovid/io.IPv4(127, 0, 0, 1)
}

func main(io *ovid/io.Cap) i64 {
  return UseContracts(io)
}
`))
	proved := map[string]bool{}
	statuses := map[string]string{}
	collect := func(pkg string) {
		var b bytes.Buffer
		// The IPv4 bit-vector proof can exceed the CLI's two-second
		// budget on shared runners. Run the solver even on a cache hit.
		_ = Verify(dir, VerifyOpts{Pkg: pkg, IncludeStd: true, TimeoutMS: 15000, NoCache: true}, &b)
		for _, ln := range strings.Split(b.String(), "\n") {
			var r verify.FuncResult
			if json.Unmarshal([]byte(ln), &r) == nil && r.Fact == "verify" {
				statuses[r.Func] = ln
				if r.Status == "proved" {
					proved[r.Func] = true
				} else if r.Status == "failed" {
					t.Fatalf("%s failed verification: %s", r.Func, ln)
				}
			}
		}
	}
	collect("ovid/io")
	collect("ovid/http")
	collect("demo")
	for _, want := range []string{
		"fn:ovid/io.IPv4",
		"fn:ovid/http.SetTimeoutMs",
		"fn:ovid/http.SetMaxBytes",
		"fn:ovid/http.SetMaxRedirects",
		"fn:ovid/http.SetDNSServer",
		"fn:ovid/http.ReplyStatus",
		"fn:ovid/http.ReplyErr",
		"fn:demo.UseContracts",
	} {
		if !proved[want] {
			t.Fatalf("expected %s to be proved; status=%s", want, statuses[want])
		}
	}
}
