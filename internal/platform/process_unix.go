//go:build unix

package platform

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// DetachSession moves the process to a new session and makes it ignore the
// hangup of a terminal and a closed pipe. The process then does not stop
// with the program that started it.
func DetachSession() error {
	signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE)
	_, err := syscall.Setsid()
	return err
}

// IsolateCommand gives the command its own process group. A cancel of the
// command context asks the whole group to stop, and the command dies when
// its parent dies.
func IsolateCommand(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGTERM) }
}

// RequestStop asks the process to stop. The process can finish its work
// first.
func RequestStop(process *os.Process) error {
	return process.Signal(syscall.SIGTERM)
}
