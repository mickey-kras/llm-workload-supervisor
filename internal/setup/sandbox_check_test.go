package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// exitWith returns a real *exec.ExitError with the given status.
func exitWith(t *testing.T, status string) error {
	t.Helper()
	err := exec.Command("/bin/sh", "-c", "exit "+status).Run()
	if err == nil {
		t.Fatal("shell exited 0")
	}
	return err
}

func profileLoaded(names ...string) func(string) bool {
	return func(name string) bool { return slices.Contains(names, name) }
}

func TestCheckSandboxReportsEachState(t *testing.T) {
	namespace := exitWith(t, "226")
	other := exitWith(t, "1")
	for _, tc := range []struct {
		name   string
		loaded []string
		output string
		err    error
		want   string
		detail string
	}{
		{name: "ready", want: SandboxReady},
		{name: "refused without profile", err: namespace, want: SandboxNeedsPermission},
		{name: "refused with loaded profile", loaded: []string{SandboxProfileName}, err: namespace, want: SandboxNeedsPermission},
		{name: "earlier profile that still allows the sandbox", loaded: []string{earlierSandboxProfileName}, want: SandboxNeedsUpdate},
		{name: "earlier and new profile", loaded: []string{SandboxProfileName, earlierSandboxProfileName}, want: SandboxNeedsUpdate},
		{name: "refused by output", output: "Main processes terminated with: code=exited, status=226/NAMESPACE", err: other, want: SandboxNeedsPermission},
		{name: "other failure", output: "Failed to connect to bus", err: other, want: SandboxUnknown, detail: "Failed to connect to bus"},
		{name: "no output", err: errors.New("missing systemd-run"), want: SandboxUnknown, detail: "missing systemd-run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotName string
			var gotArgs []string
			run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("the probe has no deadline")
				}
				gotName, gotArgs = name, args
				return []byte(tc.output), tc.err
			}
			got := CheckSandbox(context.Background(), run, profileLoaded(tc.loaded...))
			if got.Status != tc.want || got.ProfileLoaded != slices.Contains(tc.loaded, SandboxProfileName) || got.Detail != tc.detail {
				t.Fatalf("CheckSandbox = %+v; want status %s, loaded %v, detail %q", got, tc.want, tc.loaded, tc.detail)
			}
			if gotName != "/usr/bin/systemd-run" || !slices.Equal(gotArgs[len(gotArgs)-2:], []string{"/usr/bin/llm-sandbox-launch", "--check"}) {
				t.Fatalf("probe = %s %v", gotName, gotArgs)
			}
		})
	}
}

func TestCheckSandboxBoundsTheDetail(t *testing.T) {
	long := strings.Repeat("x", sandboxDetailLimit+10)
	run := func(context.Context, string, ...string) ([]byte, error) { return []byte(long), errors.New("failed") }
	if got := CheckSandbox(context.Background(), run, profileLoaded()); len(got.Detail) != sandboxDetailLimit {
		t.Fatalf("detail length = %d", len(got.Detail))
	}
}

// An installed profile that apparmor_parser did not load is not in the
// kernel list, so the check asks for permission again, not for a restart.
func TestProfileLoadedInReadsTheKernelList(t *testing.T) {
	dir := t.TempDir()
	if ProfileLoadedIn(filepath.Join(dir, "missing"), SandboxProfileName) {
		t.Fatal("a missing list reports a loaded profile")
	}
	write := func(entry, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, entry), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, entry, "name"), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("firefox.3", "firefox")
	write(SandboxProfileName+"-other.4", SandboxProfileName+"-other")
	if ProfileLoadedIn(dir, SandboxProfileName) {
		t.Fatal("other profiles report the packaged profile as loaded")
	}
	write(SandboxProfileName+".254", SandboxProfileName)
	if !ProfileLoadedIn(dir, SandboxProfileName) {
		t.Fatal("the loaded profile is not found")
	}
}
