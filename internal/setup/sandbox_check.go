package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
	"github.com/mickey-kras/llm-workload-supervisor/internal/sandboxlaunch"
)

// Sandbox check states.
const (
	// SandboxReady: the launcher can create the sandbox.
	SandboxReady = "ready"
	// SandboxNeedsPermission: the host refuses the namespaces of the
	// launcher. The AppArmor profile can be on disk without being loaded,
	// for example when apparmor_parser failed, so the helper runs again.
	SandboxNeedsPermission = "needs-permission"
	// SandboxNeedsUpdate: the profile of an earlier release is loaded. It
	// applies to each program of the login session and stops strict snaps
	// from using the session bus. The helper replaces it.
	SandboxNeedsUpdate = "needs-update"
	// SandboxUnknown: the check could not run or failed for another reason.
	SandboxUnknown = "unknown"
)

const (
	sandboxProbeExecutable = "/usr/bin/systemd-run"
	// SandboxProfileName is the name of the packaged AppArmor profile.
	SandboxProfileName = "llm-workload-supervisor-sandbox-launch"
	// earlierSandboxProfileName attached to the systemd user manager.
	earlierSandboxProfileName = "llm-workload-supervisor-systemd-user"
	// loadedProfilesDir lists one directory per profile that the kernel has
	// loaded. Any user can read it.
	loadedProfilesDir   = "/sys/kernel/security/apparmor/policy/profiles"
	sandboxProbeTimeout = 30 * time.Second
	sandboxDetailLimit  = 2048
)

// sandboxProbeArgs check the launcher in a throwaway unit, as a workload runs
// it. The check makes the namespaces and one temporary mount in them.
var sandboxProbeArgs = []string{
	"--user", "--wait", "--collect", "--quiet", "--", sandboxlaunch.Path, "--check",
}

// SandboxCheck is the result of the sandbox check.
type SandboxCheck struct {
	Status        string `json:"status"`
	ProfileLoaded bool   `json:"profileLoaded"`
	Detail        string `json:"detail,omitempty"`
}

// CheckSandbox runs a throwaway unit with the sandbox launcher. It changes
// nothing on the host.
func CheckSandbox(ctx context.Context, run gpuruntime.CommandFunc, profileLoaded func(name string) bool) SandboxCheck {
	result := SandboxCheck{ProfileLoaded: profileLoaded(SandboxProfileName)}
	ctx, cancel := context.WithTimeout(ctx, sandboxProbeTimeout)
	defer cancel()
	output, err := run(ctx, sandboxProbeExecutable, sandboxProbeArgs...)
	switch {
	case profileLoaded(earlierSandboxProfileName):
		result.Status = SandboxNeedsUpdate
	case err == nil:
		result.Status = SandboxReady
	case namespaceRefused(output, err):
		result.Status = SandboxNeedsPermission
	default:
		result.Status = SandboxUnknown
		result.Detail = sandboxDetail(output, err)
	}
	return result
}

// namespaceRefused reports the exit status 226/NAMESPACE, which
// systemd-run --wait returns as its own exit code.
func namespaceRefused(output []byte, err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 226 {
		return true
	}
	return strings.Contains(string(output), "status=226/NAMESPACE")
}

func sandboxDetail(output []byte, err error) string {
	detail := strings.TrimSpace(string(output))
	if detail == "" {
		detail = err.Error()
	}
	if len(detail) > sandboxDetailLimit {
		detail = detail[:sandboxDetailLimit]
	}
	return detail
}

// ProfileLoadedIn reports whether dir, a kernel list of loaded AppArmor
// profiles, holds the profile. Each entry is named "<name>.<n>" and holds a
// file with the exact name.
func ProfileLoadedIn(dir, profile string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), profile+".") {
			continue
		}
		name, err := os.ReadFile(filepath.Join(dir, entry.Name(), "name"))
		if err == nil && strings.TrimSpace(string(name)) == profile {
			return true
		}
	}
	return false
}

// SandboxCheckNow runs CheckSandbox with the system command runner.
func SandboxCheckNow(ctx context.Context) SandboxCheck {
	return CheckSandbox(ctx, boundedCommand, func(name string) bool { return ProfileLoadedIn(loadedProfilesDir, name) })
}
