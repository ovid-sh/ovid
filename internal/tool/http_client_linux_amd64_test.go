package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const httpClientHarness = `package demo

import ovid/io
import ovid/http
import ovid/mem

func ParseI64(s bytes) i64 {
  var v i64 = 0
  var i i64 = 0
  while i < len(s) {
    v = (v * 10) + (s[i] - 48)
    i = i + 1
  }
  return v
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 3 {
    return 64
  }
  var mode bytes = ovid/io.Arg(io, 1)
  var url bytes = ovid/io.Arg(io, 2)
  var c *ovid/http.Client = ovid/http.NewClient(io)
  if ovid/mem.Eq(mode, "max128") {
    ovid/http.SetMaxBytes(c, 128)
  } else if ovid/mem.Eq(mode, "timeout150") {
    ovid/http.SetTimeoutMs(c, 150)
  }
  var rep *ovid/http.Reply = 0 as *ovid/http.Reply
  if ovid/mem.Eq(mode, "post") {
    var req *ovid/http.Request = ovid/http.NewRequest(io, "POST", "/")
    ovid/http.AddHeader(io, req, "X-Token", "abc")
    ovid/http.AddHeader(io, req, "Content-Type", "text/plain")
    ovid/http.SetBody(io, req, "payload")
    rep = ovid/http.Do(io, c, req, url)
  } else {
    rep = ovid/http.Get(io, c, url)
  }
  var out *ovid/mem.Buf = ovid/mem.New(io, 256)
  var d i64 = ovid/io.Alloc(io, 64)
  ovid/mem.WBytes(io, out, "{\"status\":")
  ovid/mem.WBytes(io, out, bytes(d, ovid/mem.FormatI64(d, ovid/http.ReplyStatus(rep))))
  ovid/mem.WBytes(io, out, ",\"err\":")
  ovid/mem.WBytes(io, out, bytes(d, ovid/mem.FormatI64(d, ovid/http.ReplyErr(rep))))
  ovid/mem.WBytes(io, out, ",\"os_err\":")
  ovid/mem.WBytes(io, out, bytes(d, ovid/mem.FormatI64(d, ovid/http.ReplyOSErr(rep))))
  ovid/mem.WBytes(io, out, ",\"x_server\":\"")
  ovid/mem.WBytes(io, out, ovid/http.ReplyHeader(rep, "X-Server"))
  ovid/mem.WBytes(io, out, "\",\"body\":\"")
  ovid/mem.WBytes(io, out, ovid/http.ReplyBody(rep))
  ovid/mem.WBytes(io, out, "\"}\n")
  ovid/io.Print(io, ovid/mem.Bytes(out))
  return 0
}
`

func TestHTTPClientEndToEnd(t *testing.T) {
	dir := mkmod(t, demo(httpClientHarness))
	bin := filepath.Join(t.TempDir(), "httpclient")
	var buildOut bytes.Buffer
	if code := Build(dir, bin, &buildOut); code != ExitOK {
		t.Fatalf("build harness exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	runHarness := func(t *testing.T, mode, url string) map[string]any {
		t.Helper()
		out, err := exec.Command(bin, mode, url).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s failed: %v\n%s", mode, url, err, out)
		}
		var res map[string]any
		if jerr := json.Unmarshal(bytes.TrimSpace(out), &res); jerr != nil {
			t.Fatalf("invalid json %q: %v", out, jerr)
		}
		return res
	}

	t.Run("get_ok", func(t *testing.T) {
		var gotMethod, gotURI, gotConn string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotURI = r.RequestURI
			gotConn = r.Header.Get("Connection")
			w.Header().Set("X-Server", "ovid-test")
			w.WriteHeader(200)
			io.WriteString(w, "hello-http")
		}))
		defer srv.Close()

		res := runHarness(t, "get", srv.URL+"/hello?k=v#ignored")
		if res["err"] != float64(0) || res["status"] != float64(200) || res["x_server"] != "ovid-test" || res["body"] != "hello-http" {
			t.Fatalf("unexpected reply: %v", res)
		}
		if gotMethod != "GET" || gotURI != "/hello?k=v" || gotConn != "close" {
			t.Fatalf("server saw method=%q uri=%q conn=%q", gotMethod, gotURI, gotConn)
		}
	})

	t.Run("post_and_custom_header", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			w.Header().Set("X-Server", r.Header.Get("X-Token"))
			w.WriteHeader(201)
			fmt.Fprintf(w, "%s:%s:%s", r.Method, r.Header.Get("Content-Type"), string(b))
		}))
		defer srv.Close()

		res := runHarness(t, "post", srv.URL+"/submit")
		if res["err"] != float64(0) || res["status"] != float64(201) || res["x_server"] != "abc" || res["body"] != "POST:text/plain:payload" {
			t.Fatalf("unexpected post reply: %v", res)
		}
	})

	t.Run("chunked_response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fl, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("expected Flusher")
			}
			w.WriteHeader(200)
			for _, part := range []string{"one-", "two-", "three"} {
				io.WriteString(w, part)
				fl.Flush()
			}
		}))
		defer srv.Close()

		res := runHarness(t, "get", srv.URL+"/")
		if res["err"] != float64(0) || res["status"] != float64(200) || res["body"] != "one-two-three" {
			t.Fatalf("unexpected chunked reply: %v", res)
		}
	})

	t.Run("max_bytes_enforced", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
			io.WriteString(w, strings.Repeat("x", 2048))
		}))
		defer srv.Close()

		res := runHarness(t, "max128", srv.URL+"/")
		if res["err"] != float64(2) {
			t.Fatalf("expected ERR_TOO_LARGE (2), got %v", res)
		}
	})

	t.Run("timeout_enforced", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(1 * time.Second)
			w.WriteHeader(200)
		}))
		defer srv.Close()

		t0 := time.Now()
		res := runHarness(t, "timeout150", srv.URL+"/")
		elapsed := time.Since(t0)
		if res["err"] != float64(6) {
			t.Fatalf("expected ERR_TIMEOUT (6), got %v", res)
		}
		if elapsed > 700*time.Millisecond {
			t.Fatalf("timeout took too long: %v", elapsed)
		}
	})

	t.Run("connect_refused", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		ln.Close()

		res := runHarness(t, "get", "http://"+addr+"/")
		if res["err"] != float64(5) || res["os_err"] != float64(111) {
			t.Fatalf("expected ERR_CONNECT (5) / E_CONNREFUSED (111), got %v", res)
		}
	})

	t.Run("bad_urls", func(t *testing.T) {
		for _, u := range []string{
			"https://127.0.0.1/",
			"http://127.0.0.1/a\r\nb",
			"http://999.0.0.1/",
			"http://user@127.0.0.1/",
			"http://127.0.0.1:99999/",
		} {
			res := runHarness(t, "get", u)
			if res["err"] != float64(4) {
				t.Fatalf("url %q: expected ERR_URL (4), got %v", u, res)
			}
		}
	})
}
