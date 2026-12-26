package module

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsModuleLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ovid.mod")
	src := []byte("module demo\nentry demo\n")
	if err := os.WriteFile(path, src, 0644); err != nil {
		t.Fatal(err)
	}
	release, err := LockWait(dir, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFiles(map[string][]byte{path: src}, 0); err != nil {
		release()
		t.Fatal(err)
	}
	reports := 0
	_, err = LockWait(dir, 50*time.Millisecond, func(string) { reports++ })
	release()
	if _, ok := errors.AsType[*LockTimeoutError](err); !ok {
		t.Fatalf("contender: %v", err)
	}
	if reports != 1 {
		t.Fatalf("waiting reports: %d", reports)
	}
	unlock, err := LockWait(dir, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}
