//go:build linux || darwin

package store

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// lockDir marks the database's directory as used by this process (shared) or
// takes it over for a restore (exclusive). It locks the directory because the
// database file itself is replaced, SQLite has its own locks on it, and an
// extra lock file could end up owned by root. The lock lasts until the file
// is closed or the process ends.
//
// An error is returned only when the lock is held the other way: filesystems
// without flock still work, just without this protection.
func lockDir(dir string, exclusive bool, wait time.Duration) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, nil
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		held := errors.Is(err, syscall.EWOULDBLOCK)
		if held && time.Now().Before(deadline) || errors.Is(err, syscall.EINTR) {
			continue
		}
		f.Close()
		if held {
			return nil, ErrInUse
		}
		return nil, nil
	}
}

// syncDir makes renames in dir survive a power failure.
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}
