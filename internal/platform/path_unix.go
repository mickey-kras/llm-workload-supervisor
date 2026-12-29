//go:build unix

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// OpenAt opens name in the open directory dir. It does not follow a
// symbolic link, and it does not wait on a FIFO or a device. With
// directory, name must be a directory.
func OpenAt(dir *os.File, name string, directory bool) (*os.File, error) {
	flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if directory {
		flags |= unix.O_DIRECTORY
	}
	fd, err := unix.Openat(int(dir.Fd()), name, flags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

// OpenPath opens the absolute, clean path one component at a time from the
// root directory, with OpenAt. So a symbolic link that replaces a
// component cannot redirect the open. check runs on each opened component;
// last is true for the final one. With lastDirectory, the final component
// must be a directory. The path "/" gives the root directory without a
// check, and only with lastDirectory.
func OpenPath(path string, lastDirectory bool, check func(info os.FileInfo, last bool) error) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("path must be absolute and clean")
	}
	current, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	if path == "/" {
		if !lastDirectory {
			current.Close()
			return nil, errors.New("path names no file")
		}
		return current, nil
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		last := i == len(parts)-1
		next, err := openChecked(current, part, !last || lastDirectory, last, check)
		current.Close()
		if err != nil {
			return nil, err
		}
		current = next
	}
	return current, nil
}

// openChecked opens one component in dir and runs check on it.
func openChecked(dir *os.File, name string, directory, last bool, check func(info os.FileInfo, last bool) error) (*os.File, error) {
	file, err := OpenAt(dir, name, directory)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil {
		err = check(info, last)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
