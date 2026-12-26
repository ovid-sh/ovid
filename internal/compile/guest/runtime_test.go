package guest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVectors(t *testing.T) {
	for _, env := range [][]string{nil, {"A=B", "EMPTY="}} {
		initImage("abc", []string{"program", "arg"}, env)
		argv := load64(capBase + 8)
		if load64(capBase) != 2 || cstr(load64(argv)) != "program" || cstr(load64(argv+8)) != "arg" || load64(argv+16) != 0 {
			t.Fatal("invalid argv")
		}
		envp := argv + 24
		for _, s := range env {
			if got := cstr(load64(envp)); got != s {
				t.Fatalf("got %q, want %q", got, s)
			}
			envp += 8
		}
		if load64(envp) != 0 {
			t.Fatal("unterminated envp")
		}
	}
}

func TestMappingLifetime(t *testing.T) {
	initImage("", nil, nil)
	// Simulate backing storage larger than the initial guest region.
	mem = append(mem, 0)[:len(mem)]
	last := int64(len(mem)) - 1
	for _, b := range [][]byte{read(last), write(last)} {
		if len(b) != 1 || cap(b) != 1 {
			t.Fatalf("guest slice exposes %d bytes", cap(b))
		}
	}
	first := mapRegion(1)
	heap := mapRegion(pageSize + 1)
	later := mapRegion(1)
	if first%pageSize != 0 || heap != first+pageSize || later != heap+2*pageSize {
		t.Fatal(first, heap, later)
	}
	store64(heap, 42)
	store64(later, 99)
	if unmapRegion(heap, pageSize+1) != 0 || load64(later) != 99 {
		t.Fatal("independent mapping lost")
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("read from released mapping succeeded")
			}
		}()
		load8(heap)
	}()
	if mapRegion(2*pageSize) != heap || load64(heap) != 0 || load64(later) != 99 {
		t.Fatal("invalid mapping reuse")
	}
	if unmapRegion(first, 1) != 0 || unmapRegion(first, 1) != -22 {
		t.Fatal("unexpected unmap result")
	}
}

func TestOpenFlagsAndErrors(t *testing.T) {
	initImage("ab", nil, nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("prefix"), 0600); err != nil {
		t.Fatal(err)
	}
	if fd := openFile(path, 65536, 0); fd != -20 {
		t.Fatalf("O_DIRECTORY on file: %d", fd)
	}
	if fd := openFile(path, 65536|512|1, 0); fd >= 0 {
		t.Fatal("truncated file")
	}
	missing := filepath.Join(dir, "missing")
	if fd := openFile(missing, 65536|64, 0600); fd >= 0 {
		t.Fatal("created file")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if fd := openFile(filepath.Join(path, "child"), 0, 0); fd != -20 {
		t.Fatalf("child of regular file: %d", fd)
	}
	fd := openFile(path, 1|1024, 0)
	if fd < 0 {
		t.Fatalf("open: %d", fd)
	}
	defer syscall(3, fd, 0, 0, 0, 0, 0)
	if got := syscall(77, fd, -1, 0, 0, 0, 0); got != -22 {
		t.Fatalf("negative truncate: %d", got)
	}
	if syscall(1, fd, roBase, 1, 0, 0, 0) != 1 || syscall(18, fd, roBase+1, 1, 0, 0, 0) != 1 {
		t.Fatal("append failed")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "prefixab" {
		t.Fatalf("append: %q, %v", data, err)
	}
}

func TestStatModes(t *testing.T) {
	for mode, want := range map[os.FileMode]int64{
		0: 0100000, os.ModeDir: 0040000, os.ModeDevice: 0060000, os.ModeDevice | os.ModeCharDevice: 0020000,
		os.ModeSocket: 0140000, os.ModeNamedPipe: 0010000, os.ModeSymlink: 0120000,
	} {
		if got := statMode(mode | 0644); got != want|0644 {
			t.Fatalf("mode %v: %o", mode, got)
		}
	}
}

func TestDirectoryRecords(t *testing.T) {
	initImage("", nil, nil)
	dir := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	fd := openFile(dir, 65536, 0)
	if fd < 0 {
		t.Fatalf("open: %d", fd)
	}
	defer syscall(3, fd, 0, 0, 0, 0, 0)
	p := load64(capBase + 16)
	var prev, offset int64
	for range 2 {
		if n := getdents(fd, p, 24); n != 24 {
			t.Fatalf("read one record: %d", n)
		}
		ino := load64(p)
		if ino == 0 || ino == prev || load64(p+8) <= offset || load16(p+16) != 24 || load8(p+18) != 8 {
			t.Fatalf("bad dirent: %x", read(p)[:24])
		}
		prev, offset = ino, load64(p+8)
	}
	if n := getdents(fd, p, 24); n != 0 {
		t.Fatalf("EOF: %d", n)
	}
}
