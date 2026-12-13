//go:build !windows

package auth

import (
	"os"
	"syscall"
)

func lockCredentialHandle(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

func unlockCredentialHandle(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
