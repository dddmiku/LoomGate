//go:build windows

package auth

import (
	"os"
	"syscall"
	"unsafe"
)

var credentialKernel = syscall.NewLazyDLL("kernel32.dll")
var credentialLockFile = credentialKernel.NewProc("LockFileEx")
var credentialUnlockFile = credentialKernel.NewProc("UnlockFileEx")

func lockCredentialHandle(f *os.File) error {
	operation := &syscall.Overlapped{}
	// #nosec G103 -- synchronous LockFileEx; operation lives through the call.
	result, _, err := credentialLockFile.Call(f.Fd(), 2, 0, 1, 0, uintptr(unsafe.Pointer(operation)))
	if result == 0 {
		return err
	}
	return nil
}

func unlockCredentialHandle(f *os.File) {
	operation := &syscall.Overlapped{}
	// #nosec G103 -- synchronous unlock of the same byte range and handle.
	_, _, _ = credentialUnlockFile.Call(f.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(operation)))
}
