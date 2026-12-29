package guest

import (
	"os"
	"path/filepath"
	sys "syscall"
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

func TestReadRenamedDirectory(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old")
	if err := os.Mkdir(old, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "child"), nil, 0666); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(old)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(old, filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	// Some hosts implement fd_readdir itself by reopening the old path.
	var buf [8192]byte
	if _, err := sys.ReadDir(int(f.Fd()), buf[:], 0); err == sys.ENOENT {
		t.Skip("host fd_readdir cannot enumerate renamed directories")
	}
	entries, err := (&descriptor{File: f}).readBatch()
	if err != nil || len(entries) != 1 || entries[0].name != "child" {
		t.Fatalf("listing = %v, %v", entries, err)
	}
}

func TestReadDirectoryWithoutPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "child"), nil, 0666); err != nil {
		t.Fatal(err)
	}
	fd, err := sys.Open(dir, sys.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "unrelated")
	defer f.Close()
	entries, err := (&descriptor{File: f}).readBatch()
	if err != nil || len(entries) != 1 || entries[0].name != "child" || entries[0].ino == 0 {
		t.Fatalf("listing = %v, %v", entries, err)
	}
}

func TestSparseMapping(t *testing.T) {
	if _, ok := allocateRegion(0, poolSize+pageSize); ok {
		t.Fatal("oversized initial image accepted")
	}
	initImage("", nil, nil)
	before := freeCount
	p := mapRegion(128 << 20)
	if p < 0 || load64(p+(128<<20)-8) != 0 || freeCount != before {
		t.Fatal("sparse read allocated storage")
	}
	q := p + pageSize - 3
	store64(q, 0x12345678)
	if load64(q) != 0x12345678 || freeCount != before-2 {
		t.Fatal("cross-page store")
	}
	putBytes(q, []byte("hello\x00"))
	if cstr(q) != "hello" {
		t.Fatal("cross-page string")
	}
	if unmapRegion(p, 128<<20) != 0 || freeCount != before {
		t.Fatal("pages not released")
	}
}
