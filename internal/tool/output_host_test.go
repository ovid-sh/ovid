//go:build windows || wasip1

package tool

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ovid/internal/module"
)

func TestHostBuildOutput(t *testing.T) {
	dir := mkmod(t, demo("package demo\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { return 0 }\n"))
	out := filepath.Join(dir, "program")
	if runtime.GOOS == "wasip1" {
		err := module.ReplaceFile(out, []byte("private"), 0600)
		if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "protected output staging") {
			t.Fatalf("expected protected staging error: %v", err)
		}
	}
	var b bytes.Buffer
	if code := BuildWith(dir, BuildOpts{Out: out}, &b); code != ExitOK || last(t, b.String())["ok"] != true {
		t.Fatal(b.String())
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		t.Fatalf("missing public build output: %v", err)
	}
}
