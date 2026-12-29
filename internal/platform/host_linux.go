//go:build linux

package platform

import (
	"errors"
	"math"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// FreeMemoryAndDisk returns the free memory of the host and the space that
// the user can write in the file system of path, in bytes.
func FreeMemoryAndDisk(path string) (memory, disk uint64, err error) {
	var m unix.Sysinfo_t
	var d unix.Statfs_t
	if unix.Sysinfo(&m) != nil || unix.Statfs(path, &d) != nil || d.Bsize <= 0 || m.Unit == 0 {
		return 0, 0, errors.New("the free memory or the free disk space could not be read")
	}
	if m.Freeram > math.MaxUint64/uint64(m.Unit) || d.Bavail > math.MaxUint64/uint64(d.Bsize) {
		return 0, 0, errors.New("the free memory or the free disk space overflows")
	}
	return m.Freeram * uint64(m.Unit), d.Bavail * uint64(d.Bsize), nil
}

// PeakMemory returns the largest resident set of a process that ended, in
// bytes. It returns 0 when the state has no such value.
func PeakMemory(state *os.ProcessState) uint64 {
	if state == nil {
		return 0
	}
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok || usage.Maxrss <= 0 {
		return 0
	}
	// Linux reports ru_maxrss in KiB.
	return uint64(usage.Maxrss) * 1024
}

// PeerUID returns the user ID of the process at the other end of conn.
func PeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return int(cred.Uid), nil
}

// CanCreateIn reports whether the effective user can make a file in dir.
func CanCreateIn(dir string) bool {
	return unix.Faccessat(unix.AT_FDCWD, dir, unix.W_OK|unix.X_OK, unix.AT_EACCESS) == nil
}
