package hostfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPrivateErrors(t *testing.T) {
	if err := requireACLs(0); err == nil || !strings.Contains(err.Error(), "persistent ACLs") {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "missing", "stage")
	_, err := CreatePrivate(path)
	if pe, ok := errors.AsType[*os.PathError](err); !ok || pe.Path != path {
		t.Fatal(err)
	}
}
