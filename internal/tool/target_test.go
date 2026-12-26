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
  ovid/io.Print(io, ovid/io.Arg(io, 1))
  return 0
}
`))
	for _, tc := range []struct{ target, platform, suffix, magic string }{
		{"linux", "linux/amd64", "", "\x7fELF"},
		{"windows", "windows/amd64", ".exe", "MZ"},
		{"macos", "darwin/arm64", "", "\xcf\xfa\xed\xfe"},
		{"wasm", "wasip1/wasm", ".wasm", "\x00asm\x01\x00\x00\x00"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var b bytes.Buffer
			if code := BuildWith(dir, BuildOpts{Target: tc.target}, &b); code != 0 {
				t.Fatal(b.String())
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
				out, err := exec.Command(path, "hello").CombinedOutput()
				if err != nil || string(out) != "hello" {
					t.Fatalf("run: %s (%v)", out, err)
				}
			}
		})
	}
}

func TestBuildTargetErrors(t *testing.T) {
	for _, opts := range []BuildOpts{{Target: "unknown"}, {Target: "wasm", VerifyElide: true}} {
		var b bytes.Buffer
		if code := BuildWith(t.TempDir(), opts, &b); code != ExitFail || !bytes.Contains(b.Bytes(), []byte(`"error":"compile"`)) {
			t.Fatal(b.String())
		}
	}
}
