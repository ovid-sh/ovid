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
	if err := module.ReplaceFile(out, []byte("private"), 0600); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("lost permission error: %v", err)
	}
	var b bytes.Buffer
	code := BuildWith(dir, BuildOpts{Out: out}, &b)
	result := last(t, b.String())
	if runtime.GOOS == "wasip1" {
		if code != ExitOK || result["ok"] != true {
			t.Fatal(b.String())
		}
		if info, err := os.Stat(out); err != nil || info.Size() == 0 {
			t.Fatalf("missing public build output: %v", err)
		}
		return
	}
	msg, _ := result["message"].(string)
	if code != ExitFail || result["error"] != "unsupported_host" || !strings.Contains(msg, "protected output staging") || !strings.Contains(msg, runtime.GOOS) || result["hint"] == nil {
		t.Fatal(b.String())
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("unexpected output: %v", err)
	}
}
