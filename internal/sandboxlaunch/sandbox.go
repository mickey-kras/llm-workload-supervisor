package sandboxlaunch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	userNamespaceLimit = "/proc/sys/user/max_user_namespaces"
	mountTable         = "/proc/self/mountinfo"
)

// system holds the kernel calls of the sandbox, so tests can record them.
type system struct {
	mount     func(source, target, fstype string, flags uintptr, data string) error
	setattr   func(dirfd int, path string, flags uint, attr *unix.MountAttr) error
	mkdirAll  func(path string, mode os.FileMode) error
	writeFile func(path string, data []byte, mode os.FileMode) error
	readFile  func(path string) ([]byte, error)
	getwd     func() (string, error)
	chdir     func(path string) error
	prctl     func(option int, arg2, arg3, arg4, arg5 uintptr) error
	capset    func(header *unix.CapUserHeader, data *unix.CapUserData) error
}

func hostSystem() system {
	return system{
		mount: unix.Mount, setattr: unix.MountSetattr, mkdirAll: os.MkdirAll, writeFile: os.WriteFile,
		readFile: os.ReadFile, getwd: os.Getwd, chdir: os.Chdir, prctl: unix.Prctl, capset: unix.Capset,
	}
}

// build makes the sandbox in the current user and mount namespace. The
// caller owns both, and mount propagation is private.
//
// Every filesystem becomes read-only except the writable directories and the
// mounts below /dev, /proc and /sys that were writable before.
func (y system) build(s Spec) error {
	// The command cannot make a namespace of its own to get privileges.
	if err := y.writeFile(userNamespaceLimit, []byte("0\n"), 0o644); err != nil {
		return fmt.Errorf("limit user namespaces: %w", err)
	}
	table, err := y.readFile(mountTable)
	if err != nil {
		return fmt.Errorf("read the mount table: %w", err)
	}
	for _, dir := range s.Writable {
		if err := y.mount(dir, dir, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("mount writable directory %s: %w", dir, err)
		}
	}
	if err := y.showModel(s); err != nil {
		return err
	}
	readOnly := &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY}
	if err := y.setattr(unix.AT_FDCWD, "/", unix.AT_RECURSIVE, readOnly); err != nil {
		return fmt.Errorf("make the filesystem read-only: %w", err)
	}
	for _, dir := range s.Writable {
		if err := y.makeWritable(dir); err != nil {
			return fmt.Errorf("make %s writable: %w", dir, err)
		}
	}
	for _, path := range writableSystemMounts(string(table)) {
		// The service user cannot reach a mount that answers these errors.
		if err := y.makeWritable(path); err != nil && !errors.Is(err, unix.EACCES) && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("make %s writable: %w", path, err)
		}
	}
	return y.reenterDirectory()
}

// reenterDirectory resolves the working directory again, so it cannot stay
// below a mount that hides the model directory.
func (y system) reenterDirectory() error {
	dir, err := y.getwd()
	if err != nil {
		return fmt.Errorf("read the working directory: %w", err)
	}
	if err := y.chdir(dir); err != nil {
		return fmt.Errorf("enter the working directory: %w", err)
	}
	return nil
}

func (y system) makeWritable(path string) error {
	return y.setattr(unix.AT_FDCWD, path, unix.AT_NO_AUTOMOUNT, &unix.MountAttr{Attr_clr: unix.MOUNT_ATTR_RDONLY})
}

// showModel puts the model files at ViewName. build then makes them
// read-only with the other mounts.
func (y system) showModel(s Spec) error {
	view := filepath.Join(s.Writable[0], ViewName)
	if err := y.mkdirAll(view, 0o700); err != nil {
		return fmt.Errorf("make the model view: %w", err)
	}
	if len(s.View) == 0 {
		if err := y.mount(s.Model, view, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("mount the model directory: %w", err)
		}
		return nil
	}
	if err := y.mount("tmpfs", view, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0700"); err != nil {
		return fmt.Errorf("mount the model view: %w", err)
	}
	for _, file := range s.View {
		target := filepath.Join(view, file.Name)
		if err := y.writeFile(target, nil, 0o600); err != nil {
			return fmt.Errorf("make model view file %s: %w", file.Name, err)
		}
		if err := y.mount(filepath.Join(s.Model, file.Source), target, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("mount model view file %s: %w", file.Name, err)
		}
	}
	if err := y.mount("tmpfs", s.Model, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=0000"); err != nil {
		return fmt.Errorf("hide the model directory: %w", err)
	}
	return nil
}

// dropPrivileges removes the capabilities of the namespace from this thread.
// The caller locks the thread and executes the command on it.
func (y system) dropPrivileges() error {
	if err := y.prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no new privileges: %w", err)
	}
	if err := y.prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil {
		return fmt.Errorf("clear ambient capabilities: %w", err)
	}
	for capability := uintptr(0); ; capability++ {
		err := y.prctl(unix.PR_CAPBSET_DROP, capability, 0, 0, 0)
		if errors.Is(err, unix.EINVAL) && capability > 0 {
			break // After the last capability of this kernel.
		}
		if err != nil {
			return fmt.Errorf("drop capability %d: %w", capability, err)
		}
	}
	var none [2]unix.CapUserData
	if err := y.capset(&unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}, &none[0]); err != nil {
		return fmt.Errorf("clear capabilities: %w", err)
	}
	return nil
}

// writableSystemMounts lists the writable mounts at or below /dev, /proc and
// /sys. The last mount at a path is the one that the path reaches.
func writableSystemMounts(table string) []string {
	var paths []string
	writable := map[string]bool{}
	for line := range strings.Lines(table) {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		path := unescapeMountPath(fields[4])
		if !contains("/dev", path) && !contains("/proc", path) && !contains("/sys", path) {
			continue
		}
		if _, seen := writable[path]; !seen {
			paths = append(paths, path)
		}
		writable[path] = strings.HasPrefix(fields[5]+",", "rw,")
	}
	var found []string
	for _, path := range paths {
		if writable[path] {
			found = append(found, path)
		}
	}
	return found
}

// unescapeMountPath decodes the octal escapes of the mount table.
func unescapeMountPath(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] == '\\' && i+3 < len(path) {
			if code, err := strconv.ParseUint(path[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(code))
				i += 3
				continue
			}
		}
		b.WriteByte(path[i])
	}
	return b.String()
}
