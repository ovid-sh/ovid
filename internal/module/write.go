package module

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	"ovid/internal/hostfs"
)

const sourceWritesSupported = runtime.GOOS != "wasip1"

// WriteFiles replaces or creates several files as close to all-or-nothing
// as a filesystem allows, which is not all-or-nothing. Every new content
// goes to its own temp file in the target's directory and is fsynced; a
// failure there changes no file. Only when all of them are written are
// they renamed into place, one by one, in path order, and then each
// directory is fsynced. If a rename fails, written lists the files already
// replaced. A RecoveryError identifies any path needing manual recovery.
// If a directory sync fails, written lists
// every file, all with their new text, whose rename may not yet be
// durable. Temps outside recovery are removed (a process killed between
// renames leaves them, and the same partial state, behind). Mode 0 keeps
// an existing file's mode (0644 for a new one).
func WriteFiles(files map[string][]byte, mode os.FileMode) (written []string, err error) {
	return WriteFilesContext(context.Background(), files, mode)
}

// WriteFilesContext allows cancellation up to publication. Finish an active
// rename batch under the lock to avoid introducing a partial write on Ctrl-C.
func WriteFilesContext(ctx context.Context, files map[string][]byte, mode os.FileMode) (written []string, err error) {
	if !sourceWritesSupported {
		return nil, os.ErrPermission
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	tmps := map[string]string{}
	defer func() {
		for _, t := range tmps {
			os.Remove(t)
		}
	}()
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		t, err := writeTemp(p, files[p], mode, true)
		if err != nil {
			return nil, err
		}
		tmps[p] = t
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dirs := map[string]bool{}
	for _, p := range paths {
		if err := renameFile(tmps[p], p); err != nil {
			if recovery, ok := errors.AsType[*hostfs.RecoveryError](err); ok {
				delete(tmps, p)
				if recovery.Published {
					written = append(written, p)
				}
			}
			return written, err
		}
		delete(tmps, p)
		written = append(written, p)
		dirs[filepath.Dir(p)] = true
	}
	for d := range dirs {
		if err := syncDirOf(d); err != nil {
			return written, err
		}
	}
	return written, nil
}

// renameFile and syncDirOf are WriteFiles's steps that can fail after a
// file has changed; tests replace them to fail on purpose.
var (
	renameFile = hostfs.Publish
	syncDirOf  = syncDir
)

// ReplaceFile replaces or creates p in one step, through a temp file in its
// directory and a rename, so a reader sees the old file or the new one and
// a program running from p can be replaced. Nothing is synced: it is for a
// file that can be made again, like a build's output, where WriteFiles is
// for source. Mode 0 means what it does to WriteFiles.
func ReplaceFile(p string, src []byte, mode os.FileMode) error {
	if runtime.GOOS == "wasip1" {
		// Preview 1 has no chmod. Only allow new, public build artifacts,
		// never source replacement or a supposedly private temp file.
		if mode != 0755 {
			return fmt.Errorf("protected output staging is unsupported on %s: %w", runtime.GOOS, os.ErrPermission)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			return err
		}
		// The staging name is public too. Link publishes the complete
		// file without replacing a destination created in the meantime.
		f, err := os.CreateTemp(filepath.Dir(p), ".output.*.ovid-tmp")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(src)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		err = os.Link(f.Name(), p)
		if os.IsExist(err) {
			return &os.PathError{Op: "publish", Path: p, Err: os.ErrExist}
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	t, err := writeTemp(p, src, mode, false)
	if err != nil {
		return err
	}
	if err := renameFile(t, p); err != nil {
		if _, ok := errors.AsType[*hostfs.RecoveryError](err); !ok {
			os.Remove(t)
		}
		return err
	}
	return nil
}

// writeTemp writes src to a fresh temp file next to p, and syncs it if sync.
func writeTemp(p string, src []byte, mode os.FileMode, sync bool) (string, error) {
	if mode == 0 {
		mode = 0o644
		if st, err := os.Stat(p); err == nil {
			mode = st.Mode().Perm()
		}
	}
	f, err := hostfs.Stage(p)
	if err != nil {
		return "", err
	}
	_, err = f.Write(src)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil && sync {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func syncDir(d string) error {
	if runtime.GOOS == "windows" {
		return nil
	} // Windows does not support directory fsync.
	f, err := os.Open(d)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
