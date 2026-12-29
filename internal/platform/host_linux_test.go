//go:build linux

package platform

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestProcessHandleStopsOneProcess(t *testing.T) {
	command := exec.Command("sleep", "60")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	handle, err := OpenProcess(command.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	if ended, err := handle.WaitExit(20 * time.Millisecond); ended || err != nil {
		t.Fatalf("running process: ended %t, %v", ended, err)
	}
	if err := handle.Terminate(); err != nil {
		t.Fatal(err)
	}
	if ended, err := handle.WaitExit(5 * time.Second); !ended || err != nil {
		t.Fatalf("stopped process: ended %t, %v", ended, err)
	}
	_ = command.Wait()
	if err := handle.Terminate(); !NoProcess(err) {
		t.Fatalf("signal after the end = %v", err)
	}
	if _, err := OpenProcess(command.Process.Pid); !NoProcess(err) {
		t.Fatalf("open after the end = %v", err)
	}
	if peak := PeakMemory(command.ProcessState); peak == 0 {
		t.Fatal("no peak memory of an ended process")
	}
	if PeakMemory(nil) != 0 {
		t.Fatal("peak memory without a state")
	}
}

func TestHostCapacityAndAccess(t *testing.T) {
	dir := t.TempDir()
	memory, disk, err := FreeMemoryAndDisk(dir)
	if err != nil || memory == 0 || disk == 0 {
		t.Fatalf("capacity = %d, %d, %v", memory, disk, err)
	}
	if _, _, err := FreeMemoryAndDisk(filepath.Join(dir, "absent")); err == nil {
		t.Fatal("capacity of an absent path")
	}
	if !CanCreateIn(dir) || CanCreateIn(filepath.Join(dir, "absent")) {
		t.Fatal("wrong access result")
	}
}

func TestPeerUID(t *testing.T) {
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialUnix("unix", nil, listener.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	if uid, err := PeerUID(client); err != nil || uid != os.Getuid() {
		t.Fatalf("peer = %d, %v", uid, err)
	}
	client.Close()
	if _, err := PeerUID(client); err == nil {
		t.Fatal("peer of a closed connection")
	}
}
