//go:build linux || darwin || windows || wasip1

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
	// Restore the host allocation before the next image releases it.
	original := mem
	defer func() { mem = original }()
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

func TestHostModeRoundTrip(t *testing.T) {
	for mode := int64(0); mode <= 07777; mode++ {
		if got := statMode(hostMode(mode)) & 07777; got != mode {
			t.Fatalf("%#o became %#o", mode, got)
		}
	}
}

func TestUnsupportedOpenAndFileOnlyUnlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if fd := openFile(path, 1|512|131072, 0); fd >= 0 {
		t.Fatal("unsupported O_NOFOLLOW accepted")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
		t.Fatalf("target changed: %q (%v)", b, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	initImage(path+"\x00", nil, nil)
	if r := syscall(87, roBase, 0, 0, 0, 0, 0); r >= 0 {
		t.Fatal("unlinked directory")
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		t.Fatal("missing directory")
	}
}

func TestDirectoryBatchSurvivesRemoval(t *testing.T) {
	initImage("", nil, nil)
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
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
	if n := getdents(fd, p, 24); n != 24 {
		t.Fatalf("read first record: %d", n)
	}
	if len(files[fd].pending) < 2 {
		t.Fatal("missing buffered entries")
	}
	if err := os.Remove(filepath.Join(dir, files[fd].pending[0].name)); err != nil {
		t.Fatal(err)
	}
	if n := getdents(fd, p, 48); n != 48 {
		t.Fatalf("lost buffered records: %d", n)
	}
	if n := getdents(fd, p, 48); n != 0 {
		t.Fatalf("EOF: %d", n)
	}
}

func TestStatFields(t *testing.T) {
	initImage("", nil, nil)
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("hello"), 0666); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	fd := openFile(path, 0, 0)
	if fd < 0 {
		t.Fatal(fd)
	}
	defer syscall(3, fd, 0, 0, 0, 0, 0)
	p := mapRegion(pageSize)
	copy(write(p), path+"\x00")
	a, b := p+2048, p+2304
	if code := syscall(5, fd, a, 0, 0, 0, 0); code != 0 {
		t.Fatal(code)
	}
	if code := syscall(262, -100, p, b, 0, 0, 0); code != 0 {
		t.Fatal(code)
	}
	for _, off := range []int64{0, 8, 16, 24, 32, 48, 88, 96, 104, 112} {
		if load64(a+off) != load64(b+off) {
			t.Errorf("stat mismatch at %d", off)
		}
	}
	if load64(a+8) == 0 || load64(a+16) != 1 || load64(a+48) != 5 || load64(a+72) == 0 || load64(a+104) == 0 {
		t.Fatalf("bad stat: %x", read(a)[:144])
	}
	if load64(a+88) != info.ModTime().Unix() || load64(a+96) != int64(info.ModTime().Nanosecond()) {
		t.Fatalf("mtime = %d.%09d, want %v", load64(a+88), load64(a+96), info.ModTime())
	}
}
