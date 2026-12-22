package setup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// maxLibraryFolders bounds how many model library folders one listing reads.
const maxLibraryFolders = 16

// libraryRoots are the folders that hold the local models the user already
// chose: the parent folder of each configured supervisor-owned model.
// Setup learns them from these choices and scans no other place.
func libraryRoots(profiles []control.WorkloadProfile) []string {
	roots := []string{}
	seen := map[string]bool{}
	for _, profile := range profiles {
		if profile.NativeModel == nil || profile.NativeModel.Owned == nil {
			continue
		}
		root := libraryRoot(profile.NativeModel.Owned.ModelPath)
		if root != "" && !seen[root] && len(roots) < maxLibraryFolders {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	return roots
}

// libraryRoot is the parent folder of an absolute clean model path, or ""
// when the path has no usable parent.
func libraryRoot(model string) string {
	if !filepath.IsAbs(model) || filepath.Clean(model) != model || strings.ContainsRune(model, 0) {
		return ""
	}
	root := filepath.Dir(model)
	if root == model || root == "/" {
		return ""
	}
	return root
}

// libraryModels lists the model folders directly inside each root: real
// folders that hold a regular config.json. It reads folder entries and file
// types only. It never follows a link, opens a model file or loads a model;
// the model check still runs before a launch. A root that cannot be read
// lists nothing.
func libraryModels(ctx context.Context, roots []string) ([]ModelCandidate, error) {
	paths := []string{}
	for _, root := range roots {
		found, err := libraryFolder(ctx, root)
		if err != nil {
			return nil, err
		}
		paths = append(paths, found...)
		if err := inventoryBound(ctx, len(paths)); err != nil {
			return nil, err
		}
	}
	return libraryCandidates(paths), nil
}

func libraryFolder(ctx context.Context, root string) ([]string, error) {
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return nil, nil
	}
	folder, err := os.Open(root)
	if err != nil {
		return nil, nil
	}
	defer folder.Close()
	entries, err := folder.ReadDir(maxDiscoveryModels + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err := inventoryBound(ctx, len(entries)); err != nil {
		return nil, err
	}
	found := []string{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if info, err := os.Lstat(filepath.Join(path, "config.json")); err == nil && info.Mode().IsRegular() && validModelID(path) {
			found = append(found, path)
		}
	}
	sort.Strings(found)
	return found, nil
}

// libraryCandidates names each folder by its own name. Folders with the same
// name in two places also name their parent folder.
func libraryCandidates(paths []string) []ModelCandidate {
	names := map[string]int{}
	for _, path := range paths {
		names[filepath.Base(path)]++
	}
	models := []ModelCandidate{}
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			continue
		}
		seen[path] = true
		label := filepath.Base(path)
		if names[label] > 1 {
			label += " in " + filepath.Base(filepath.Dir(path))
		}
		models = append(models, ModelCandidate{ID: path, Label: label, Source: "library", Loaded: "unknown", Locality: "local"})
	}
	return models
}

// offerLibraryModels is best-effort: a model can still be chosen by its
// folder when the listing fails.
func offerLibraryModels(ctx context.Context, result *Discovery) {
	if err := addLibraryModels(ctx, result); err != nil {
		result.Errors = append(result.Errors, "Model folders could not be listed. Choose a model folder.")
	}
}

// addLibraryModels offers the library models to each new supervisor-owned
// vLLM launch, after the models it already lists.
func addLibraryModels(ctx context.Context, result *Discovery) error {
	roots := libraryRoots(result.Request.Catalog.Profiles)
	if len(roots) == 0 {
		return nil
	}
	result.ModelLibraries = roots
	models, err := libraryModels(ctx, roots)
	if err != nil || len(models) == 0 {
		return err
	}
	for i := range result.Applications {
		found := &result.Applications[i]
		if found.App == "vllm" && found.Binding != nil && found.Binding.Owned != nil {
			found.Models = mergeModels(found.Models, models)
		}
	}
	return nil
}

func mergeModels(models, more []ModelCandidate) []ModelCandidate {
	seen := map[string]bool{}
	merged := append([]ModelCandidate{}, models...)
	for _, model := range models {
		seen[model.ID] = true
	}
	for _, model := range more {
		if !seen[model.ID] {
			seen[model.ID] = true
			merged = append(merged, model)
		}
	}
	return merged
}
