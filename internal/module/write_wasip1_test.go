package module

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWASIWriteGuards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ovid.mod")
	if err := os.WriteFile(path, []byte("module demo\nentry demo\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if unlock, err := LockWait(dir, 0, nil); err == nil || unlock != nil {
		t.Fatal("unsupported lock succeeded")
	}
	if _, err := WriteFiles(map[string][]byte{path: []byte("bad")}, 0); err == nil {
		t.Fatal("source replacement succeeded")
	}
	if err := ReplaceFile(path, []byte("bad"), 0755); err == nil {
		t.Fatal("overwrote source with output")
	}
	if got := read(t, path); got != "module demo\nentry demo\n" {
		t.Fatalf("manifest changed: %q", got)
	}
	if err := ReplaceFile(filepath.Join(dir, "new"), []byte("public"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "new")); got != "public" {
		t.Fatal(got)
	}
	dest := filepath.Join(dir, "new")
	err := ReplaceFile(dest, []byte("changed"), 0755)
	if pe, ok := err.(*os.PathError); !ok || pe.Path != dest || !os.IsExist(err) {
		t.Fatalf("second publish: %v", err)
	}
	if got := read(t, filepath.Join(dir, "new")); got != "public" {
		t.Fatal(got)
	}
	noTemps(t, dir)
}
