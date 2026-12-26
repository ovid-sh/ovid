//go:build linux || darwin

package guest

import (
	"path/filepath"
	sys "syscall"
	"testing"
	"time"
)

func TestDirectoryOpenFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fifo")
	if err := sys.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	ch := make(chan int64, 1)
	go func() { ch <- openFile(path, 65536, 0) }()
	select {
	case code := <-ch:
		if code != -20 {
			t.Fatalf("directory open: %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("directory open waited for a FIFO writer")
	}
}
