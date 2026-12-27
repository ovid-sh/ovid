package tool

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const greetPkgSrc = `package ext/greet

func Code() i64 {
  return 42
}
`

const ovidPkgServerSrc = `package demo

import ovid/io
import ovid/http
import ovid/mem

func handle(io *ovid/io.Cap, req *ovid/http.Request, res *ovid/http.Response) i64 {
  if ovid/http.MethodIs(req, "GET") && ovid/http.PathIs(req, "/ext/greet.ov") {
    ovid/http.Write(io, res, "package ext/greet\n\nfunc Code() i64 {\n  return 42\n}\n")
    return 0
  }
  if ovid/http.MethodIs(req, "POST") && ovid/http.PathIs(req, "/echo") {
    ovid/http.SetStatus(res, 201)
    ovid/http.SetHeader(io, res, "X-Mode", "tcp")
    ovid/http.Write(io, res, ovid/http.Body(req))
    return 0
  }
  if ovid/http.MethodIs(req, "GET") && ovid/http.PathIs(req, "/fail") {
    return 1
  }
  ovid/http.SetStatus(res, 404)
  ovid/http.Write(io, res, "not found")
  return 0
}

// This fixture closes each connection after one request. Format discards
// handler headers on errors, so add the connection policy after the status line.
func writeResponse(io *ovid/io.Cap, conn *ovid/io.Conn, msg *ovid/mem.Buf) i64 {
  var i i64 = 0
  while i < msg.len && load8(msg.data + i) != 10 {
    i = i + 1
  }
  if i == msg.len {
    return 1
  }
  i = i + 1
  var header bytes = "Connection: close\r\n"
  var out *ovid/mem.Buf = ovid/mem.New(io, msg.len + len(header))
  ovid/mem.WBytesN(io, out, msg.data, i)
  ovid/mem.WBytes(io, out, header)
  ovid/mem.WBytesN(io, out, msg.data + i, msg.len - i)
  var _, we i64 = ovid/io.ConnWrite(io, conn, ovid/mem.Bytes(out), 5000)
  return we
}

func main(io *ovid/io.Cap) i64 {
  var l *ovid/io.Listener, le i64 = ovid/io.ListenTCP4(io, ovid/io.IPv4(127, 0, 0, 1), 0, 64)
  if le != 0 {
    return 1
  }
  var port i64 = ovid/io.ListenerPort(l)
  var pb *ovid/mem.Buf = ovid/mem.New(io, 32)
  var d i64 = ovid/io.Alloc(io, 32)
  ovid/mem.WBytes(io, pb, "PORT:")
  ovid/mem.WBytes(io, pb, bytes(d, ovid/mem.FormatI64(d, port)))
  ovid/mem.WBytes(io, pb, "\n")
  ovid/io.Print(io, ovid/mem.Bytes(pb))

  var m *ovid/io.HeapMark = ovid/io.MarkHeap(io)
  while true {
    var conn *ovid/io.Conn, ce i64 = ovid/io.AcceptTCP4(io, l, 30000)
    if ce == 0 {
      var req *ovid/http.Request = ovid/http.ReadConn(io, conn, 5000)
      if req != 0 as *ovid/http.Request {
        var res *ovid/http.Response = ovid/http.NewResponse(io)
        var rc i64 = 0
        if ovid/http.Err(req) == 0 {
          rc = handle(io, req, res)
        }
        writeResponse(io, conn, ovid/http.Format(io, req, res, rc))
      }
      ovid/io.ConnClose(conn)
    }
    ovid/io.ResetHeap(io, m)
  }
  ovid/io.ListenerClose(l)
  return 0
}
`

func TestHTTPServerEndToEnd(t *testing.T) {
	srvDir := mkmod(t, demo(ovidPkgServerSrc))
	srvBin := filepath.Join(t.TempDir(), "pkgserver")
	var buildOut bytes.Buffer
	if code := Build(srvDir, srvBin, &buildOut); code != ExitOK {
		t.Fatalf("build pkgserver exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	cmd := exec.Command(srvBin)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start pkgserver: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	portCh := make(chan string, 1)
	go func() {
		r := bufio.NewReader(stdout)
		ln, rerr := r.ReadString('\n')
		if rerr == nil && strings.HasPrefix(ln, "PORT:") {
			portCh <- strings.TrimSpace(strings.TrimPrefix(ln, "PORT:"))
			return
		}
		portCh <- ""
	}()

	var port string
	select {
	case port = <-portCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for pkgserver PORT line; stderr=%q", stderr.String())
	}
	if port == "" {
		t.Fatalf("invalid PORT line from pkgserver; stderr=%q", stderr.String())
	}
	baseURL := "http://127.0.0.1:" + port

	t.Run("go_client_checks", func(t *testing.T) {
		hc := &http.Client{Timeout: 3 * time.Second}
		resp, err := hc.Get(baseURL + "/ext/greet.ov")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(body) != greetPkgSrc {
			t.Fatalf("GET /ext/greet.ov: status=%d body=%q", resp.StatusCode, body)
		}

		if !resp.Close {
			t.Error("GET /ext/greet.ov: missing Connection: close")
		}

		postResp, err := hc.Post(baseURL+"/echo", "text/plain", strings.NewReader("hello-tcp"))
		if err != nil {
			t.Fatal(err)
		}
		pbody, _ := io.ReadAll(postResp.Body)
		postResp.Body.Close()
		if postResp.StatusCode != 201 || postResp.Header.Get("X-Mode") != "tcp" || string(pbody) != "hello-tcp" {
			t.Fatalf("POST /echo: status=%d hdr=%v body=%q", postResp.StatusCode, postResp.Header, pbody)
		}

		r404, err := hc.Get(baseURL + "/missing")
		if err != nil {
			t.Fatal(err)
		}
		r404.Body.Close()
		if r404.StatusCode != 404 {
			t.Fatalf("GET /missing: status=%d, want 404", r404.StatusCode)
		}

		r500, err := hc.Get(baseURL + "/fail")
		if err != nil {
			t.Fatal(err)
		}
		r500.Body.Close()
		if r500.StatusCode != 500 {
			t.Fatalf("GET /fail: status=%d, want 500", r500.StatusCode)
		}

		// net/http records Connection: close in Response.Close.
		if !r500.Close {
			t.Error("GET /fail: missing Connection: close")
		}

		conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+port, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "BAD REQUEST\r\n\r\n")
		raw, _ := io.ReadAll(conn)
		if !strings.HasPrefix(string(raw), "HTTP/1.1 400 ") {
			t.Fatalf("raw bad request: got %q, want 400", raw)
		}
		if !bytes.Contains(raw, []byte("\r\nConnection: close\r\n")) {
			t.Errorf("bad request: missing Connection: close in %q", raw)
		}
	})

	t.Run("ovid_client_to_ovid_server", func(t *testing.T) {
		cliSrc := `package demo
import ovid/io
import ovid/http

func main(io *ovid/io.Cap) i64 {
  var c *ovid/http.Client = ovid/http.NewClient(io)
  var rep *ovid/http.Reply = ovid/http.Get(io, c, ovid/io.Arg(io, 1))
  if ovid/http.ReplyErr(rep) != 0 || ovid/http.ReplyStatus(rep) != 200 {
    return 1
  }
  ovid/io.Print(io, ovid/http.ReplyBody(rep))
  return 0
}
`
		cliDir := mkmod(t, demo(cliSrc))
		cliBin := filepath.Join(t.TempDir(), "ovidcli")
		var cb bytes.Buffer
		if code := Build(cliDir, cliBin, &cb); code != ExitOK {
			t.Fatalf("Build ovidcli exit=%d:\n%s", code, cb.String())
		}
		out, cerr := exec.Command(cliBin, baseURL+"/ext/greet.ov").CombinedOutput()
		if cerr != nil {
			t.Fatalf("ovidcli failed: %v\n%s", cerr, out)
		}
		if string(out) != greetPkgSrc {
			t.Fatalf("ovidcli got %q, want %q", out, greetPkgSrc)
		}
	})

	t.Run("ovid_pkg_server_to_self_hosted_compiler", func(t *testing.T) {
		self := filepath.Join(t.TempDir(), "ovid-self")
		var sb bytes.Buffer
		if code := Build("../../prog", self, &sb); code != ExitOK {
			t.Fatalf("Build self-hosted compiler exit=%d:\n%s", code, sb.String())
		}

		greetSum := shaHexString(greetPkgSrc)
		appSrc := `package app
import ovid/io
import ext/greet

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 1 || ext/greet.Code() != 42 {
    return 1
  }
  return 0
}
`
		dir := mkmod(t, map[string]string{
			"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ext/greet %s/ext/greet.ov sha256:%s\n", baseURL, greetSum),
			"app/main.ov": appSrc,
		})

		goApp := filepath.Join(t.TempDir(), "go-app")
		var gb bytes.Buffer
		if code := Build(dir, goApp, &gb); code != ExitOK {
			t.Fatalf("Go Build failed (%d):\n%s", code, gb.String())
		}
		if err := os.RemoveAll(filepath.Join(dir, ".ovid")); err != nil {
			t.Fatal(err)
		}

		selfApp := filepath.Join(t.TempDir(), "self-app")
		if out, berr := exec.Command(self, "build", dir, "-o", selfApp, "--std", "../../std").CombinedOutput(); berr != nil {
			t.Fatalf("self-hosted build failed: %v\n%s", berr, out)
		}
		goBytes, _ := os.ReadFile(goApp)
		selfBytes, _ := os.ReadFile(selfApp)
		if !bytes.Equal(goBytes, selfBytes) {
			t.Fatalf("Go (%d) vs self (%d) binary mismatch when fetching from Ovid HTTP server", len(goBytes), len(selfBytes))
		}
		if rout, rerr := exec.Command(selfApp).CombinedOutput(); rerr != nil {
			t.Fatalf("running fetched binary failed: %v\n%s", rerr, rout)
		}
	})
}

func TestExamplesPkgServer(t *testing.T) {
	needExec(t)

	self := filepath.Join(t.TempDir(), "ovid-self")
	var sb bytes.Buffer
	if code := Build("../../prog", self, &sb); code != ExitOK {
		t.Fatalf("Build self-hosted compiler exit=%d:\n%s", code, sb.String())
	}

	goSrvBin := filepath.Join(t.TempDir(), "pkgserver-go")
	var gb bytes.Buffer
	if code := Build("../../examples/pkgserver", goSrvBin, &gb); code != ExitOK {
		t.Fatalf("Go Build examples/pkgserver exit=%d:\n%s", code, gb.String())
	}
	selfSrvBin := filepath.Join(t.TempDir(), "pkgserver-self")
	if out, err := exec.Command(self, "build", "../../examples/pkgserver", "-o", selfSrvBin, "--std", "../../std").CombinedOutput(); err != nil {
		t.Fatalf("self build examples/pkgserver failed: %v\n%s", err, out)
	}
	goSrvBytes, _ := os.ReadFile(goSrvBin)
	selfSrvBytes, _ := os.ReadFile(selfSrvBin)
	if !bytes.Equal(goSrvBytes, selfSrvBytes) {
		t.Fatalf("examples/pkgserver Go (%d) vs self (%d) binary mismatch", len(goSrvBytes), len(selfSrvBytes))
	}

	pkgRoot := t.TempDir()
	calcSrc := "package ext/calc\n\nfunc Add10(x i64) i64 {\n  return x + 10\n}\n"
	os.MkdirAll(filepath.Join(pkgRoot, "ext"), 0o755)
	os.WriteFile(filepath.Join(pkgRoot, "ext", "calc.ov"), []byte(calcSrc), 0o644)
	os.WriteFile(filepath.Join(pkgRoot, "ovid.mod"), []byte("module secret\n"), 0o644)
	os.MkdirAll(filepath.Join(pkgRoot, ".ovid"), 0o755)
	os.WriteFile(filepath.Join(pkgRoot, ".ovid", "secret.ov"), []byte("secret"), 0o644)

	cmd := exec.Command(selfSrvBin, pkgRoot, "0")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start examples/pkgserver: %v", err)
	}
	stopSrv := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stopSrv)

	addrCh := make(chan string, 1)
	go func() {
		r := bufio.NewReader(stdout)
		ln, rerr := r.ReadString('\n')
		if rerr == nil && strings.HasPrefix(ln, "LISTENING ") {
			addrCh <- strings.TrimSpace(strings.TrimPrefix(ln, "LISTENING "))
			return
		}
		addrCh <- ""
	}()

	var addr string
	select {
	case addr = <-addrCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for LISTENING; stderr=%q", stderr.String())
	}
	if addr == "" {
		t.Fatalf("invalid LISTENING line; stderr=%q", stderr.String())
	}
	baseURL := "http://" + addr

	hc := &http.Client{Timeout: 3 * time.Second}
	for _, tc := range []struct {
		method, path string
		wantStatus   int
	}{
		{"GET", "/../ovid.mod", 404},
		{"GET", "/.ovid/secret.ov", 404},
		{"POST", "/ext/calc.ov", 405},
	} {
		req, _ := http.NewRequest(tc.method, baseURL+tc.path, nil)
		resp, rerr := hc.Do(req)
		if rerr != nil {
			t.Fatal(rerr)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("%s %s: status=%d, want %d", tc.method, tc.path, resp.StatusCode, tc.wantStatus)
		}
	}

	consumerDir := mkmod(t, map[string]string{
		"ovid.mod": fmt.Sprintf("module app\nentry app\nfetch ext/calc %s/ext/calc.ov\n", baseURL),
		"app/main.ov": `package app
import ovid/io
import ext/calc

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 1 || ext/calc.Add10(32) != 42 {
    return 1
  }
  return 0
}
`,
	})
	var fout bytes.Buffer
	if code := Fetch(consumerDir, FetchOpts{Pin: true}, &fout); code != ExitOK {
		t.Fatalf("Fetch --pin failed (%d):\n%s", code, fout.String())
	}
	stopSrv()

	fout.Reset()
	if code := Fetch(consumerDir, FetchOpts{Verify: true, Offline: true}, &fout); code != ExitOK {
		t.Fatalf("Fetch --verify --offline failed (%d):\n%s", code, fout.String())
	}

	appBin := filepath.Join(t.TempDir(), "consumer")
	if out, berr := exec.Command(self, "build", consumerDir, "-o", appBin, "--std", "../../std").CombinedOutput(); berr != nil {
		t.Fatalf("offline self-hosted build failed: %v\n%s", berr, out)
	}
	if rout, rerr := exec.Command(appBin).CombinedOutput(); rerr != nil {
		t.Fatalf("running consumer failed: %v\n%s", rerr, rout)
	}
}
