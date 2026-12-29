package tool

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBuildTargets(t *testing.T) {
	dir := mkmod(t, demo(`package demo
import ovid/io
func main(io *ovid/io.Cap) i64 {
  var value bytes, e i64 = ovid/io.Getenv(io, "OVID_TARGET_TEST")
  if e != 0 {
    return 1
  }
  var _, absent i64 = ovid/io.Getenv(io, "OVID_TARGET_MISSING")
  if absent != ovid/io.E_NOENT {
    return 2
  }
  ovid/io.Print(io, ovid/io.Arg(io, 1))
  ovid/io.Print(io, value)
  return 0
}
`))
	for _, tc := range []struct{ target, platform, suffix, magic string }{
		{"linux", "linux/amd64", "", "\x7fELF"},
		{"windows", "windows/amd64", ".exe", "MZ"},
		{"macos", "darwin/arm64", "", "\xcf\xfa\xed\xfe"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			// A portable build must not consult the caller's shared cache.
			cache := filepath.Join(t.TempDir(), "shared")
			t.Setenv("GOCACHE", cache)
			t.Setenv("GOCACHEPROG", filepath.Join(t.TempDir(), "missing-helper"))
			var b bytes.Buffer
			if code := BuildWith(dir, BuildOpts{Target: tc.target}, &b); code != 0 {
				t.Fatal(b.String())
			}
			if _, err := os.Stat(cache); !os.IsNotExist(err) {
				t.Fatalf("used shared cache: %v", err)
			}
			var receipt map[string]any
			if err := json.Unmarshal(b.Bytes(), &receipt); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "bin", "demo"+tc.suffix)
			_, syscalls := receipt["syscalls"]
			if receipt["target"] != tc.platform || receipt["output"] != path || syscalls != (tc.target == "linux") {
				t.Fatal(b.String())
			}
			bin, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(bin, []byte(tc.magic)) || receipt["bytes"] != float64(len(bin)) {
				t.Fatalf("wrong binary for %s", tc.platform)
			}
			if tc.platform == runtime.GOOS+"/"+runtime.GOARCH {
				cmd := exec.Command(path, "hello")
				cmd.Env = []string{"OVID_TARGET_TEST= world"}
				out, err := cmd.CombinedOutput()
				if err != nil || string(out) != "hello world" {
					t.Fatalf("run: %s (%v)", out, err)
				}
			}
		})
	}
}

func TestBuildTargetErrors(t *testing.T) {
	for _, opts := range []BuildOpts{{Target: "unknown"}, {Target: "macos", VerifyElide: true}} {
		var b bytes.Buffer
		if code := BuildWith(t.TempDir(), opts, &b); code != ExitFail || !bytes.Contains(b.Bytes(), []byte(`"error":"compile"`)) {
			t.Fatal(b.String())
		}
	}
}
