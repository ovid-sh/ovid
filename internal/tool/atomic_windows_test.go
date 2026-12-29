package tool

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWindowsAtomicPaths(t *testing.T) {
	dir := mkmod(t, demo(`package demo
import ovid/io
func main(io *ovid/io.Cap) i64 {
  var path bytes = ovid/io.Arg(io, 1)
  if ovid/io.WriteFileAtomic(io, path, "first", 420) != 0 {
    return 1
  }
  return ovid/io.WriteFileDurable(io, path, "second", 420)
}
`))
	bin := filepath.Join(dir, "test.exe")
	var b bytes.Buffer
	if BuildWith(dir, BuildOpts{Out: bin, Target: "windows"}, &b) != 0 {
		t.Fatal(b.String())
	}
	path := filepath.Join(t.TempDir(), "out")
	if out, err := exec.Command(bin, path).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "second" {
		t.Fatalf("%s: %v", data, err)
	}
}
