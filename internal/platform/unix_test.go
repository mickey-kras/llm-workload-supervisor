//go:build unix

package platform

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"
	"testing"
)

type plainInfo struct{ os.FileInfo }

func (plainInfo) Sys() any { return nil }

func TestFileOwnerReadsTheUID(t *testing.T) {
	info, err := os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if uid, ok := FileOwner(info); !ok || uid != uint32(os.Geteuid()) {
		t.Fatalf("owner = %d, %v", uid, ok)
	}
	if _, ok := FileOwner(plainInfo{info}); ok {
		t.Fatal("file information without a system record has an owner")
	}
}

func TestWouldBlockReportsOnlyLockContention(t *testing.T) {
	for _, err := range []error{syscall.EWOULDBLOCK, syscall.EAGAIN, fmt.Errorf("lock: %w", syscall.EAGAIN)} {
		if !WouldBlock(err) {
			t.Fatalf("%v is not contention", err)
		}
	}
	for _, err := range []error{nil, syscall.ENOENT, errors.New("other")} {
		if WouldBlock(err) {
			t.Fatalf("%v is contention", err)
		}
	}
}

func TestStopSignals(t *testing.T) {
	signals := StopSignals()
	if !slices.Contains(signals, os.Signal(os.Interrupt)) || !slices.Contains(signals, os.Signal(syscall.SIGTERM)) || len(signals) != 2 {
		t.Fatalf("signals = %v", signals)
	}
}

func TestFileGroupReadsTheGID(t *testing.T) {
	info, err := os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if gid, ok := FileGroup(info); !ok || gid != uint32(os.Getegid()) {
		t.Fatalf("group = %d, %v", gid, ok)
	}
	if _, ok := FileGroup(plainInfo{info}); ok {
		t.Fatal("file information without a system record has a group")
	}
}

func TestNoFollowRefusesASymbolicLink(t *testing.T) {
	dir := t.TempDir()
	target, link := dir+"/target", dir+"/link"
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if file, err := os.OpenFile(link, os.O_RDONLY|NoFollow|NonBlock, 0); err == nil {
		file.Close()
		t.Fatal("the open followed a symbolic link")
	}
	file, err := os.OpenFile(target, os.O_RDONLY|NoFollow|NonBlock, 0)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
}
