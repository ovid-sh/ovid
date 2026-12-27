//go:build !unix && !windows

package module

import (
	"context"
	"time"
)

// Unsupported hosts must not run a guarded edit without mutual exclusion.
func LockWaitContext(ctx context.Context, dir string, timeout time.Duration, waiting func(path string)) (func() error, error) {
	if _, err := Find(dir); err != nil {
		return nil, err
	}
	return nil, ErrLockUnsupported
}
