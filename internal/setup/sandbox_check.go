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
)

// Sandbox check states.
const (
	// SandboxReady: the systemd user manager can create the sandbox.
	SandboxReady = "ready"
	// SandboxNeedsPermission: the host refuses the user namespace and the
	// AppArmor profile is not loaded. The file can be on disk without being
	// loaded, for example when apparmor_parser failed, so the helper runs
	// again in that case.
	SandboxNeedsPermission = "needs-permission"
	// SandboxNeedsRestart: the kernel has loaded the profile, but the running
	// user manager started before it was loaded.
	SandboxNeedsRestart = "needs-restart"
	// SandboxUnknown: the check could not run or failed for another reason.
	SandboxUnknown = "unknown"
)

const (
	sandboxProbeExecutable = "/usr/bin/systemd-run"
	// SandboxProfileName is the name of the packaged AppArmor profile.
	SandboxProfileName = "llm-workload-supervisor-systemd-user"
	// loadedProfilesDir lists one directory per profile that the kernel has
	// loaded. Any user can read it.
	loadedProfilesDir   = "/sys/kernel/security/apparmor/policy/profiles"
	sandboxProbeTimeout = 30 * time.Second
	sandboxDetailLimit  = 2048
)

// sandboxProbeArgs start a throwaway unit with the mount and user namespace
// properties of the model view sandbox. The unit runs /usr/bin/true only.
var sandboxProbeArgs = []string{
	"--user", "--wait", "--collect", "--quiet",
	"-p", "PrivateUsers=yes", "-p", "ProtectSystem=strict", "-p", "ProtectHome=read-only",
	"-p", "MountFlags=private", "-p", "TemporaryFileSystem=/mnt:ro",
	"--", "/usr/bin/true",
}

// SandboxCheck is the result of the sandbox check.
type SandboxCheck struct {
	Status        string `json:"status"`
	ProfileLoaded bool   `json:"profileLoaded"`
	Detail        string `json:"detail,omitempty"`
}

// CheckSandbox runs a throwaway unit with the sandbox properties. It changes
// nothing on the host.
func CheckSandbox(ctx context.Context, run gpuruntime.CommandFunc, profileLoaded func() bool) SandboxCheck {
	result := SandboxCheck{ProfileLoaded: profileLoaded()}
	ctx, cancel := context.WithTimeout(ctx, sandboxProbeTimeout)
	defer cancel()
	output, err := run(ctx, sandboxProbeExecutable, sandboxProbeArgs...)
	switch {
	case err == nil:
		result.Status = SandboxReady
	case namespaceRefused(output, err):
		result.Status = SandboxNeedsPermission
		if result.ProfileLoaded {
			result.Status = SandboxNeedsRestart
		}
	default:
		result.Status = SandboxUnknown
		result.Detail = sandboxDetail(output, err)
	}
	return result
}

// namespaceRefused reports the systemd exit status 226/NAMESPACE, which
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
// profiles, holds the packaged profile. Each entry is named "<name>.<n>"
// and holds a file with the exact name.
func ProfileLoadedIn(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), SandboxProfileName+".") {
			continue
		}
		name, err := os.ReadFile(filepath.Join(dir, entry.Name(), "name"))
		if err == nil && strings.TrimSpace(string(name)) == SandboxProfileName {
			return true
		}
	}
	return false
}

// SandboxCheckNow runs CheckSandbox with the system command runner.
func SandboxCheckNow(ctx context.Context) SandboxCheck {
	return CheckSandbox(ctx, boundedCommand, func() bool { return ProfileLoadedIn(loadedProfilesDir) })
}
