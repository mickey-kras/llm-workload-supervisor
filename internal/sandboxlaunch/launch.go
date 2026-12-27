package sandboxlaunch

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// Exit statuses, with the same meaning as in systemd.
const (
	ExitUsage     = 2
	ExitExec      = 203
	ExitNamespace = 226
)

const (
	checkOption = "--check"
	// The inner options run in the new namespaces. They are not an interface.
	innerCheckOption  = "--inner-check"
	innerLaunchOption = "--inner-launch"
	notifySocket      = "NOTIFY_SOCKET"
)

// namespaceCommand starts the inner launcher in a new user namespace with
// only the current user, and in a new private mount namespace. The Go
// runtime has threads, so this process cannot enter a user namespace itself.
var namespaceCommand = []string{
	"/usr/bin/unshare", "--user", "--map-current-user", "--mount", "--propagation", "private", "--keep-caps", "--", Path,
}

// Launcher runs the stages of the launcher.
type Launcher struct {
	system system
	run    func(argv, environment []string) ([]byte, error)
	exec   func(path string, argv, environment []string) error
	access func(path string, mode uint32) error
	stderr io.Writer
}

// New returns the launcher of this host.
func New(stderr io.Writer) Launcher {
	return Launcher{system: hostSystem(), run: runCommand, exec: unix.Exec, access: unix.Access, stderr: stderr}
}

func runCommand(argv, environment []string) ([]byte, error) {
	command := exec.Command(argv[0], argv[1:]...)
	command.Env = environment
	return command.CombinedOutput()
}

// Main runs one stage and returns the exit status. A successful launch does
// not return: the command replaces this process, so systemd sees one process.
func (l Launcher) Main(args, environment []string) int {
	status, err := l.stage(args, environment)
	if err != nil {
		fmt.Fprintln(l.stderr, "llm-sandbox-launch:", err)
	}
	return status
}

func (l Launcher) stage(args, environment []string) (int, error) {
	if len(args) == 1 && args[0] == checkOption {
		return l.checkHost(environment)
	}
	if len(args) == 1 && args[0] == innerCheckOption {
		return exitStatus(ExitNamespace, l.system.mount("tmpfs", "/tmp", "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, ""))
	}
	inner := len(args) > 0 && args[0] == innerLaunchOption
	if inner {
		args = args[1:]
	}
	spec, err := Parse(args)
	if err != nil {
		return ExitUsage, err
	}
	if inner {
		return l.launch(spec, environment)
	}
	// unshare has its own exit status. Check first, so a host that refuses
	// the namespaces gives the status that the supervisor knows.
	if status, err := l.checkHost(environment); err != nil {
		return status, err
	}
	argv := slices.Concat(namespaceCommand, []string{innerLaunchOption}, args)
	return ExitNamespace, l.exec(argv[0], argv, environment)
}

func exitStatus(status int, err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	return status, err
}

// checkHost makes the namespaces and one mount in a separate process.
func (l Launcher) checkHost(environment []string) (int, error) {
	output, err := l.run(slices.Concat(namespaceCommand, []string{innerCheckOption}), withoutNotify(environment))
	if err == nil {
		return 0, nil
	}
	return ExitNamespace, fmt.Errorf("this host refuses the sandbox namespaces: %w: %s", err, strings.TrimSpace(string(output)))
}

func (l Launcher) launch(s Spec, environment []string) (int, error) {
	// Capabilities belong to a thread, and exec keeps those of the caller.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := l.system.build(s); err != nil {
		return ExitNamespace, err
	}
	if err := l.system.dropPrivileges(); err != nil {
		return ExitNamespace, err
	}
	if err := l.access(s.Command[0], unix.X_OK); err != nil {
		return ExitExec, fmt.Errorf("%s: %w", s.Command[0], err)
	}
	if err := notifyReady(environment); err != nil {
		return ExitNamespace, fmt.Errorf("tell systemd that the sandbox is ready: %w", err)
	}
	return ExitExec, l.exec(s.Command[0], s.Command, withoutNotify(environment))
}

// notifyReady ends the start job of a Type=notify unit. It does nothing for
// a process that systemd does not wait for.
func notifyReady(environment []string) error {
	address := ""
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, notifySocket+"="); ok {
			address = value
		}
	}
	if address == "" {
		return nil
	}
	connection, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: address, Net: "unixgram"})
	if err != nil {
		return err
	}
	_, err = connection.Write([]byte("READY=1"))
	return errors.Join(err, connection.Close())
}

func withoutNotify(environment []string) []string {
	return slices.DeleteFunc(slices.Clone(environment), func(entry string) bool {
		return strings.HasPrefix(entry, notifySocket+"=")
	})
}
