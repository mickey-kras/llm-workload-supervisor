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
