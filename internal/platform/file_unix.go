//go:build unix

package platform

import (
	"os"

	"golang.org/x/sys/unix"
)

// OpenNoFollow opens the file or, with directory, the directory at path
// for reading. It refuses a symbolic link as the last path component, and
// it does not wait on a FIFO or a device.
func OpenNoFollow(path string, directory bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Open(path, flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
