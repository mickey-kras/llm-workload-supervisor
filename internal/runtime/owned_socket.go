package runtime

import (
	"fmt"
	"path/filepath"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/httptransport"
)

// ownedSocketName is the file name of the Unix socket of an owned vLLM
// launch, in the runtime directory of its unit.
const ownedSocketName = "vllm.sock"

// OwnedSocketPath returns the path of the Unix socket of an owned launch.
// The socket is in the runtime directory of the unit: systemd makes that
// directory for this user only and removes it when the unit stops. The unit
// and each supervisor command find the same path from the launch file.
func OwnedSocketPath(n control.NativeModel) (string, error) {
	if n.Owned == nil || n.LaunchFile == "" {
		return "", fmt.Errorf("%w: only a supervisor-owned launch has a socket", ErrLaunchUnsupported)
	}
	_, writable, _, err := sandboxWritablePaths(n)
	if err != nil {
		return "", err
	}
	path := filepath.Join(writable, ownedSocketName)
	if len(path) > httptransport.MaxSocketPath {
		return "", fmt.Errorf("%w: the systemd user runtime directory is too long for a socket path", ErrLaunchUnsupported)
	}
	return path, nil
}
