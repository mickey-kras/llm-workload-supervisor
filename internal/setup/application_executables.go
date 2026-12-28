package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
)

// Only known executable names at standard locations and a bounded number of
// explicit PATH directories are inspected. No directories are scanned and no
// executable is run. Qualification is shared with explicit executable selection.
func executableDiscoveryPaths(path string) []ProbeRequest {
	directories := []string{"/usr/local/bin", "/usr/bin", "/bin"}
	entries := strings.SplitN(path, string(os.PathListSeparator), 33)
	if len(entries) > 32 {
		entries = entries[:32]
	}
	directories = append(directories, entries...)
	seen := map[string]bool{}
	var requests []ProbeRequest
	for _, directory := range directories {
		if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory || len(directory) > 4096 || seen[directory] {
			continue
		}
		seen[directory] = true
		for _, app := range nativeApplications {
			name := executableName(app)
			requests = append(requests, ProbeRequest{App: app, Reference: filepath.Join(directory, name), ReferenceKind: "application"})
		}
	}
	return requests
}

func installedExecutables(ctx context.Context, home string, configured []ProbeRequest) []ApplicationCandidate {
	requests := executableDiscoveryPaths(os.Getenv("PATH"))
	requests = append(requests, relevantExecutablePaths(home)...)
	return inspectWithConfigured(ctx, configured, requests, os.Lstat, gpuruntime.ValidateSelectedNativeExecutable, filepath.EvalSymlinks)
}

// inspectWithConfigured keeps each configured path, because setup matches a
// managed workload to its installation by path. Two workloads can use
// different paths of one installation. A path of requests that resolves to a
// recognized configured installation adds nothing. A refused configured path
// hides no other path, so setup can offer that one as the replacement.
func inspectWithConfigured(ctx context.Context, configured, requests []ProbeRequest, stat func(string) (os.FileInfo, error), validate func(string, string) error, resolve func(string) (string, error)) []ApplicationCandidate {
	found := inspectInstalledExecutables(ctx, configured, stat, validate, func(path string) (string, error) { return path, nil })
	known := map[string]bool{}
	for _, candidate := range found {
		known[candidate.Reference] = true
		if !candidate.Recognized {
			continue
		}
		if target, err := resolve(candidate.Reference); err == nil {
			known[target] = true
		}
	}
	for _, candidate := range inspectInstalledExecutables(ctx, requests, stat, validate, resolve) {
		target, err := resolve(candidate.Reference)
		if known[candidate.Reference] || (err == nil && known[target]) {
			continue
		}
		found = append(found, candidate)
	}
	return found
}

func inspectInstalledExecutables(ctx context.Context, requests []ProbeRequest, stat func(string) (os.FileInfo, error), validate func(string, string) error, resolve func(string) (string, error)) []ApplicationCandidate {
	seen := map[string]bool{}
	type installationSelection struct{ app, reference string }
	inspected := map[installationSelection]bool{}
	var found []ApplicationCandidate
	for _, request := range requests {
		if ctx.Err() != nil {
			break
		}
		selection := installationSelection{app: request.App, reference: request.Reference}
		if inspected[selection] {
			continue
		}
		inspected[selection] = true
		_, statErr := stat(request.Reference)
		if os.IsNotExist(statErr) {
			continue
		}
		result := probeSelectedExecutable(request, candidate(request), validate)
		result.Installed = statErr == nil
		if result.Recognized {
			// Trusted aliases, including /bin -> /usr/bin, are one installation.
			key, err := resolve(request.Reference)
			if err != nil {
				continue
			}
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		found = append(found, result)
	}
	return found
}

// Relevant roots have fixed names. An arbitrary installation uses explicit selection.
func relevantExecutablePaths(home string) []ProbeRequest {
	paths := []ProbeRequest{}
	if filepath.IsAbs(home) && filepath.Clean(home) == home {
		for _, app := range nativeApplications {
			name := executableName(app)
			paths = append(paths, ProbeRequest{App: app, Reference: filepath.Join(home, ".local/bin", name), ReferenceKind: "application"})
		}
		paths = append(paths, savedExecutablePaths(home)...)
		paths = append(paths, localAIExecutablePaths(home)...)
	}
	for _, app := range nativeApplications {
		name := executableName(app)
		for _, dir := range []string{filepath.Join("/opt", app), filepath.Join("/opt", app, "bin")} {
			paths = append(paths, ProbeRequest{App: app, Reference: filepath.Join(dir, name), ReferenceKind: "application"})
		}
	}
	return paths
}

// configuredExecutablePaths returns the executable of each managed launch in
// the accepted catalog. Its installation can be in any folder, so the fixed
// locations do not always include it.
func configuredExecutablePaths(catalog control.Catalog) []ProbeRequest {
	var paths []ProbeRequest
	for _, profile := range catalog.Profiles {
		if n := profile.NativeModel; n != nil && n.Owned != nil {
			paths = append(paths, ProbeRequest{App: n.Runtime, Reference: n.Owned.Executable, ReferenceKind: "application"})
		}
	}
	return paths
}

func localAIExecutablePaths(home string) []ProbeRequest {
	paths := []ProbeRequest{}
	for _, directory := range []string{"vllm", "vllm-supervisor"} {
		for _, bin := range []string{"bin", ".venv/bin"} {
			paths = append(paths, ProbeRequest{App: "vllm", Reference: filepath.Join(home, "AI", directory, bin, "vllm"), ReferenceKind: "application"})
		}
	}
	return paths
}

func savedExecutablePaths(home string) []ProbeRequest {
	saved, err := ReadDrafts(home)
	if err != nil {
		return nil
	}
	var paths []ProbeRequest
	for _, draft := range saved.Drafts {
		path := ""
		if draft.ReferenceKind == "application" && draft.App != "comfyui" {
			path = draft.Reference
		}
		if draft.Binding != nil && draft.Binding.Owned != nil {
			path = draft.Binding.Owned.Executable
		}
		if path != "" {
			paths = append(paths, ProbeRequest{App: draft.App, Reference: path, ReferenceKind: "application"})
		}
	}
	return paths
}
