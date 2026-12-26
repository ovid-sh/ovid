package module

import (
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// A stable sidecar survives replacement of ovid.mod by fetch --pin.
// With share mode zero, only one handle can exist, even across processes.
// Windows releases the handle when its owner exits.
func LockWait(dir string, timeout time.Duration, waiting func(string)) (func(), error) {
	root, err := Find(dir)
	if err != nil {
		return nil, err
	}
	p := filepath.Join(root, ".ovid", "write.lock")
	if err = os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return nil, err
	}
	path, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	pause := time.Millisecond
	const sharingViolation = syscall.Errno(32)
	for {
		h, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return func() { syscall.CloseHandle(h) }, nil
		}
		if err != sharingViolation {
			return nil, &os.PathError{Op: "lock", Path: p, Err: err}
		}
		waited := time.Since(start)
		if waited >= timeout {
			return nil, &LockTimeoutError{Path: p, Waited: waited.Round(time.Millisecond)}
		}
		if waiting != nil {
			waiting(p)
			waiting = nil
		}
		time.Sleep(min(pause, timeout-waited))
		pause = min(2*pause, 50*time.Millisecond)
	}
}
