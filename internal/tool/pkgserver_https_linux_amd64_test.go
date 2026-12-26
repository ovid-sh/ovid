package tool

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPkgServerHTTPS(t *testing.T) {
	needExec(t)
	root := repo(t)
	pkgServerDir := filepath.Join(root, "examples", "pkgserver")
	srvBin := filepath.Join(t.TempDir(), "pkgserver")
	var buildOut bytes.Buffer
	if code := Build(pkgServerDir, srvBin, &buildOut); code != ExitOK {
		t.Fatalf("build pkgserver exit=%d:\n%s", code, buildOut.String())
	}
	receipt := last(t, buildOut.String())
	hasSyscall := func(nr int) bool {
		for _, v := range receipt["syscalls"].([]any) {
			if int(v.(float64)) == nr {
				return true
			}
		}
		return false
	}
	// Requires getrandom(318) for TLS 1.3 and accept4(288) for listening.
	for _, want := range []int{288, 318} {
		if !hasSyscall(want) {
			t.Fatalf("pkgserver syscalls=%v missing %d", receipt["syscalls"], want)
		}
	}

	// Prepare served packages.
	serveRoot := t.TempDir()
	extDir := filepath.Join(serveRoot, "ext")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	calcSrc := `package ext/calc

func Add10(x i64) i64 {
  return x + 10
}
`
	calcPath := filepath.Join(extDir, "calc.ov")
	if err := os.WriteFile(calcPath, []byte(calcSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(calcSrc))
	calcSHA := hex.EncodeToString(sum[:])

	// Generate Ed25519 Root CA -> Leaf certificate for 127.0.0.1 and localhost.
	now := time.Now()
	caPub, caPriv, _ := ed25519.GenerateKey(rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Ovid PkgServer Root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caPub, caPriv)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)

	leafPub, leafPriv, _ := ed25519.GenerateKey(rand.Reader)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, leafPub, caPriv)
	if err != nil {
		t.Fatal(err)
	}

	caFile := writeCertPEMFile(t, caDER)
	certChainFile := filepath.Join(t.TempDir(), "server.crt")
	var cb bytes.Buffer
	pem.Encode(&cb, &pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	pem.Encode(&cb, &pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	os.WriteFile(certChainFile, cb.Bytes(), 0o644)

	keyFile := filepath.Join(t.TempDir(), "server.key")
	p8, err := x509.MarshalPKCS8PrivateKey(leafPriv)
	if err != nil {
		t.Fatal(err)
	}
	var kb bytes.Buffer
	pem.Encode(&kb, &pem.Block{Type: "PRIVATE KEY", Bytes: p8})
	os.WriteFile(keyFile, kb.Bytes(), 0o600)

	// Start pure-Ovid HTTPS pkgserver.
	cmd := exec.Command(srvBin, serveRoot, "0", certChainFile, keyFile)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	urlCh := make(chan string, 1)
	go func() {
		r := bufio.NewReader(stdout)
		ln, rerr := r.ReadString('\n')
		if rerr == nil && strings.HasPrefix(ln, "LISTENING https://") {
			urlCh <- strings.TrimSpace(strings.TrimPrefix(ln, "LISTENING "))
			return
		}
		urlCh <- ""
	}()

	var baseURL string
	select {
	case baseURL = <-urlCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for LISTENING https://; stderr=%q", stderr.String())
	}
	if baseURL == "" {
		t.Fatalf("unexpected LISTENING output; stderr=%q", stderr.String())
	}

	// 1. Go http.Client verifies path traversal / method guards and serves .ov over HTTPS TLS 1.3.
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	hc := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs: pool, MinVersion: tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.X25519},
			},
		},
	}
	for _, tc := range []struct {
		method, path string
		wantStatus   int
	}{
		{"GET", "/../ovid.mod", 404},
		{"GET", "/.ovid/secret.ov", 404},
		{"POST", "/ext/calc.ov", 405},
		{"GET", "/ext/calc.ov", 200},
	} {
		req, _ := http.NewRequest(tc.method, baseURL+tc.path, nil)
		resp, rerr := hc.Do(req)
		if rerr != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, rerr)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("%s %s: status=%d, want %d", tc.method, tc.path, resp.StatusCode, tc.wantStatus)
		}
		if tc.wantStatus == 200 && string(body) != calcSrc {
			t.Fatalf("GET /ext/calc.ov body mismatch:\n%s", body)
		}
	}

	// 2. Go toolchain `ovid fetch --pin` + `Build` against pure-Ovid HTTPS pkgserver.
	t.Setenv("OVID_CA_FILE", caFile)
	consumerApp := `package app
import ovid/io
import ext/calc

func main(io *ovid/io.Cap) i64 {
  return ext/calc.Add10(32)
}
`
	consumer := map[string]string{
		"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ext/calc %s/ext/calc.ov\n", baseURL),
		"app/main.ov": consumerApp,
	}
	// Ovid needs X25519 in the first ClientHello even when the user
	// opts out of hybrid shares. Each fetch starts with an empty cache.
	for _, setting := range []string{"tlsmlkem=0", "tlssecpmlkem=0"} {
		t.Run(setting, func(t *testing.T) {
			t.Setenv("GODEBUG", setting)
			dir := mkmod(t, consumer)
			var out bytes.Buffer
			if code := Fetch(dir, FetchOpts{}, &out); code != ExitOK {
				t.Fatalf("HTTPS fetch exit=%d: %s", code, out.String())
			}
		})
	}
	goDir := mkmod(t, consumer)
	var fout bytes.Buffer
	if code := Fetch(goDir, FetchOpts{Pin: true}, &fout); code != ExitOK {
		t.Fatalf("Go Fetch --pin against Ovid HTTPS pkgserver exit=%d:\n%s", code, fout.String())
	}
	modBytes, _ := os.ReadFile(filepath.Join(goDir, "ovid.mod"))
	if !strings.Contains(string(modBytes), "sha256:"+calcSHA) {
		t.Fatalf("expected pinned sha256:%s in ovid.mod:\n%s", calcSHA, modBytes)
	}
	goAppBin := filepath.Join(t.TempDir(), "go_app")
	var bout bytes.Buffer
	if code := Build(goDir, goAppBin, &bout); code != ExitOK {
		t.Fatalf("Go Build from HTTPS pkgserver exit=%d:\n%s", code, bout.String())
	}
	if err := exec.Command(goAppBin).Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 42 {
			t.Fatalf("Go-built app exit: %v", err)
		}
	}

	// 3. Full pure-Ovid closed loop: ovid-self (TLS 1.3 client) <-> pkgserver (TLS 1.3 server).
	selfBin := filepath.Join(t.TempDir(), "ovid-self")
	bout.Reset()
	if code := Build(filepath.Join(root, "prog"), selfBin, &bout); code != ExitOK {
		t.Fatalf("build ovid-self exit=%d:\n%s", code, bout.String())
	}
	selfDir := mkmod(t, map[string]string{
		"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ext/calc %s/ext/calc.ov sha256:%s\n", baseURL, calcSHA),
		"app/main.ov": consumerApp,
	})
	selfAppBin := filepath.Join(t.TempDir(), "self_app")
	scmd := exec.Command(selfBin, "build", selfDir, "-o", selfAppBin, "--std", filepath.Join(root, "std"))
	scmd.Env = append(os.Environ(), "OVID_CA_FILE="+caFile)
	sout, serr := scmd.CombinedOutput()
	if serr != nil {
		t.Fatalf("ovid-self build over pure-Ovid HTTPS failed: %v\n%s", serr, sout)
	}
	var rec struct {
		OK bool `json:"ok"`
	}
	if jerr := json.Unmarshal(bytes.TrimSpace(sout), &rec); jerr != nil || !rec.OK {
		t.Fatalf("ovid-self unexpected output: %q", sout)
	}
	var exitCode int
	if err := exec.Command(selfAppBin).Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("self-built app run: %v", err)
		}
	}
	if exitCode != 42 {
		t.Fatalf("self-built app exited %d, want 42", exitCode)
	}
}
