package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// LockCredentialFile coordinates the complete read/compare/replace operation
// across Auth instances, the panel and overlapping processes. The stable
// sidecar is never removed: renaming the data file must not change lock identity.
// Callers must release it before network I/O and must not acquire it recursively.
func LockCredentialFile(path string) (func(), error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("credential_path_missing")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	lockPath := path + ".lock"
	before, err := os.Lstat(lockPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if before != nil && !before.Mode().IsRegular() {
		return nil, errors.New("credential_lock_invalid")
	}
	// #nosec G304 -- administrator-owned credential path, never an HTTP value.
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	current, currentErr := os.Lstat(lockPath)
	if err != nil || currentErr != nil || !info.Mode().IsRegular() || !current.Mode().IsRegular() ||
		!os.SameFile(info, current) || (before != nil && !os.SameFile(before, info)) {
		_ = f.Close()
		return nil, errors.New("credential_lock_invalid")
	}
	if err := lockCredentialHandle(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { unlockCredentialHandle(f); _ = f.Close() }, nil
}
