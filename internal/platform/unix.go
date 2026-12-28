//go:build unix

package platform

import (
	"errors"
	"os"
	"syscall"
)

// FileOwner returns the UID of the user that owns the file. ok is false
// when the file information does not come from the operating system.
func FileOwner(info os.FileInfo) (uid uint32, ok bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Uid, true
}

// WouldBlock reports an error of a lock attempt that did not wait, when
// another holder has the lock.
func WouldBlock(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}

// StopSignals returns the signals that ask a command to stop: the
// interrupt of the terminal and the termination request of the service
// manager.
func StopSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

// NoFollow and NonBlock are flags for os.OpenFile. NoFollow refuses a
// symbolic link as the last path component. NonBlock keeps the open of a
// FIFO or a device from waiting.
const (
	NoFollow = syscall.O_NOFOLLOW
	NonBlock = syscall.O_NONBLOCK
)

// FileGroup returns the GID of the group of the file. ok is false when the
// file information does not come from the operating system.
func FileGroup(info os.FileInfo) (gid uint32, ok bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return stat.Gid, true
}
