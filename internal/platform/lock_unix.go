//go:build unix

package platform

import (
	"os"

	"golang.org/x/sys/unix"
)

// OpenLockFile opens the lock file at path for a lock between processes. It
// makes a missing file with a private mode, and refuses a symbolic link.
func OpenLockFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// TryLock takes the lock of the file and does not wait: a shared lock for
// readers, or an exclusive lock. WouldBlock reports the error of a lock
// that another holder has.
func TryLock(file *os.File, shared bool) error {
	operation := unix.LOCK_EX | unix.LOCK_NB
	if shared {
		operation = unix.LOCK_SH | unix.LOCK_NB
	}
	return unix.Flock(int(file.Fd()), operation)
}

// Unlock releases the lock of the file.
func Unlock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
