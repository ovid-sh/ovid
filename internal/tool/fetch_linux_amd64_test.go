package tool

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchPackageSelfHostParity(t *testing.T) {
	self := filepath.Join(t.TempDir(), "ovid-self")
	var buildOut bytes.Buffer
	if code := Build("../../prog", self, &buildOut); code != ExitOK {
		t.Fatalf("build self-hosted compiler exit=%d:\n%s", code, buildOut.String())
	}
	needExec(t)

	mathSrc := `package ext/math

func Square(x i64) i64 {
  return x * x
}
`
	mathSum := shaHexString(mathSrc)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/math.ov":
			w.Write([]byte(mathSrc))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	appSrc := `package app
import ovid/io
import ext/math

func main(io *ovid/io.Cap) i64 {
  if ovid/io.Argc(io) < 1 || ext/math.Square(7) != 49 {
    return 1
  }
  return 0
}
`
	mod := fmt.Sprintf("module app\nentry app\nfetch ext/math %s/math.ov sha256:%s\n", srv.URL, mathSum)
	dir := mkmod(t, map[string]string{
		"ovid.mod":    mod,
		"app/main.ov": appSrc,
	})

	// Build with Go compiler and self-hosted compiler separately, then verify byte-identical output & revision.
	goBin := filepath.Join(t.TempDir(), "go-app")
	var gb bytes.Buffer
	if code := Build(dir, goBin, &gb); code != ExitOK {
		t.Fatalf("Go Build failed (%d):\n%s", code, gb.String())
	}
	var gcb bytes.Buffer
	if code := Check(dir, false, &gcb); code != ExitOK {
		t.Fatalf("Go Check failed (%d):\n%s", code, gcb.String())
	}
	goCheckSum := last(t, gcb.String())

	// Clear cache so self-hosted compiler performs a genuine HTTP fetch and populates cache itself.
	if err := os.RemoveAll(filepath.Join(dir, ".ovid")); err != nil {
		t.Fatal(err)
	}

	selfBin := filepath.Join(t.TempDir(), "self-app")
	out, err := exec.Command(self, "build", dir, "-o", selfBin, "--std", "../../std").CombinedOutput()
	if err != nil {
		t.Fatalf("self build failed: %v\n%s", err, out)
	}
	selfChkOut, err := exec.Command(self, "check", dir, "--std", "../../std").CombinedOutput()
	if err != nil {
		t.Fatalf("self check failed: %v\n%s", err, selfChkOut)
	}
	selfCheckSum := last(t, string(selfChkOut))
	if selfCheckSum["revision"] != goCheckSum["revision"] {
		t.Fatalf("revision mismatch: self=%v go=%v", selfCheckSum["revision"], goCheckSum["revision"])
	}

	goBytes, _ := os.ReadFile(goBin)
	selfBytes, _ := os.ReadFile(selfBin)
	if !bytes.Equal(goBytes, selfBytes) {
		t.Fatalf("Go (%d bytes) vs self-hosted (%d bytes) binary mismatch for fetched module", len(goBytes), len(selfBytes))
	}

	if runOut, rerr := exec.Command(selfBin).CombinedOutput(); rerr != nil {
		t.Fatalf("running built binary failed: %v\n%s", rerr, runOut)
	}

	// Shut down server and confirm self-hosted compiler works offline from .ovid/cache.
	srv.Close()
	if offOut, oerr := exec.Command(self, "check", dir, "--std", "../../std").CombinedOutput(); oerr != nil {
		t.Fatalf("offline self check failed: %v\n%s", oerr, offOut)
	}

	// Tampered checksum fails cleanly under self-hosted check.
	tamperSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("package ext/math\nfunc Square(x i64) i64 { return 0 }\n"))
	}))
	defer tamperSrv.Close()
	badDir := mkmod(t, map[string]string{
		"ovid.mod":    fmt.Sprintf("module app\nentry app\nfetch ext/math %s/math.ov sha256:%s\n", tamperSrv.URL, mathSum),
		"app/main.ov": appSrc,
	})
	badOut, berr := exec.Command(self, "check", badDir, "--std", "../../std").CombinedOutput()
	if berr == nil || !strings.Contains(string(badOut), "checksum mismatch") {
		t.Fatalf("expected self check checksum mismatch failure, got err=%v\n%s", berr, badOut)
	}
}
