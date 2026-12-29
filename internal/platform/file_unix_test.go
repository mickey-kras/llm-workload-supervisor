//go:build unix

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenNoFollowRefusesALinkAndTheWrongType(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	opened, err := OpenNoFollow(file, false)
	if err != nil {
		t.Fatal(err)
	}
	opened.Close()
	directory, err := OpenNoFollow(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	directory.Close()
	if _, err := OpenNoFollow(filepath.Join(dir, "link"), false); err == nil {
		t.Fatal("the open followed a symbolic link")
	}
	if _, err := OpenNoFollow(file, true); err == nil {
		t.Fatal("a file opened as a directory")
	}
	if _, err := OpenNoFollow(filepath.Join(dir, "missing"), true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing path = %v", err)
	}
}

func TestIdentityOfChangesWithAReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	first, ok := IdentityOf(info)
	if !ok || first.Inode == 0 || first.ChangedNs == 0 {
		t.Fatalf("identity = %+v, %v", first, ok)
	}
	if again, _ := IdentityOf(info); again != first {
		t.Fatal("the identity of one file differs")
	}
	// A copy with the same content and modification time is another file.
	replacement := filepath.Join(dir, "next")
	if err := os.WriteFile(replacement, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, time.Now(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	next, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if second, _ := IdentityOf(next); second.Inode == first.Inode {
		t.Fatal("the replacement has the inode of the first file")
	}
	if _, ok := IdentityOf(plainInfo{info}); ok {
		t.Fatal("file information without host data gave an identity")
	}
}
