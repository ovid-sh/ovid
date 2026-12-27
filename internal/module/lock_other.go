//go:build !unix

package module

import (
	"errors"
	"time"
)

// Never edit a shared module without mutual exclusion.
func LockWait(dir string, timeout time.Duration, waiting func(path string)) (unlock func(), err error) {
	if _, err := Find(dir); err != nil {
		return nil, err
	}
	return nil, errors.New("module writes require file locking, unavailable on this host")
}
