//go:build unix

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func accept(os.FileInfo, bool) error { return nil }

func TestOpenPathChecksEachComponent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a", "file")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var names []string
	var final int
	file, err := OpenPath(path, false, func(info os.FileInfo, last bool) error {
		names = append(names, info.Name())
		if last {
			final++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	if final != 1 || names[len(names)-1] != "file" || names[len(names)-2] != "a" {
		t.Fatalf("components = %q, final %d", names, final)
	}
	// A refusal of a component stops the walk.
	refusal := errors.New("refused")
	if _, err := OpenPath(path, false, func(info os.FileInfo, _ bool) error {
		if info.Name() == "a" {
			return refusal
		}
		return nil
	}); !errors.Is(err, refusal) {
		t.Fatalf("refused component = %v", err)
	}
	// With lastDirectory, a file as the final component fails.
	if _, err := OpenPath(path, true, accept); err == nil {
		t.Fatal("a file opened as a directory")
	}
	directory, err := OpenPath(filepath.Dir(path), true, accept)
	if err != nil {
		t.Fatal(err)
	}
	directory.Close()
}

func TestOpenPathDoesNotFollowASymbolicLink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real", "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("file", filepath.Join(dir, "real", "alias")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "link", "file"), filepath.Join(dir, "real", "alias")} {
		if file, err := OpenPath(path, false, accept); err == nil {
			file.Close()
			t.Fatalf("%s: the open followed a symbolic link", path)
		}
	}
}

func TestOpenPathNeedsAnAbsoluteCleanPath(t *testing.T) {
	for _, path := range []string{"relative", "/a/../b", "/a/", ""} {
		if _, err := OpenPath(path, false, accept); err == nil {
			t.Fatalf("%q is accepted", path)
		}
	}
	if _, err := OpenPath("/", false, accept); err == nil {
		t.Fatal("the root directory is accepted as a file")
	}
	root, err := OpenPath("/", true, accept)
	if err != nil {
		t.Fatal(err)
	}
	root.Close()
	if _, err := OpenPath("/nonexistent-platform-test/x", false, accept); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing component = %v", err)
	}
}

func TestOpenAtOpensBelowADirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	parent, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	file, err := OpenAt(parent, "file", false)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	if _, err := OpenAt(parent, "file", true); err == nil {
		t.Fatal("a file opened as a directory")
	}
	if _, err := OpenAt(parent, "missing", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing name = %v", err)
	}
}
