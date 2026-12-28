//go:build unix

package platform

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The helper process of these tests runs this test binary again.
func TestMain(m *testing.M) {
	switch os.Getenv("PLATFORM_HELPER") {
	case "detach":
		if err := DetachSession(); err != nil {
			os.Exit(3)
		}
		if sid, err := unix.Getsid(0); err != nil || sid != os.Getpid() {
			os.Exit(4)
		}
		os.Exit(0)
	case "wait":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func helper(ctx context.Context, mode string) *exec.Cmd {
	command := exec.CommandContext(ctx, os.Args[0])
	command.Env = append(os.Environ(), "PLATFORM_HELPER="+mode)
	return command
}

func TestDetachSessionStartsANewSession(t *testing.T) {
	// The helper has its own process group, so it is no group leader
	// problem for setsid: a child of the test is never a group leader.
	if err := helper(context.Background(), "detach").Run(); err != nil {
		t.Fatalf("detach: %v", err)
	}
}

func TestIsolateCommandStopsTheGroupOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	command := helper(ctx, "wait")
	IsolateCommand(command)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	group, err := syscall.Getpgid(command.Process.Pid)
	if err != nil || group != command.Process.Pid {
		t.Fatalf("process group = %d, %v", group, err)
	}
	cancel()
	err = command.Wait()
	status, ok := command.ProcessState.Sys().(syscall.WaitStatus)
	if err == nil || !ok || status.Signal() != syscall.SIGTERM {
		t.Fatalf("wait = %v, status %v", err, command.ProcessState)
	}
}

func TestRequestStopSendsTheTerminationSignal(t *testing.T) {
	command := helper(context.Background(), "wait")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	if err := RequestStop(command.Process); err != nil {
		t.Fatal(err)
	}
	_ = command.Wait()
	status, ok := command.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || status.Signal() != syscall.SIGTERM {
		t.Fatalf("status %v", command.ProcessState)
	}
}
