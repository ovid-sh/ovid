//go:build !unix && !windows

package module

import (
	"errors"
	"time"
)

// Unsupported hosts must not run a guarded edit without mutual exclusion.
func LockWait(dir string, timeout time.Duration, waiting func(path string)) (func(), error) {
	return nil, errors.New("module writes require file locking, unavailable on this host")
}
