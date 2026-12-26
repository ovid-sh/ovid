package hostfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsRecovery(t *testing.T) {
	dir := t.TempDir()
	dst, bak, stage := filepath.Join(dir, "dst"), filepath.Join(dir, "backup"), filepath.Join(dir, "stage")
	for path, data := range map[string]string{dst: "old", stage: "new"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cause := errors.New("replace failed")
	if err := recoverReplacement(stage, dst, bak, cause, os.Rename); err != cause {
		t.Fatal(err)
	}
	if err := os.Rename(dst, bak); err != nil {
		t.Fatal(err)
	}
	err := recoverReplacement(stage, dst, bak, cause, func(string, string) error { return os.ErrPermission })
	if _, ok := errors.AsType[*RecoveryError](err); !ok || !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), "absent") {
		t.Fatal(err)
	}
	err = recoverReplacement(stage, dst, bak, cause, os.Rename)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "restored") {
		t.Fatal(err)
	}
	for path, want := range map[string]string{dst: "old", stage: "new"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatal(path, err)
		}
	}
}
