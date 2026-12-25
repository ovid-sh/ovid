package tool

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const tlsHTTPClientHarness = `package demo

import ovid/io
import ovid/http
import ovid/mem

func printReply(io *ovid/io.Cap, rep *ovid/http.Reply) i64 {
  var b *ovid/mem.Buf = ovid/mem.New(io, 1024 + len(ovid/http.ReplyBody(rep)))
  var nb i64 = ovid/io.Alloc(io, 32)
  ovid/mem.WBytes(io, b, "{\"err\":")
  ovid/mem.WBytes(io, b, bytes(nb, ovid/mem.FormatI64(nb, ovid/http.ReplyErr(rep))))
  ovid/mem.WBytes(io, b, ",\"status\":")
  ovid/mem.WBytes(io, b, bytes(nb, ovid/mem.FormatI64(nb, ovid/http.ReplyStatus(rep))))
  ovid/mem.WBytes(io, b, ",\"bodyLen\":")
  ovid/mem.WBytes(io, b, bytes(nb, ovid/mem.FormatI64(nb, len(ovid/http.ReplyBody(rep)))))
  ovid/mem.WBytes(io, b, ",\"hdr\":\"")
  ovid/mem.WBytes(io, b, ovid/http.ReplyHeader(rep, "X-Ovid-TLS"))
  ovid/mem.WBytes(io, b, "\",\"body\":\"")
  var body bytes = ovid/http.ReplyBody(rep)
  if len(body) <= 256 {
    ovid/mem.WBytes(io, b, body)
  }
  ovid/mem.WBytes(io, b, "\"}\n")
  ovid/io.Print(io, ovid/mem.Bytes(b))
  return 0
}

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 3 {
    return 64
  }
  var op bytes = ovid/io.Arg(io, 1)
  var url bytes = ovid/io.Arg(io, 2)
  var c *ovid/http.Client = ovid/http.NewClient(io)
  if ovid/io.Argc(io) >= 4 {
    var rootFile bytes = ovid/io.Arg(io, 3)
    if len(rootFile) > 0 && !ovid/mem.Eq(rootFile, "env") {
      var pem bytes, pe i64 = ovid/io.ReadFile(io, rootFile)
      if pe != 0 {
        return 2
      }
      ovid/http.SetRootPEM(io, c, pem)
    }
  }
  if ovid/mem.Eq(op, "get") {
    return printReply(io, ovid/http.Get(io, c, url))
  }
  if ovid/mem.Eq(op, "post") {
    var payload bytes = ovid/io.Arg(io, 4)
    return printReply(io, ovid/http.Post(io, c, url, payload))
  }
  if ovid/mem.Eq(op, "redir") {
    ovid/http.SetMaxRedirects(c, 3)
    return printReply(io, ovid/http.Get(io, c, url))
  }
  return 64
}
`

type tlsReplyJSON struct {
	Err     int    `json:"err"`
	Status  int    `json:"status"`
	BodyLen int    `json:"bodyLen"`
	Hdr     string `json:"hdr"`
	Body    string `json:"body"`
}

func writeCertPEMFile(t *testing.T, ders ...[]byte) string {
	t.Helper()
	var buf bytes.Buffer
	for _, d := range ders {
		pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: d})
	}
	p := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func runTLSClient(t *testing.T, bin string, envCA string, args ...string) tlsReplyJSON {
	t.Helper()
	cmd := exec.Command(bin, args...)
	if envCA != "" {
		cmd.Env = append(os.Environ(), "OVID_CA_FILE="+envCA)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v failed: %v\n%s", args, err, out)
	}
	var r tlsReplyJSON
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		t.Fatalf("invalid json %q: %v", out, err)
	}
	return r
}

func TestTLS13ClientEndToEnd(t *testing.T) {
	dir := mkmod(t, demo(tlsHTTPClientHarness))
	bin := filepath.Join(t.TempDir(), "tlscli")
	var buildOut bytes.Buffer
	if code := Build(dir, bin, &buildOut); code != ExitOK {
		t.Fatalf("build tls harness exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	t.Run("httptest_rsa_default", func(t *testing.T) {
		bigPayload := strings.Repeat("OvidTLS13!", 3500) // 35,000 bytes (> 2 TLS records)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Ovid-TLS", "ok-rsa")
			switch r.URL.Path {
			case "/hello":
				io.WriteString(w, "hello-https")
			case "/echo":
				b, _ := io.ReadAll(r.Body)
				io.WriteString(w, "POST:"+string(b))
			case "/chunked":
				w.Header().Set("Transfer-Encoding", "chunked")
				fl := w.(http.Flusher)
				io.WriteString(w, "part1-")
				fl.Flush()
				io.WriteString(w, "part2")
			case "/big":
				io.WriteString(w, bigPayload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		caPath := writeCertPEMFile(t, srv.Certificate().Raw)

		// SetRootPEM explicit root.
		r1 := runTLSClient(t, bin, "", "get", srv.URL+"/hello", caPath)
		if r1.Err != 0 || r1.Status != 200 || r1.Body != "hello-https" || r1.Hdr != "ok-rsa" {
			t.Fatalf("GET /hello: got %+v", r1)
		}

		// OVID_CA_FILE fallback when no explicit root is configured on Client.
		r2 := runTLSClient(t, bin, caPath, "get", srv.URL+"/hello", "env")
		if r2.Err != 0 || r2.Status != 200 || r2.Body != "hello-https" {
			t.Fatalf("GET with OVID_CA_FILE: got %+v", r2)
		}

		// POST request body over TLS 1.3.
		r3 := runTLSClient(t, bin, "", "post", srv.URL+"/echo", caPath, "ping-tls")
		if r3.Err != 0 || r3.Status != 200 || r3.Body != "POST:ping-tls" {
			t.Fatalf("POST /echo: got %+v", r3)
		}

		// Chunked response over TLS 1.3.
		r4 := runTLSClient(t, bin, "", "get", srv.URL+"/chunked", caPath)
		if r4.Err != 0 || r4.Status != 200 || r4.Body != "part1-part2" {
			t.Fatalf("GET /chunked: got %+v", r4)
		}

		// Large (>32KB) multi-record TLS response.
		r5 := runTLSClient(t, bin, "", "get", srv.URL+"/big", caPath)
		if r5.Err != 0 || r5.Status != 200 || r5.BodyLen != len(bigPayload) {
			t.Fatalf("GET /big: got %+v (want bodyLen=%d)", r5, len(bigPayload))
		}

		// Seccomp confinement under the binary's own build syscall receipt.
		sBin, calls := buildSyscalls(t, dir)
		out, ws := jailed(t, sBin, calls, "get", srv.URL+"/hello", caPath)
		if ws.Exited() && (ws.ExitStatus() == 112 || ws.ExitStatus() == 113) {
			t.Logf("seccomp helper exited %d (skipping seccomp check)", ws.ExitStatus())
		} else {
			var r tlsReplyJSON
			if !ws.Exited() || ws.ExitStatus() != 0 || json.Unmarshal([]byte(out), &r) != nil || r.Err != 0 || r.Body != "hello-https" {
				t.Fatalf("jailed TLS client failed: status=%v out=%q", ws, out)
			}
		}
	})

	t.Run("ecdsa_p256_intermediate_chain_and_sni", func(t *testing.T) {
		now := time.Now()
		rootKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		rootTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "ECDSA Root"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		rootDER, _ := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
		rootCert, _ := x509.ParseCertificate(rootDER)

		interKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		interTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(2),
			Subject:               pkix.Name{CommonName: "ECDSA Intermediate"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		interDER, _ := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interKey.PublicKey, rootKey)
		interCert, _ := x509.ParseCertificate(interDER)

		leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		leafTmpl := &x509.Certificate{
			SerialNumber: big.NewInt(3),
			Subject:      pkix.Name{CommonName: "localhost"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(24 * time.Hour),
			DNSNames:     []string{"localhost"},
			IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		leafDER, _ := x509.CreateCertificate(rand.Reader, leafTmpl, interCert, &leafKey.PublicKey, interKey)

		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Ovid-TLS", "ok-ecdsa")
			io.WriteString(w, "ecdsa-chain-ok")
		}))
		srv.TLS = &tls.Config{
			Certificates: []tls.Certificate{{
				Certificate: [][]byte{leafDER, interDER},
				PrivateKey:  leafKey,
			}},
			MinVersion: tls.VersionTLS13,
		}
		srv.StartTLS()
		defer srv.Close()

		rootPEM := writeCertPEMFile(t, rootDER)
		port := srv.Listener.Addr().(*net.TCPAddr).Port

		// Connect by hostname "localhost" (tests SNI + DNS SAN) and by "127.0.0.1" (tests IPv4 SAN).
		for _, url := range []string{
			fmt.Sprintf("https://localhost:%d/", port),
			fmt.Sprintf("https://127.0.0.1:%d/", port),
		} {
			r := runTLSClient(t, bin, "", "get", url, rootPEM)
			if r.Err != 0 || r.Status != 200 || r.Body != "ecdsa-chain-ok" || r.Hdr != "ok-ecdsa" {
				t.Fatalf("GET %s: got %+v", url, r)
			}
		}
	})

	t.Run("ed25519_cert_and_cipher_interop", func(t *testing.T) {
		now := time.Now()
		rootPub, rootPriv, _ := ed25519.GenerateKey(rand.Reader)
		rootTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "Ed25519 TLS Root"},
			NotBefore:             now.Add(-time.Hour),
			NotAfter:              now.Add(24 * time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		rootDER, _ := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, rootPub, rootPriv)
		rootCert, _ := x509.ParseCertificate(rootDER)

		leafPub, leafPriv, _ := ed25519.GenerateKey(rand.Reader)
		leafTmpl := &x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject:      pkix.Name{CommonName: "localhost"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(24 * time.Hour),
			DNSNames:     []string{"localhost"},
			IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		}
		leafDER, _ := x509.CreateCertificate(rand.Reader, leafTmpl, rootCert, leafPub, rootPriv)

		var gotCS uint16
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCS = r.TLS.CipherSuite
			w.Header().Set("X-Ovid-TLS", "ok-ed25519")
			io.WriteString(w, "ed25519-tls-ok")
		}))
		srv.TLS = &tls.Config{
			Certificates: []tls.Certificate{{
				Certificate: [][]byte{leafDER},
				PrivateKey:  leafPriv,
			}},
			MinVersion: tls.VersionTLS13,
		}
		srv.StartTLS()
		defer srv.Close()

		r := runTLSClient(t, bin, "", "get", srv.URL+"/", writeCertPEMFile(t, rootDER))
		if r.Err != 0 || r.Status != 200 || r.Body != "ed25519-tls-ok" || r.Hdr != "ok-ed25519" {
			t.Fatalf("Ed25519 GET failed: %+v", r)
		}
		if gotCS != tls.TLS_AES_128_GCM_SHA256 {
			t.Fatalf("expected TLS_AES_128_GCM_SHA256 (0x1301), got 0x%04x", gotCS)
		}
		t.Logf("negotiated TLS 1.3 cipher suite: %s (0x%04x)", tls.CipherSuiteName(gotCS), gotCS)
	})

	t.Run("negative_security_checks", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "secret")
		}))
		defer srv.Close()

		// Wrong/untrusted CA must fail with ERR_TLS (10).
		otherCAKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		otherCATmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(99),
			Subject:               pkix.Name{CommonName: "Untrusted CA"},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(time.Hour),
			KeyUsage:              x509.KeyUsageCertSign,
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		otherCADER, _ := x509.CreateCertificate(rand.Reader, otherCATmpl, otherCATmpl, &otherCAKey.PublicKey, otherCAKey)
		untrustedPEM := writeCertPEMFile(t, otherCADER)
		if r := runTLSClient(t, bin, "", "get", srv.URL+"/", untrustedPEM); r.Err != 10 {
			t.Fatalf("untrusted CA: expected ERR_TLS (10), got %+v", r)
		}

		// Hostname SAN mismatch: cert is for 127.0.0.1 only, connect using "localhost".
		goodCA := writeCertPEMFile(t, srv.Certificate().Raw)
		port := srv.Listener.Addr().(*net.TCPAddr).Port
		if r := runTLSClient(t, bin, "", "get", fmt.Sprintf("https://localhost:%d/", port), goodCA); r.Err != 10 {
			t.Fatalf("SAN mismatch: expected ERR_TLS (10), got %+v", r)
		}

		// Expired leaf certificate.
		expKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		expTmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(50),
			Subject:               pkix.Name{CommonName: "127.0.0.1"},
			NotBefore:             time.Now().Add(-48 * time.Hour),
			NotAfter:              time.Now().Add(-1 * time.Hour),
			IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		expDER, _ := x509.CreateCertificate(rand.Reader, expTmpl, expTmpl, &expKey.PublicKey, expKey)
		expSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		expSrv.TLS = &tls.Config{
			Certificates: []tls.Certificate{{Certificate: [][]byte{expDER}, PrivateKey: expKey}},
		}
		expSrv.StartTLS()
		defer expSrv.Close()
		if r := runTLSClient(t, bin, "", "get", expSrv.URL+"/", writeCertPEMFile(t, expDER)); r.Err != 10 {
			t.Fatalf("expired cert: expected ERR_TLS (10), got %+v", r)
		}

		// TLS 1.2-only server must be rejected cleanly with ERR_TLS (10).
		tls12Srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		tls12Srv.TLS = &tls.Config{MaxVersion: tls.VersionTLS12}
		tls12Srv.StartTLS()
		defer tls12Srv.Close()
		if r := runTLSClient(t, bin, "", "get", tls12Srv.URL+"/", writeCertPEMFile(t, tls12Srv.Certificate().Raw)); r.Err != 10 {
			t.Fatalf("TLS 1.2 server: expected ERR_TLS (10), got %+v", r)
		}

		// https:// -> http:// redirect downgrade must fail with ERR_TLS (10).
		httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "downgraded")
		}))
		defer httpTarget.Close()
		redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, httpTarget.URL+"/plain", http.StatusFound)
		}))
		defer redirSrv.Close()
		if r := runTLSClient(t, bin, "", "redir", redirSrv.URL+"/start", writeCertPEMFile(t, redirSrv.Certificate().Raw)); r.Err != 10 {
			t.Fatalf("HTTPS->HTTP downgrade redirect: expected ERR_TLS (10), got %+v", r)
		}
	})
}

func TestFetchHTTPSGoAndSelfHost(t *testing.T) {
	needExec(t)
	pkgSrc := `package remote/greet

func Code() i64 {
  return 77
}
`
	sumBytes := sha256.Sum256([]byte(pkgSrc))
	sumHex := hex.EncodeToString(sumBytes[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/greet.ov" {
			io.WriteString(w, pkgSrc)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	caPath := writeCertPEMFile(t, srv.Certificate().Raw)
	t.Setenv("OVID_CA_FILE", caPath)

	// 1. Go toolchain: ovid fetch --pin + Build against HTTPS package server.
	goModDir := mkmod(t, map[string]string{
		"ovid.mod": fmt.Sprintf("module app\nentry app\nfetch remote/greet %s/greet.ov\n", srv.URL),
		"app/main.ov": `package app
import ovid/io
import remote/greet

func main(io *ovid/io.Cap) i64 {
  return remote/greet.Code()
}
`,
	})
	var fetchOut bytes.Buffer
	if code := Fetch(goModDir, FetchOpts{Pin: true}, &fetchOut); code != ExitOK {
		t.Fatalf("Go Fetch --pin HTTPS exit=%d:\n%s", code, fetchOut.String())
	}
	modAfterPin, err := os.ReadFile(filepath.Join(goModDir, "ovid.mod"))
	if err != nil || !strings.Contains(string(modAfterPin), "sha256:"+sumHex) {
		t.Fatalf("expected pinned sha256:%s in ovid.mod, got:\n%s", sumHex, modAfterPin)
	}
	goAppBin := filepath.Join(t.TempDir(), "go_app")
	var buildOut bytes.Buffer
	if code := Build(goModDir, goAppBin, &buildOut); code != ExitOK {
		t.Fatalf("Go Build with HTTPS fetch exit=%d:\n%s", code, buildOut.String())
	}
	if err := exec.Command(goAppBin).Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 77 {
			t.Fatalf("running Go-built app: %v", err)
		}
	}

	// 2. Self-hosted compiler: build module fetching uncached HTTPS package over pure-Ovid TLS 1.3.
	root := repo(t)
	selfBin := filepath.Join(t.TempDir(), "ovid-self")
	buildOut.Reset()
	if code := Build(filepath.Join(root, "prog"), selfBin, &buildOut); code != ExitOK {
		t.Fatalf("build ovid-self exit=%d:\n%s", code, buildOut.String())
	}
	selfModDir := mkmod(t, map[string]string{
		"ovid.mod": fmt.Sprintf("module app\nentry app\nfetch remote/greet %s/greet.ov sha256:%s\n", srv.URL, sumHex),
		"app/main.ov": `package app
import ovid/io
import remote/greet

func main(io *ovid/io.Cap) i64 {
  return remote/greet.Code()
}
`,
	})
	selfAppBin := filepath.Join(t.TempDir(), "self_app")
	cmd := exec.Command(selfBin, "build", selfModDir, "-o", selfAppBin, "--std", filepath.Join(root, "std"))
	cmd.Env = append(os.Environ(), "OVID_CA_FILE="+caPath)
	out, serr := cmd.CombinedOutput()
	if serr != nil {
		t.Fatalf("ovid-self HTTPS fetch build failed: %v\n%s", serr, out)
	}
	var receipt struct {
		OK bool `json:"ok"`
	}
	if jerr := json.Unmarshal(bytes.TrimSpace(out), &receipt); jerr != nil || !receipt.OK {
		t.Fatalf("ovid-self build output unexpected %q", out)
	}
	var exitCode int
	if err := exec.Command(selfAppBin).Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("running self-built app: %v", err)
		}
	}
	if exitCode != 77 {
		t.Fatalf("self-built app exited %d, want 77", exitCode)
	}
}
