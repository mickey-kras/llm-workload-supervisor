//go:build unix

package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockFileExcludesAnotherHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gate.lock")
	first, err := OpenLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if info, err := os.Lstat(path); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("lock file mode: %v, %v", info, err)
	}
	second, err := OpenLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := TryLock(first, true); err != nil {
		t.Fatal(err)
	}
	// Two readers hold the shared lock, and a writer does not get it.
	if err := TryLock(second, true); err != nil {
		t.Fatalf("second shared lock: %v", err)
	}
	if err := Unlock(second); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(second, false); !WouldBlock(err) {
		t.Fatalf("exclusive lock with a reader = %v", err)
	}
	if err := Unlock(first); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(second, false); err != nil {
		t.Fatalf("exclusive lock after the release: %v", err)
	}
}

func TestOpenLockFileRefusesASymbolicLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "target"), link); err != nil {
		t.Fatal(err)
	}
	if file, err := OpenLockFile(link); err == nil {
		file.Close()
		t.Fatal("the lock file is a symbolic link")
	}
}
