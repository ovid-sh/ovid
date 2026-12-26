package guest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRejectPrivateCreation(t *testing.T) {
	name := filepath.Join(t.TempDir(), "private")
	if fd := openFile(name, 1|64|128, 0600); fd != -38 {
		t.Fatalf("private create: %d", fd)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("file created")
	}
	if code := syscall(91, 1, 0600, 0, 0, 0, 0); code != -38 {
		t.Fatalf("chmod: %d", code)
	}
}
