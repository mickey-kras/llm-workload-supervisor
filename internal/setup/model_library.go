package setup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
)

// maxLibraryFolders bounds how many model library folders one listing reads.
const maxLibraryFolders = 16

// libraryRoots are the folders that hold the local models of the user: the
// models folder that the user chose in setup, then the parent folder of each
// configured supervisor-owned model. Setup learns them from these choices
// and scans no other place.
func libraryRoots(chosen string, profiles []control.WorkloadProfile) []string {
	roots := []string{}
	seen := map[string]bool{}
	add := func(root string) {
		if root != "" && !seen[root] && len(roots) < maxLibraryFolders {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	add(chosen)
	for _, profile := range profiles {
		if profile.NativeModel != nil && profile.NativeModel.Owned != nil {
			add(libraryRoot(profile.NativeModel.Owned.ModelPath))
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
// libraryModels lists the model folders of the roots for one application:
// a folder with a config.json file for vLLM, or a folder with a GGUF file
// for llama.cpp.
func libraryModels(ctx context.Context, roots []string, app string) ([]ModelCandidate, error) {
	paths := []string{}
	for _, root := range roots {
		found, err := libraryFolder(ctx, root, app)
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

func libraryFolder(ctx context.Context, root, app string) ([]string, error) {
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
		if validModelID(path) && libraryModelFolder(path, app) {
			found = append(found, path)
		}
	}
	sort.Strings(found)
	return found, nil
}

// libraryModelFolder reports a folder that holds a model for the
// application. It reads the names and types of the entries only.
func libraryModelFolder(path, app string) bool {
	if app != control.RuntimeLlamaCpp {
		info, err := os.Lstat(filepath.Join(path, "config.json"))
		return err == nil && info.Mode().IsRegular()
	}
	folder, err := os.Open(path)
	if err != nil {
		return false
	}
	defer folder.Close()
	entries, err := folder.ReadDir(maxDiscoveryModels + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".gguf") {
			return true
		}
	}
	return false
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
func offerLibraryModels(ctx context.Context, home string, result *Discovery) {
	if err := addLibraryModels(ctx, readModelLibrary(home), result); err != nil {
		result.Errors = append(result.Errors, "Model folders could not be listed. Choose a model folder.")
	}
}

// addLibraryModels offers the library models to each new supervisor-owned
// vLLM launch, after the models it already lists.
func addLibraryModels(ctx context.Context, chosen string, result *Discovery) error {
	roots := libraryRoots(chosen, result.Request.Catalog.Profiles)
	if len(roots) == 0 {
		return nil
	}
	result.ModelLibraries = roots
	for _, app := range nativeApplications {
		models, err := libraryModels(ctx, roots, app)
		if err != nil {
			return err
		}
		if len(models) == 0 {
			continue
		}
		for i := range result.Applications {
			found := &result.Applications[i]
			if found.App == app && found.Binding != nil && found.Binding.Owned != nil {
				found.Models = mergeModels(found.Models, models)
			}
		}
	}
	return nil
}

// markTokenizerCompat marks each local model folder that has a usable
// tokenizer-compat folder. It reads only the names and types of the
// entries of that folder, at most a few, and follows no link.
func markTokenizerCompat(ctx context.Context, models []ModelCandidate) {
	for i := range models {
		if ctx.Err() != nil {
			return
		}
		model := &models[i]
		model.TokenizerCompat = model.Locality == "local" && filepath.IsAbs(model.ID) && modelcheck.CompatAvailable(model.ID)
	}
}

// addTokenizerCompat marks the local models of each supervisor-owned vLLM
// launch.
func addTokenizerCompat(ctx context.Context, result *Discovery) {
	for i := range result.Applications {
		found := &result.Applications[i]
		if found.App == "vllm" && found.Binding != nil && found.Binding.Owned != nil {
			markTokenizerCompat(ctx, found.Models)
		}
	}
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

// modelLibraryFile holds the models folder that the user chose in setup.
const modelLibraryFile = ".config/llm-workload-supervisor/model-library.json"

// MaxModelLibraryRequestBytes bounds a model-library request.
const MaxModelLibraryRequestBytes = 16384

// ModelLibraryRequest names the folder that holds the models of the user.
// Executable is optional: the executable of the launch. A llama-server
// executable lists the GGUF model folders. A vLLM executable lists the
// safetensors model folders, with architecture advice.
type ModelLibraryRequest struct {
	Version    int    `json:"version"`
	Folder     string `json:"folder"`
	Executable string `json:"executable,omitempty"`
}

// ModelLibrary is the stored models folder and the model folders in it.
type ModelLibrary struct {
	Version int              `json:"version"`
	Folder  string           `json:"folder"`
	Models  []ModelCandidate `json:"models"`
}

type storedModelLibrary struct {
	Version int    `json:"version"`
	Folder  string `json:"folder"`
}

// usableLibrary reports a folder that setup can list: an absolute clean
// path, not the root, to a real folder that is not a link.
func usableLibrary(folder string) bool {
	if len(folder) > 4096 || !filepath.IsAbs(folder) || filepath.Clean(folder) != folder || folder == "/" || !validModelID(folder) {
		return false
	}
	info, err := os.Lstat(folder)
	return err == nil && info.IsDir()
}

// SetModelLibrary lists the model folders in the folder that the user
// chose, and stores the folder so that discovery lists them again. It reads
// folder entries and file types only, as libraryModels does. It changes
// nothing in the folder.
func SetModelLibrary(ctx context.Context, home string, request ModelLibraryRequest) (ModelLibrary, error) {
	if request.Version != 1 {
		return ModelLibrary{}, errors.New("unsupported model library request version")
	}
	if !usableLibrary(request.Folder) {
		return ModelLibrary{}, errors.New("choose an existing folder; a link is not accepted")
	}
	app := "vllm"
	if filepath.Base(request.Executable) == control.LlamaServerName {
		app = control.RuntimeLlamaCpp
	}
	models, err := libraryModels(ctx, []string{request.Folder}, app)
	if err != nil {
		return ModelLibrary{}, err
	}
	if app == "vllm" {
		adviseLibraryModels(ctx, request.Executable, models)
		markTokenizerCompat(ctx, models)
	}
	root := filepath.Join(home, filepath.Dir(modelLibraryFile))
	if err := mkdirTrusted(root); err != nil {
		return ModelLibrary{}, err
	}
	if err := writeJSON(filepath.Join(home, modelLibraryFile), storedModelLibrary{Version: 1, Folder: request.Folder}); err != nil {
		return ModelLibrary{}, err
	}
	return ModelLibrary{Version: 1, Folder: request.Folder, Models: models}, nil
}

// adviseLibraryModels adds the architecture advice of one vLLM executable.
func adviseLibraryModels(ctx context.Context, executable string, models []ModelCandidate) {
	if !filepath.IsAbs(executable) || filepath.Clean(executable) != executable {
		return
	}
	advice := architectureAdvice{registries: map[string]*vllmArchitectures{}, configs: map[string][]string{}}
	registry := advice.registry(executable)
	if registry == nil {
		return
	}
	for i := range models {
		if ctx.Err() != nil {
			return
		}
		advice.advise(registry, &models[i])
	}
}

// readModelLibrary returns the stored models folder, or "" when there is
// none or setup cannot use it. A stored folder never stops discovery.
func readModelLibrary(home string) string {
	data, err := privateRead(filepath.Join(home, modelLibraryFile))
	if err != nil {
		return ""
	}
	var stored storedModelLibrary
	if json.Unmarshal(data, &stored) != nil || stored.Version != 1 || !usableLibrary(stored.Folder) {
		return ""
	}
	return stored.Folder
}
