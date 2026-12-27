//go:build !wasip1

package module

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ovid/internal/hostfs"
)

func TestWindowsKeepRecoveryFiles(t *testing.T) {
	old := renameFile
	defer func() { renameFile = old }()
	var stage string
	renameFile = func(from, to string) error {
		stage = from
		return &hostfs.RecoveryError{Target: to, Err: errors.New("restore failed")}
	}
	path := filepath.Join(t.TempDir(), "file")
	data := []byte("new")
	files := map[string][]byte{path: data}
	if written, err := WriteFiles(files, 0); err == nil || len(written) != 0 || read(t, stage) != "new" {
		t.Fatal(written, err)
	}
	if err := ReplaceFile(path, data, 0); err == nil || read(t, stage) != "new" {
		t.Fatal(err)
	}
	renameFile = func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		return &hostfs.RecoveryError{Target: to, Published: true, Err: errors.New("cleanup failed")}
	}
	if written, err := WriteFiles(files, 0); err == nil || len(written) != 1 || written[0] != path {
		t.Fatal(written, err)
	}
}
