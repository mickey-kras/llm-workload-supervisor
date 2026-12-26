package sandboxlaunch

import (
	"bytes"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type launchFixture struct {
	recorder
	stderr bytes.Buffer
	ran    []string
	runErr error
	noExec error
	argv   []string
	env    []string
}

func (f *launchFixture) launcher() Launcher {
	return Launcher{
		system: f.system(), stderr: &f.stderr,
		run: func(argv, environment []string) ([]byte, error) {
			f.ran, f.env = argv, environment
			return []byte("uid_map: refused\n"), f.runErr
		},
		exec: func(path string, argv, environment []string) error {
			f.argv, f.env = argv, environment
			if path != argv[0] {
				return errors.New("different path")
			}
			return unix.ENOEXEC // A real exec does not return.
		},
		access: func(string, uint32) error { return f.noExec },
	}
}

func fixtureArgs() []string {
	spec := fixtureSpec()
	return append(spec.Args(), spec.Command...)
}

func TestLaunchChecksTheHostThenEntersTheNamespaces(t *testing.T) {
	f := &launchFixture{}
	environment := []string{"A=b", "NOTIFY_SOCKET=/run/notify"}
	if status := f.launcher().Main(fixtureArgs(), environment); status != ExitNamespace {
		t.Fatalf("status = %d", status)
	}
	if want := append(slices.Clone(namespaceCommand), innerCheckOption); !slices.Equal(f.ran, want) {
		t.Fatalf("check = %v", f.ran)
	}
	if want := slices.Concat(namespaceCommand, []string{innerLaunchOption}, fixtureArgs()); !slices.Equal(f.argv, want) || !slices.Equal(f.env, environment) {
		t.Fatalf("exec = %v in %v", f.argv, f.env)
	}
}

func TestLaunchReportsAHostThatRefusesTheNamespaces(t *testing.T) {
	for _, args := range [][]string{fixtureArgs(), {checkOption}} {
		f := &launchFixture{runErr: errors.New("exit status 1")}
		if status := f.launcher().Main(args, nil); status != ExitNamespace || f.argv != nil || !strings.Contains(f.stderr.String(), "uid_map: refused") {
			t.Fatalf("status = %d, exec = %v, stderr = %q", status, f.argv, f.stderr.String())
		}
	}
	f := &launchFixture{}
	if status := f.launcher().Main([]string{checkOption}, []string{"NOTIFY_SOCKET=x"}); status != 0 || len(f.env) != 0 {
		t.Fatalf("status = %d, environment = %v", status, f.env)
	}
}

func TestInnerCheckMounts(t *testing.T) {
	f := &launchFixture{}
	if status := f.launcher().Main([]string{innerCheckOption}, nil); status != 0 || len(f.calls) != 1 {
		t.Fatalf("status = %d, calls = %v", status, f.calls)
	}
	f = &launchFixture{recorder: recorder{fail: "mount", err: unix.EPERM}}
	if status := f.launcher().Main([]string{innerCheckOption}, nil); status != ExitNamespace {
		t.Fatalf("status = %d", status)
	}
}

func TestInnerLaunchReportsReadyThenRunsTheCommand(t *testing.T) {
	address := filepath.Join(t.TempDir(), "n")
	socket, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: address, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	f := &launchFixture{}
	status := f.launcher().Main(append([]string{innerLaunchOption}, fixtureArgs()...), []string{"NOTIFY_SOCKET=" + address, "A=b"})
	if status != ExitExec || !slices.Equal(f.argv, fixtureSpec().Command) || !slices.Equal(f.env, []string{"A=b"}) {
		t.Fatalf("status = %d, exec = %v in %v", status, f.argv, f.env)
	}
	if !strings.HasPrefix(f.calls[len(f.calls)-1], "capset") {
		t.Fatalf("the command ran before the privileges were dropped: %v", f.calls)
	}
	if err := socket.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 64)
	n, err := socket.Read(message)
	if err != nil || string(message[:n]) != "READY=1" {
		t.Fatalf("notification = %q, %v", message[:n], err)
	}
}

func TestInnerLaunchFailuresNeverReportReady(t *testing.T) {
	missing := []string{"NOTIFY_SOCKET=" + filepath.Join(t.TempDir(), "missing")}
	for name, tc := range map[string]struct {
		fixture     *launchFixture
		environment []string
		want        int
	}{
		"sandbox":    {&launchFixture{recorder: recorder{fail: "mount", err: unix.EPERM}}, missing, ExitNamespace},
		"privileges": {&launchFixture{recorder: recorder{fail: "capset", err: unix.EPERM}}, missing, ExitNamespace},
		"command":    {&launchFixture{noExec: unix.ENOENT}, missing, ExitExec},
		"notify":     {&launchFixture{}, missing, ExitNamespace},
	} {
		if status := tc.fixture.launcher().Main(append([]string{innerLaunchOption}, fixtureArgs()...), tc.environment); status != tc.want || tc.fixture.argv != nil {
			t.Errorf("%s: status = %d, exec = %v", name, status, tc.fixture.argv)
		}
	}
	f := &launchFixture{}
	if status := f.launcher().Main([]string{"--bad"}, nil); status != ExitUsage || !strings.Contains(f.stderr.String(), "usage:") {
		t.Fatalf("status = %d, stderr = %q", status, f.stderr.String())
	}
}

func TestHostLauncherRunsCommands(t *testing.T) {
	launcher := New(&bytes.Buffer{})
	output, err := launcher.run([]string{"/bin/sh", "-c", `printf %s "$A"`}, []string{"A=b"})
	if err != nil || string(output) != "b" {
		t.Fatalf("run = %q, %v", output, err)
	}
}
