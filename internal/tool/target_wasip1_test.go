package tool

import (
	"bytes"
	"testing"
)

func TestWASIRejectPortableBuild(t *testing.T) {
	var b bytes.Buffer
	if BuildWith("missing", BuildOpts{Target: "windows"}, &b) != ExitFail || !bytes.Contains(b.Bytes(), []byte("private build directories")) {
		t.Fatalf("expected refusal before loading source, got %s", b.String())
	}
}
