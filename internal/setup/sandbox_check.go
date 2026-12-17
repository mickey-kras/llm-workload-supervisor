package setup

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
)

// Sandbox check states.
const (
	// SandboxReady: the systemd user manager can create the sandbox.
	SandboxReady = "ready"
	// SandboxNeedsPermission: the host refuses the user namespace and the
	// AppArmor profile is not installed.
	SandboxNeedsPermission = "needs-permission"
	// SandboxNeedsRestart: the profile is installed, but the running user
	// manager started before it was loaded.
	SandboxNeedsRestart = "needs-restart"
	// SandboxUnknown: the check could not run or failed for another reason.
	SandboxUnknown = "unknown"
)

const (
	sandboxProbeExecutable = "/usr/bin/systemd-run"
	// SandboxProfilePath is where the allow-sandbox helper installs the
	// packaged AppArmor profile.
	SandboxProfilePath  = "/etc/apparmor.d/llm-workload-supervisor-systemd-user"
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
	Status           string `json:"status"`
	ProfileInstalled bool   `json:"profileInstalled"`
	Detail           string `json:"detail,omitempty"`
}

// CheckSandbox runs a throwaway unit with the sandbox properties. It changes
// nothing on the host.
func CheckSandbox(ctx context.Context, run gpuruntime.CommandFunc, stat func(string) (os.FileInfo, error)) SandboxCheck {
	_, statErr := stat(SandboxProfilePath)
	result := SandboxCheck{ProfileInstalled: statErr == nil}
	ctx, cancel := context.WithTimeout(ctx, sandboxProbeTimeout)
	defer cancel()
	output, err := run(ctx, sandboxProbeExecutable, sandboxProbeArgs...)
	switch {
	case err == nil:
		result.Status = SandboxReady
	case namespaceRefused(output, err):
		result.Status = SandboxNeedsPermission
		if result.ProfileInstalled {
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

// SandboxCheckNow runs CheckSandbox with the system command runner.
func SandboxCheckNow(ctx context.Context) SandboxCheck {
	return CheckSandbox(ctx, boundedCommand, os.Stat)
}
