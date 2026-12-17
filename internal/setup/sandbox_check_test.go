package setup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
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

func profileStat(installed bool) func(string) (os.FileInfo, error) {
	return func(path string) (os.FileInfo, error) {
		if path != SandboxProfilePath {
			return nil, errors.New("unexpected path " + path)
		}
		if installed {
			return nil, nil
		}
		return nil, fs.ErrNotExist
	}
}

func TestCheckSandboxReportsEachState(t *testing.T) {
	namespace := exitWith(t, "226")
	other := exitWith(t, "1")
	for _, tc := range []struct {
		name      string
		installed bool
		output    string
		err       error
		want      string
		detail    string
	}{
		{name: "ready", want: SandboxReady},
		{name: "refused without profile", err: namespace, want: SandboxNeedsPermission},
		{name: "refused with profile", installed: true, err: namespace, want: SandboxNeedsRestart},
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
			got := CheckSandbox(context.Background(), run, profileStat(tc.installed))
			if got.Status != tc.want || got.ProfileInstalled != tc.installed || got.Detail != tc.detail {
				t.Fatalf("CheckSandbox = %+v; want status %s, installed %v, detail %q", got, tc.want, tc.installed, tc.detail)
			}
			if gotName != "/usr/bin/systemd-run" || !slices.Contains(gotArgs, "PrivateUsers=yes") || gotArgs[len(gotArgs)-1] != "/usr/bin/true" {
				t.Fatalf("probe = %s %v", gotName, gotArgs)
			}
		})
	}
}

func TestCheckSandboxBoundsTheDetail(t *testing.T) {
	long := strings.Repeat("x", sandboxDetailLimit+10)
	run := func(context.Context, string, ...string) ([]byte, error) { return []byte(long), errors.New("failed") }
	if got := CheckSandbox(context.Background(), run, profileStat(false)); len(got.Detail) != sandboxDetailLimit {
		t.Fatalf("detail length = %d", len(got.Detail))
	}
}
