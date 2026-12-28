package runtime

import (
	"errors"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

func TestOwnedSocketPathIsInTheRuntimeDirectoryOfTheUnit(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	n := control.NativeModel{LaunchFile: "/home/u/.config/systemd/user/lws-owned-chat.service", Owned: &control.OwnedLaunch{}}
	path, err := OwnedSocketPath(n)
	want := "/run/user/1000/" + sandboxDirectory("lws-owned-chat.service") + "/vllm.sock"
	if err != nil || path != want {
		t.Fatalf("path = %q, %v, want %q", path, err, want)
	}
	// The path does not depend on the options of the launch, and each unit
	// has its own.
	n.Owned.KeepCache = true
	if again, err := OwnedSocketPath(n); err != nil || again != path {
		t.Fatalf("path with a kept cache = %q, %v", again, err)
	}
	n.LaunchFile = "/home/u/.config/systemd/user/lws-owned-code.service"
	if other, err := OwnedSocketPath(n); err != nil || other == path {
		t.Fatalf("path of a second unit = %q, %v", other, err)
	}
	// The longest unit name leaves room in a socket path.
	n.LaunchFile = "/home/u/.config/systemd/user/lws-owned-" + strings.Repeat("a", 200) + ".service"
	if long, err := OwnedSocketPath(n); err != nil || len(long) != len(path) {
		t.Fatalf("path of a long unit name = %q, %v", long, err)
	}
	for name, refused := range map[string]control.NativeModel{
		"adopted launch": {LaunchFile: "/etc/systemd/user/vllm.service"},
		"no launch file": {Owned: &control.OwnedLaunch{}},
	} {
		if _, err := OwnedSocketPath(refused); !errors.Is(err, ErrLaunchUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/"+strings.Repeat("d", 100))
	n.LaunchFile = "/home/u/.config/systemd/user/lws-owned-chat.service"
	if _, err := OwnedSocketPath(n); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("long runtime directory: %v", err)
	}
	t.Setenv("XDG_RUNTIME_DIR", "relative")
	if _, err := OwnedSocketPath(n); !errors.Is(err, ErrLaunchUnsupported) {
		t.Fatalf("invalid runtime directory: %v", err)
	}
}
