//go:build unix || windows

package module

import (
	"os"
	"path/filepath"
	"time"
)

// LockWait serializes writers across hosts by exclusively creating the same
// name, independent of the inode replaced by fetch --pin. Never steal a
// possibly live marker on timeout.
func LockWait(dir string, timeout time.Duration, waiting func(string)) (func() error, error) {
	root, err := Find(dir)
	if err != nil {
		return nil, err
	}
	manifest := filepath.Join(root, "ovid.mod")
	marker := filepath.Join(root, ".ovid-write.lock")
	start := time.Now()
	pause := time.Millisecond
	for {
		path := manifest
		release, err := tryManifestLock(manifest)
		if err != nil {
			return nil, err
		}
		if release != nil {
			path = marker
			f, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err == nil {
				f.Close()
				return func() error {
					defer release()
					return os.Remove(marker)
				}, nil
			}
			release()
			if !os.IsExist(err) {
				return nil, err
			}
		}
		waited := time.Since(start)
		if waited >= timeout {
			return nil, &LockTimeoutError{Path: path, Waited: waited.Round(time.Millisecond)}
		}
		if waiting != nil {
			waiting(path)
			waiting = nil
		}
		time.Sleep(min(pause, timeout-waited))
		pause = min(2*pause, 50*time.Millisecond)
	}
}
