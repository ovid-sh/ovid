package tool

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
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

func writeJSONStr(io *ovid/io.Cap, b *ovid/mem.Buf, s bytes) i64 {
  ovid/mem.WByte(io, b, 34)
  var i i64 = 0
  while i < len(s) {
    var c i64 = s[i]
    if c == 34 {
      ovid/mem.WBytes(io, b, "\\\"")
    } else if c == 92 {
      ovid/mem.WBytes(io, b, "\\\\")
    } else if c == 10 {
      ovid/mem.WBytes(io, b, "\\n")
    } else if c == 13 {
      ovid/mem.WBytes(io, b, "\\r")
    } else {
      ovid/mem.WByte(io, b, c)
    }
    i = i + 1
  }
  ovid/mem.WByte(io, b, 34)
  return 0
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 3 {
    return 64
  }
  var mode bytes = ovid/io.Arg(io, 1)
  var url bytes = ovid/io.Arg(io, 2)
  if ovid/mem.Eq(mode, "hosts") {
    var txt bytes = "# comment 127.0.0.9 bad\n::1 localhost6\n10.20.30.40 alpha BETA.Example\n"
    var ip i64, he i64 = ovid/io.LookupHosts(io, txt, url)
    var out *ovid/mem.Buf = ovid/mem.New(io, 64)
    var d i64 = ovid/io.Alloc(io, 64)
    ovid/mem.WBytes(io, out, "{\"ip\":")
    ovid/mem.WBytes(io, out, bytes(d, ovid/mem.FormatI64(d, ip)))
    ovid/mem.WBytes(io, out, ",\"err\":")
    ovid/mem.WBytes(io, out, bytes(d, ovid/mem.FormatI64(d, he)))
    ovid/mem.WBytes(io, out, "}\n")
    ovid/io.Print(io, ovid/mem.Bytes(out))
    return 0
  }
  var c *ovid/http.Client = ovid/http.NewClient(io)
  if ovid/mem.Eq(mode, "max128") {
    ovid/http.SetMaxBytes(c, 128)
  } else if ovid/mem.Eq(mode, "timeout150") {
    ovid/http.SetTimeoutMs(c, 150)
  } else if ovid/mem.Eq(mode, "dns") && ovid/io.Argc(io) >= 4 {
    ovid/http.SetTimeoutMs(c, 1000)
    ovid/http.SetDNSServer(c, ovid/io.IPv4(127, 0, 0, 1), ParseI64(ovid/io.Arg(io, 3)))
  } else if ovid/mem.Eq(mode, "redir") && ovid/io.Argc(io) >= 4 {
    ovid/http.SetMaxRedirects(c, ParseI64(ovid/io.Arg(io, 3)))
  }
  var rep *ovid/http.Reply = 0 as *ovid/http.Reply
  if ovid/mem.Eq(mode, "post") {
    var req *ovid/http.Request = ovid/http.NewRequest(io, "POST", "/")
    ovid/http.AddHeader(io, req, "X-Token", "abc")
    ovid/http.AddHeader(io, req, "Content-Type", "text/plain")
    ovid/http.SetBody(io, req, "payload")
    rep = ovid/http.Do(io, c, req, url)
  } else if ovid/mem.Eq(mode, "redir") && ovid/io.Argc(io) >= 6 {
    var req *ovid/http.Request = ovid/http.NewRequest(io, "GET", "/")
    ovid/http.AddHeader(io, req, "Authorization", ovid/io.Arg(io, 4))
    ovid/http.AddHeader(io, req, "Cookie", ovid/io.Arg(io, 5))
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
  ovid/mem.WBytes(io, out, ",\"x_server\":")
  writeJSONStr(io, out, ovid/http.ReplyHeader(rep, "X-Server"))
  ovid/mem.WBytes(io, out, ",\"body\":")
  writeJSONStr(io, out, ovid/http.ReplyBody(rep))
  ovid/mem.WBytes(io, out, "}\n")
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

	runHarness := func(t *testing.T, args ...string) map[string]any {
		t.Helper()
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v failed: %v\n%s", args, err, out)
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

	startMockDNS := func(t *testing.T) (int, func()) {
		t.Helper()
		pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := pc.LocalAddr().(*net.UDPAddr).Port
		go func() {
			buf := make([]byte, 512)
			for {
				n, addr, rerr := pc.ReadFrom(buf)
				if rerr != nil {
					return
				}
				if n < 12 {
					continue
				}
				qname, qend := decodeDNSQName(buf[:n], 12)
				if qend < 0 || qend+4 > n {
					continue
				}
				resp := make([]byte, 0, 128)
				resp = append(resp, buf[0], buf[1]) // txid
				switch qname {
				case "api.ovid.test":
					resp = append(resp, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00)
					resp = append(resp, buf[12:qend+4]...)
					// Answer with compression pointer 0xC0 0x0C -> 127.0.0.1
					resp = append(resp, 0xC0, 0x0C, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 127, 0, 0, 1)
				case "loop.ovid.test":
					// Self-referential compression pointer at answer start
					off := uint16(12 + (qend + 4 - 12))
					resp = append(resp, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00)
					resp = append(resp, buf[12:qend+4]...)
					var ptrb [2]byte
					binary.BigEndian.PutUint16(ptrb[:], 0xC000|off)
					resp = append(resp, ptrb[0], ptrb[1], 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3C, 0x00, 0x04, 127, 0, 0, 1)
				default:
					// NXDOMAIN (RCODE=3)
					resp = append(resp, 0x81, 0x83, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00)
					resp = append(resp, buf[12:qend+4]...)
				}
				pc.WriteTo(resp, addr)
			}
		}()
		return port, func() { pc.Close() }
	}

	t.Run("dns_hostname_get", func(t *testing.T) {
		dnsPort, stopDNS := startMockDNS(t)
		defer stopDNS()

		var gotHost string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHost = r.Host
			w.WriteHeader(200)
			io.WriteString(w, "from-dns")
		}))
		defer srv.Close()
		httpPort := srv.Listener.Addr().(*net.TCPAddr).Port

		url := fmt.Sprintf("http://api.ovid.test:%d/hello", httpPort)
		res := runHarness(t, "dns", url, strconv.Itoa(dnsPort))
		if res["err"] != float64(0) || res["status"] != float64(200) || res["body"] != "from-dns" {
			t.Fatalf("unexpected dns reply: %v", res)
		}
		wantHost := fmt.Sprintf("api.ovid.test:%d", httpPort)
		if gotHost != wantHost {
			t.Fatalf("got Host=%q want %q", gotHost, wantHost)
		}
	})

	t.Run("dns_nxdomain_and_pointer_loop", func(t *testing.T) {
		dnsPort, stopDNS := startMockDNS(t)
		defer stopDNS()

		for _, host := range []string{"missing.ovid.test", "loop.ovid.test"} {
			res := runHarness(t, "dns", "http://"+host+"/", strconv.Itoa(dnsPort))
			if res["err"] != float64(8) {
				t.Fatalf("host %s: expected ERR_DNS (8), got %v", host, res)
			}
		}
	})

	t.Run("hosts_lookup", func(t *testing.T) {
		res := runHarness(t, "hosts", "beta.example")
		wantIP := float64((10 << 24) | (20 << 16) | (30 << 8) | 40)
		if res["err"] != float64(0) || res["ip"] != wantIP {
			t.Fatalf("unexpected hosts lookup: %v (want ip=%v)", res, wantIP)
		}
		miss := runHarness(t, "hosts", "localhost6")
		if miss["err"] == float64(0) {
			t.Fatalf("expected IPv6-only entry to miss IPv4 LookupHosts, got %v", miss)
		}
	})

	t.Run("redirect_off_by_default", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/start" {
				http.Redirect(w, r, "/final", http.StatusFound)
				return
			}
			io.WriteString(w, "final")
		}))
		defer srv.Close()

		res := runHarness(t, "get", srv.URL+"/start")
		if res["err"] != float64(0) || res["status"] != float64(302) {
			t.Fatalf("expected 302 without following redirect, got %v", res)
		}
	})

	t.Run("redirect_follow_and_cross_origin_strip", func(t *testing.T) {
		var sawAuth2, sawCookie2 string
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawAuth2 = r.Header.Get("Authorization")
			sawCookie2 = r.Header.Get("Cookie")
			w.WriteHeader(200)
			io.WriteString(w, "at-srv2")
		}))
		defer srv2.Close()

		var sawAuth1 string
		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/same":
				http.Redirect(w, r, "/check-same", http.StatusFound)
			case "/check-same":
				sawAuth1 = r.Header.Get("Authorization")
				w.WriteHeader(200)
				io.WriteString(w, "same-ok")
			case "/cross":
				http.Redirect(w, r, srv2.URL+"/target", http.StatusFound)
			case "/loop":
				http.Redirect(w, r, "/loop", http.StatusFound)
			}
		}))
		defer srv1.Close()

		sameRes := runHarness(t, "redir", srv1.URL+"/same", "3", "Bearer s3cr3t", "sid=1")
		if sameRes["err"] != float64(0) || sameRes["status"] != float64(200) || sameRes["body"] != "same-ok" {
			t.Fatalf("same-origin redirect failed: %v", sameRes)
		}
		if sawAuth1 != "Bearer s3cr3t" {
			t.Fatalf("same-origin redirect dropped Authorization: %q", sawAuth1)
		}

		crossRes := runHarness(t, "redir", srv1.URL+"/cross", "3", "Bearer s3cr3t", "sid=1")
		if crossRes["err"] != float64(0) || crossRes["status"] != float64(200) || crossRes["body"] != "at-srv2" {
			t.Fatalf("cross-origin redirect failed: %v", crossRes)
		}
		if sawAuth2 != "" || sawCookie2 != "" {
			t.Fatalf("cross-origin redirect leaked credentials: auth=%q cookie=%q", sawAuth2, sawCookie2)
		}

		loopRes := runHarness(t, "redir", srv1.URL+"/loop", "2")
		if loopRes["err"] != float64(9) {
			t.Fatalf("expected ERR_TOO_MANY_REDIRECTS (9), got %v", loopRes)
		}
	})
}

func decodeDNSQName(pkt []byte, off int) (string, int) {
	var labels []string
	i := off
	for i < len(pkt) {
		n := int(pkt[i])
		if n == 0 {
			return strings.Join(labels, "."), i + 1
		}
		if n > 63 || i+1+n > len(pkt) {
			return "", -1
		}
		labels = append(labels, string(pkt[i+1:i+1+n]))
		i += 1 + n
	}
	return "", -1
}
