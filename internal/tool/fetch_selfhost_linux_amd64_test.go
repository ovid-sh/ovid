package tool

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelfHostFetchParity(t *testing.T) {
	self := filepath.Join(t.TempDir(), "ovid-self")
	var buildOut bytes.Buffer
	if code := Build("../../prog", self, &buildOut); code != ExitOK {
		t.Fatalf("build self-hosted compiler exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)
	// Force unlink to fail after the writer has claimed its marker, without
	// restricting the manifest replacement or depending on user privileges.
	for _, client := range []string{"go", "self"} {
		t.Run("cleanup_"+client, func(t *testing.T) {
			dir := t.TempDir()
			marker := filepath.Join(dir, ".ovid-write.lock")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := os.Remove(marker); err != nil {
					t.Error(err)
					return
				}
				if err := os.Mkdir(marker, 0700); err != nil {
					t.Error(err)
					return
				}
				if err := os.WriteFile(filepath.Join(marker, "keep"), nil, 0600); err != nil {
					t.Error(err)
					return
				}
				fmt.Fprint(w, "package ext/math\nfunc One() i64 { return 1 }\n")
			}))
			defer srv.Close()
			manifest := filepath.Join(dir, "ovid.mod")
			if err := os.WriteFile(manifest, []byte("module demo\nentry demo\nfetch ext/math "+srv.URL+"/math.ov\n"), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if client == "go" {
				if Fetch(dir, FetchOpts{Pin: true}, &out) != ExitFail {
					t.Fatal(out.String())
				}
			} else {
				cmd := exec.Command(self, "fetch", dir, "--pin")
				cmd.Stdout = &out
				if cmd.Run() == nil {
					t.Fatal(out.String())
				}
			}
			result := lastJSONObj(t, out.Bytes())
			if result["error"] != "lock_cleanup" || !strings.Contains(out.String(), marker) || !strings.Contains(out.String(), "Do not replay") {
				t.Fatal(out.String())
			}
			if data, err := os.ReadFile(manifest); err != nil || !bytes.Contains(data, []byte("sha256:")) {
				t.Fatalf("pin not committed: %s %v %s", data, err, out.String())
			}
		})
	}

	t.Run("read_only_marker", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can write read-only directories")
		}
		dir := mkmod(t, map[string]string{})
		if err := os.Chmod(dir, 0555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0755)
		out, err := exec.Command(self, "fetch", dir, "--pin", "--offline").CombinedOutput()
		if err == nil || lastJSONObj(t, out)["error"] != "lock" || !strings.Contains(string(out), ".ovid-write.lock errno 13") {
			t.Fatalf("missing marker creation error: %s", out)
		}
	})

	mathSrc := "package ext/math\n\nfunc One() i64 { return 1 }\n"
	mathSum := shaHexString(mathSrc)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/math.ov" {
			w.Write([]byte(mathSrc))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	modTemplate := fmt.Sprintf("// keep comment\r\nmodule app\r\nentry app\r\nfetch ext/math %s/math.ov   \r\n", srv.URL)
	mainOv := "package app\nimport ovid/io\nimport ext/math\nfunc main(io *ovid/io.Cap) i64 {\n  return ext/math.One() - 1\n}\n"

	goDir := mkmod(t, map[string]string{"ovid.mod": modTemplate, "app/main.ov": mainOv})
	selfDir := mkmod(t, map[string]string{"ovid.mod": modTemplate, "app/main.ov": mainOv})

	// 1. --pin and --verify together -> usage exit 64.
	var goOut bytes.Buffer
	if code := Fetch(goDir, FetchOpts{Pin: true, Verify: true}, &goOut); code != ExitUsage {
		t.Fatalf("Go --pin --verify code=%d out:\n%s", code, goOut.String())
	}
	selfOut, err := exec.Command(self, "fetch", selfDir, "--pin", "--verify").CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != ExitUsage || !strings.Contains(string(selfOut), `"error":"usage"`) {
		t.Fatalf("self --pin --verify err=%v out:\n%s", err, selfOut)
	}

	// 2. --verify on unpinned ovid.mod -> fail with code:"unpinned".
	goOut.Reset()
	if code := Fetch(goDir, FetchOpts{Verify: true}, &goOut); code != ExitFail || !strings.Contains(goOut.String(), `"code":"unpinned"`) {
		t.Fatalf("Go --verify code=%d out:\n%s", code, goOut.String())
	}
	selfOut, err = exec.Command(self, "fetch", selfDir, "--verify").CombinedOutput()
	if err == nil || !strings.Contains(string(selfOut), `"code":"unpinned"`) {
		t.Fatalf("self --verify err=%v out:\n%s", err, selfOut)
	}

	// 3. Plain fetch over HTTP -> both fetch & cache without pinning.
	goOut.Reset()
	if code := Fetch(goDir, FetchOpts{}, &goOut); code != ExitOK {
		t.Fatalf("Go fetch code=%d out:\n%s", code, goOut.String())
	}
	selfOut, err = exec.Command(self, "fetch", selfDir).CombinedOutput()
	if err != nil {
		t.Fatalf("self fetch err=%v out:\n%s", err, selfOut)
	}
	goSum, selfSum := last(t, goOut.String()), last(t, string(selfOut))
	if goSum["ok"] != true || selfSum["ok"] != true ||
		goSum["fetched"] != selfSum["fetched"] || goSum["pinned"] != selfSum["pinned"] ||
		goSum["pinned_written"] != selfSum["pinned_written"] {
		t.Fatalf("plain fetch parity mismatch: go=%v self=%v", goSum, selfSum)
	}

	// 4. --pin on fresh modules -> rewrites ovid.mod byte-identically, preserving comments & CRLF.
	goPinDir := mkmod(t, map[string]string{"ovid.mod": modTemplate, "app/main.ov": mainOv})
	selfPinDir := mkmod(t, map[string]string{"ovid.mod": modTemplate, "app/main.ov": mainOv})

	goOut.Reset()
	if code := Fetch(goPinDir, FetchOpts{Pin: true}, &goOut); code != ExitOK {
		t.Fatalf("Go fetch --pin code=%d out:\n%s", code, goOut.String())
	}
	selfOut, err = exec.Command(self, "fetch", selfPinDir, "--pin").CombinedOutput()
	if err != nil {
		t.Fatalf("self fetch --pin err=%v out:\n%s", err, selfOut)
	}
	goPinSum, selfPinSum := last(t, goOut.String()), last(t, string(selfOut))
	if goPinSum["pinned_written"] != float64(1) || selfPinSum["pinned_written"] != float64(1) {
		t.Fatalf("expected pinned_written=1: go=%v self=%v", goPinSum, selfPinSum)
	}
	goMod, _ := os.ReadFile(filepath.Join(goPinDir, "ovid.mod"))
	selfMod, _ := os.ReadFile(filepath.Join(selfPinDir, "ovid.mod"))
	if !bytes.Equal(goMod, selfMod) || !strings.Contains(string(selfMod), "// keep comment\r\n") || !strings.Contains(string(selfMod), "sha256:"+mathSum+"\r\n") {
		t.Fatalf("pinned ovid.mod mismatch:\ngo:\n%q\nself:\n%q", goMod, selfMod)
	}

	// 5. --verify --offline with server closed -> both hit .ovid/cache cleanly.
	srv.Close()
	goOut.Reset()
	if code := Fetch(goPinDir, FetchOpts{Verify: true, Offline: true}, &goOut); code != ExitOK {
		t.Fatalf("Go fetch --verify --offline code=%d out:\n%s", code, goOut.String())
	}
	selfOut, err = exec.Command(self, "fetch", selfPinDir, "--verify", "--offline").CombinedOutput()
	if err != nil {
		t.Fatalf("self fetch --verify --offline err=%v out:\n%s", err, selfOut)
	}
	goOffSum, selfOffSum := last(t, goOut.String()), last(t, string(selfOut))
	if selfOffSum["cached"] != float64(1) || selfOffSum["fetched"] != float64(0) ||
		selfOffSum["pinned"] != float64(1) || selfOffSum["cached"] != goOffSum["cached"] {
		t.Fatalf("offline verify summary mismatch: go=%v self=%v", goOffSum, selfOffSum)
	}

	// 6. HTTPS TLS 1.3 fetch --pin parity with OVID_CA_FILE.
	greetSrc := "package remote/greet\n\nfunc Code() i64 { return 42 }\n"
	greetSum := shaHexString(greetSrc)
	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/greet.ov" {
			w.Write([]byte(greetSrc))
			return
		}
		http.NotFound(w, r)
	}))
	tlsSrv.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13,
		MaxVersion: tls.VersionTLS13,
	}
	tlsSrv.StartTLS()
	defer tlsSrv.Close()

	caPath := writeCertPEMFile(t, tlsSrv.Certificate().Raw)
	t.Setenv("OVID_CA_FILE", caPath)

	tlsMod := fmt.Sprintf("module app\nentry app\nfetch remote/greet %s/greet.ov\n", tlsSrv.URL)
	tlsMain := "package app\nimport ovid/io\nimport remote/greet\nfunc main(io *ovid/io.Cap) i64 {\n  return remote/greet.Code()\n}\n"
	tlsGoDir := mkmod(t, map[string]string{"ovid.mod": tlsMod, "app/main.ov": tlsMain})
	tlsSelfDir := mkmod(t, map[string]string{"ovid.mod": tlsMod, "app/main.ov": tlsMain})

	goOut.Reset()
	if code := Fetch(tlsGoDir, FetchOpts{Pin: true}, &goOut); code != ExitOK {
		t.Fatalf("Go HTTPS fetch --pin code=%d out:\n%s", code, goOut.String())
	}
	selfOut, err = exec.Command(self, "fetch", tlsSelfDir, "--pin").CombinedOutput()
	if err != nil {
		t.Fatalf("self HTTPS fetch --pin err=%v out:\n%s", err, selfOut)
	}
	tlsGoMod, _ := os.ReadFile(filepath.Join(tlsGoDir, "ovid.mod"))
	tlsSelfMod, _ := os.ReadFile(filepath.Join(tlsSelfDir, "ovid.mod"))
	if !bytes.Equal(tlsGoMod, tlsSelfMod) || !strings.Contains(string(tlsSelfMod), "sha256:"+greetSum) {
		t.Fatalf("HTTPS pinned ovid.mod mismatch:\ngo:\n%s\nself:\n%s", tlsGoMod, tlsSelfMod)
	}
	tlsSrv.Close()
	if offOut, oerr := exec.Command(self, "fetch", tlsSelfDir, "--verify", "--offline").CombinedOutput(); oerr != nil {
		t.Fatalf("self HTTPS post-pin --verify --offline err=%v out:\n%s", oerr, offOut)
	}
}
