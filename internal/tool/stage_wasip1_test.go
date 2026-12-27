package tool

import (
	"bytes"
	"os"
	"testing"
)

func TestWASIPrivateStaging(t *testing.T) {
	dir := mkmod(t, demo("package demo\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { return 0 }\nfunc TestOK(io *ovid/io.Cap) i64 { return 0 }\n"))
	var b bytes.Buffer
	for name, run := range map[string]func() int{
		"run":  func() int { return RunWith(dir, nil, RunOpts{}, &b) },
		"test": func() int { return TestWith(dir, TestOpts{}, &b) },
	} {
		b.Reset()
		code := run()
		result := last(t, b.String())
		if code == ExitOK || result["error"] != "run" || result["message"] != os.ErrPermission.Error() {
			t.Errorf("%s: %d %s", name, code, b.String())
		}
	}
}
