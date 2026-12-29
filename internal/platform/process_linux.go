//go:build linux

package platform

import (
	"errors"
	"time"

	"golang.org/x/sys/unix"
)

// ProcessHandle names one process. The kernel does not give the handle to a
// later process with the same PID.
type ProcessHandle struct{ fd int }

// OpenProcess returns a handle of the process pid. NoProcess reports an
// error for a process that ended.
func OpenProcess(pid int) (*ProcessHandle, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, err
	}
	return &ProcessHandle{fd: fd}, nil
}

// Terminate asks the process to stop.
func (p *ProcessHandle) Terminate() error {
	return unix.PidfdSendSignal(p.fd, unix.SIGTERM, nil, 0)
}

// WaitExit waits until the process ends or timeout passes. It reports
// whether the process ended.
func (p *ProcessHandle) WaitExit(timeout time.Duration) (bool, error) {
	fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, nil
		}
		n, err := unix.Poll(fds, int(remaining.Milliseconds())+1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return n > 0, err
	}
}

// Close releases the handle.
func (p *ProcessHandle) Close() error { return unix.Close(p.fd) }

// NoProcess reports whether err says that the process does not exist.
func NoProcess(err error) bool { return errors.Is(err, unix.ESRCH) }
