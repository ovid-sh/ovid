package tool

import (
	"bytes"
	"strings"
	"testing"
)

func TestWASIExistingOutput(t *testing.T) {
	dir := mkmod(t, demo("package demo\nimport ovid/io\nfunc main(io *ovid/io.Cap) i64 { return 0 }\n"))
	var b bytes.Buffer
	if code := BuildWith(dir, BuildOpts{}, &b); code != ExitOK {
		t.Fatal(b.String())
	}
	dest := last(t, b.String())["output"].(string)
	b.Reset()
	code := BuildWith(dir, BuildOpts{}, &b)
	r := last(t, b.String())
	msg, _ := r["message"].(string)
	hint, _ := r["hint"].(string)
	if code != ExitFail || r["error"] != "write" || !strings.Contains(msg, dest) ||
		strings.Contains(msg, ".ovid-tmp") || !strings.Contains(hint, "-o") {
		t.Fatal(b.String())
	}
}
