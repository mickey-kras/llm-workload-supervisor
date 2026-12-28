package operator

import "github.com/mickey-kras/llm-workload-supervisor/internal/platform"

// DetachSession runs before admission. Failure is fail-closed: an operation must
// not begin in the UI's process group. Session/logout SIGKILL policies remain
// outside this guarantee and require interrupted-transition recovery.
func DetachSession() error {
	return platform.DetachSession()
}
