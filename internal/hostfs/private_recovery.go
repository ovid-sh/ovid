package hostfs

import (
	"fmt"
	"os"
)

// RecoveryError tells callers to leave recovery files alone. Published
// distinguishes a successful replacement followed by a failed backup cleanup.
type RecoveryError struct {
	Target    string
	Published bool
	Err       error
}

func (e *RecoveryError) Error() string { return e.Err.Error() }
func (e *RecoveryError) Unwrap() error { return e.Err }

// ReplaceFileW may move the original to backup even when it fails (1177).
// Restore only into an absent destination, never over another writer's file.
func recoverReplacement(from, to, backup string, cause error, moveNew func(string, string) error) error {
	_, dstErr := os.Lstat(to)
	_, bakErr := os.Lstat(backup)
	if dstErr == nil && os.IsNotExist(bakErr) {
		return cause
	}
	if os.IsNotExist(dstErr) && bakErr == nil {
		if err := moveNew(backup, to); err == nil {
			return fmt.Errorf("%w (original restored)", cause)
		} else {
			cause = fmt.Errorf("%w; restore failed: %w", cause, err)
		}
	}
	state := func(path string) string {
		_, err := os.Lstat(path)
		if err == nil {
			return "present"
		}
		if os.IsNotExist(err) {
			return "absent"
		}
		return err.Error()
	}
	return &RecoveryError{Target: to, Err: fmt.Errorf("%w; manual recovery required: destination %q (%s), backup %q (%s), staging %q (%s)", cause, to, state(to), backup, state(backup), from, state(from))}
}
