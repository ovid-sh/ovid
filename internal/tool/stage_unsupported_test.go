//go:build windows || wasip1

package tool

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
)

func TestUnsupportedPrivateStaging(t *testing.T) {
	dir := mkmod(t, demo("package demo\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { return 0 }\nfunc TestOK(io *ovid/io.Cap) i64 { return 0 }\n"))
	var b bytes.Buffer
	for name, run := range map[string]func() int{
		"run":  func() int { return RunWith(dir, nil, RunOpts{}, &b) },
		"test": func() int { return TestWith(dir, TestOpts{}, &b) },
	} {
		b.Reset()
		code := run()
		result := last(t, b.String())
		msg, _ := result["message"].(string)
		hint, _ := result["hint"].(string)
		if code == ExitOK || result["error"] != "run" || !strings.Contains(msg, runtime.GOOS) ||
			!strings.Contains(msg, "private executable staging") || !strings.Contains(hint, "Linux x86-64") ||
			strings.Contains(hint, "TMPDIR") || strings.Contains(hint, "/proc") {
			t.Errorf("%s: %d %s", name, code, b.String())
		}
	}
}
