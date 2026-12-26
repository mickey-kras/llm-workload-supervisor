package sandboxlaunch

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const fixtureTable = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda rw
23 22 0:5 / /dev rw,nosuid shared:2 - devtmpfs udev rw
24 23 0:6 / /dev/shm rw - tmpfs tmpfs rw
25 22 0:7 / /proc rw - proc proc rw
26 25 0:8 / /proc/sys/fs/binfmt_misc rw - autofs systemd-1 rw
27 26 0:9 / /proc/sys/fs/binfmt_misc ro - binfmt_misc binfmt_misc rw
28 22 0:10 / /sys/with\040space rw - sysfs sysfs rw
29 22 0:11 / /devices rw - tmpfs tmpfs rw
short line
`

// recorder is a system that records each call and can fail one of them.
type recorder struct {
	calls []string
	fail  string
	err   error
}

func (r *recorder) call(format string, args ...any) error {
	entry := fmt.Sprintf(format, args...)
	r.calls = append(r.calls, entry)
	if r.fail != "" && strings.HasPrefix(entry, r.fail) {
		return r.err
	}
	return nil
}

func (r *recorder) system() system {
	return system{
		mount: func(source, target, fstype string, flags uintptr, data string) error {
			return r.call("mount %s %s %s %#x %s", source, target, fstype, flags, data)
		},
		setattr: func(_ int, path string, flags uint, attr *unix.MountAttr) error {
			return r.call("setattr %s %#x set=%d clear=%d", path, flags, attr.Attr_set, attr.Attr_clr)
		},
		mkdirAll:  func(path string, mode os.FileMode) error { return r.call("mkdir %s %o", path, mode) },
		writeFile: func(path string, data []byte, _ os.FileMode) error { return r.call("write %s %q", path, data) },
		readFile:  func(path string) ([]byte, error) { return []byte(fixtureTable), r.call("read %s", path) },
		getwd:     func() (string, error) { return "/home/u", r.call("getwd") },
		chdir:     func(path string) error { return r.call("chdir %s", path) },
		prctl: func(option int, arg2, _, _, _ uintptr) error {
			if option == unix.PR_CAPBSET_DROP && arg2 > unix.CAP_LAST_CAP {
				return unix.EINVAL
			}
			return r.call("prctl %d %d", option, arg2)
		},
		capset: func(header *unix.CapUserHeader, data *unix.CapUserData) error {
			return r.call("capset %#x %d", header.Version, data.Effective|data.Permitted|data.Inheritable)
		},
	}
}

func TestBuildMakesTheViewThenLocksTheFilesystem(t *testing.T) {
	r := &recorder{}
	if err := r.system().build(fixtureSpec()); err != nil {
		t.Fatal(err)
	}
	const view = "/run/user/1000/lws-a/model"
	want := []string{
		`write /proc/sys/user/max_user_namespaces "0\n"`,
		"read /proc/self/mountinfo",
		"mount /run/user/1000/lws-a /run/user/1000/lws-a  0x1000 ",
		"mount /home/u/.cache/lws-a /home/u/.cache/lws-a  0x1000 ",
		"mkdir " + view + " 700",
		"mount tmpfs " + view + " tmpfs 0x6 mode=0700",
		"write " + view + `/config.json ""`,
		"mount /models/qwen/config.json " + view + "/config.json  0x1000 ",
		"write " + view + `/tokenizer.json ""`,
		"mount /models/qwen/tokenizer-compat/tokenizer.json " + view + "/tokenizer.json  0x1000 ",
		"mount tmpfs /models/qwen tmpfs 0xe mode=0000",
		"setattr / 0x8000 set=1 clear=0",
		"setattr /run/user/1000/lws-a 0x800 set=0 clear=1",
		"setattr /home/u/.cache/lws-a 0x800 set=0 clear=1",
		"setattr /dev 0x800 set=0 clear=1",
		"setattr /dev/shm 0x800 set=0 clear=1",
		"setattr /proc 0x800 set=0 clear=1",
		"setattr /sys/with space 0x800 set=0 clear=1",
		"getwd",
		"chdir /home/u",
	}
	if !slices.Equal(r.calls, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(r.calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestBuildWithoutViewShowsTheDirectory(t *testing.T) {
	r, spec := &recorder{}, fixtureSpec()
	spec.View = nil
	if err := r.system().build(spec); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.calls, "mount /models/qwen /run/user/1000/lws-a/model  0x5000 ") || slices.ContainsFunc(r.calls, func(call string) bool { return strings.HasPrefix(call, "mount tmpfs") }) {
		t.Fatalf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

func TestBuildStopsAtEachFailure(t *testing.T) {
	spec := fixtureSpec()
	r := &recorder{}
	if err := r.system().build(spec); err != nil {
		t.Fatal(err)
	}
	for i, call := range r.calls {
		failed := &recorder{fail: call, err: unix.EPERM}
		if err := failed.system().build(spec); !errors.Is(err, unix.EPERM) || len(failed.calls) != i+1 {
			t.Errorf("failure of %q: %v after %d calls", call, err, len(failed.calls))
		}
	}
	spec.View = nil
	failed := &recorder{fail: "mount /models/qwen ", err: unix.EPERM}
	if err := failed.system().build(spec); !errors.Is(err, unix.EPERM) {
		t.Errorf("failure of the directory mount: %v", err)
	}
}

func TestBuildAcceptsAnUnreachableSystemMount(t *testing.T) {
	for _, code := range []error{unix.EACCES, unix.ENOENT} {
		r := &recorder{fail: "setattr /sys", err: code}
		if err := r.system().build(fixtureSpec()); err != nil {
			t.Errorf("%v: %v", code, err)
		}
		r = &recorder{fail: "setattr /run", err: code}
		if err := r.system().build(fixtureSpec()); !errors.Is(err, code) {
			t.Errorf("a writable directory that cannot be used passed: %v", err)
		}
	}
}

func TestDropPrivileges(t *testing.T) {
	r := &recorder{}
	if err := r.system().dropPrivileges(); err != nil {
		t.Fatal(err)
	}
	if first, last := r.calls[0], r.calls[len(r.calls)-1]; first != fmt.Sprintf("prctl %d 1", unix.PR_SET_NO_NEW_PRIVS) || last != "capset 0x20080522 0" || len(r.calls) != unix.CAP_LAST_CAP+4 {
		t.Fatalf("calls: %v", r.calls)
	}
	for _, fail := range []string{fmt.Sprintf("prctl %d ", unix.PR_SET_NO_NEW_PRIVS), fmt.Sprintf("prctl %d ", unix.PR_CAP_AMBIENT), fmt.Sprintf("prctl %d 0", unix.PR_CAPBSET_DROP), "capset"} {
		failed := &recorder{fail: fail, err: unix.EPERM}
		if err := failed.system().dropPrivileges(); !errors.Is(err, unix.EPERM) {
			t.Errorf("failure of %q: %v", fail, err)
		}
	}
}

func TestUnescapeMountPath(t *testing.T) {
	for in, want := range map[string]string{`/a\040b`: "/a b", `/a\134`: `/a\`, `/a\09`: `/a\09`, `/a\999`: `/a\999`} {
		if got := unescapeMountPath(in); got != want {
			t.Errorf("unescapeMountPath(%q) = %q, want %q", in, got, want)
		}
	}
}
