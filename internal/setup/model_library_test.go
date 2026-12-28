package setup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// libraryModel makes a model folder with a config.json.
func libraryModel(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func ownedProfile(model string) control.WorkloadProfile {
	return control.WorkloadProfile{NativeModel: &control.NativeModel{Runtime: "vllm", Owned: &control.OwnedLaunch{ModelPath: model}}}
}

func modelIDs(models []ModelCandidate) []string {
	ids := []string{}
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

func TestLibraryRootsAreTheParentsOfConfiguredModels(t *testing.T) {
	profiles := []control.WorkloadProfile{
		ownedProfile("/models/serve/a"), ownedProfile("/models/serve/b"), ownedProfile("/models/candidates/c"),
		ownedProfile("relative/d"), ownedProfile("/models/../e"), ownedProfile("/f"),
		{NativeModel: &control.NativeModel{Runtime: "vllm"}}, {},
	}
	if got, want := libraryRoots("/models/chosen", profiles), []string{"/models/chosen", "/models/serve", "/models/candidates"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v, want %v", got, want)
	}
}

func TestLibraryListsOnlyModelFolders(t *testing.T) {
	root := t.TempDir()
	model := libraryModel(t, root, "Model-A")
	libraryModel(t, root, ".hidden")
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Model-A.sha256"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// A linked folder and a linked config.json are not followed.
	outside := libraryModel(t, t.TempDir(), "Outside")
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "linked-config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "config.json"), filepath.Join(root, "linked-config", "config.json")); err != nil {
		t.Fatal(err)
	}
	models, err := libraryModels(context.Background(), []string{root, filepath.Join(root, "missing")}, "vllm")
	if err != nil {
		t.Fatal(err)
	}
	want := []ModelCandidate{{ID: model, Label: "Model-A", Source: "library", Loaded: "unknown", Locality: "local"}}
	if !reflect.DeepEqual(models, want) {
		t.Fatalf("models = %+v, want %+v", models, want)
	}
}

func TestLibraryNamesTheFolderOfModelsWithTheSameName(t *testing.T) {
	base := t.TempDir()
	serve := libraryModel(t, filepath.Join(base, "serve"), "Model")
	candidate := libraryModel(t, filepath.Join(base, "candidates"), "Model")
	models, err := libraryModels(context.Background(), []string{filepath.Join(base, "serve"), filepath.Join(base, "candidates")}, "vllm")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != serve || models[0].Label != "Model in serve" || models[1].ID != candidate || models[1].Label != "Model in candidates" {
		t.Fatalf("models = %+v", models)
	}
}

func TestLibraryStopsWhenCancelled(t *testing.T) {
	root := t.TempDir()
	libraryModel(t, root, "Model")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := libraryModels(ctx, []string{root}, "vllm"); err == nil {
		t.Fatal("a cancelled listing succeeded")
	}
	result := Discovery{}
	result.Request.Catalog.Profiles = []control.WorkloadProfile{ownedProfile(filepath.Join(root, "Model"))}
	offerLibraryModels(ctx, t.TempDir(), &result)
	if len(result.Errors) != 1 {
		t.Fatalf("errors = %v", result.Errors)
	}
}

func TestDiscoveryOffersLibraryModelsToNewOwnedLaunches(t *testing.T) {
	root := t.TempDir()
	configured := libraryModel(t, root, "Configured")
	other := libraryModel(t, root, "Other")
	owned := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}, Models: []ModelCandidate{{ID: other, Label: "kept", Source: "directory"}}}
	service := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Unit: "vllm.service"}, Models: []ModelCandidate{}}
	comfy := ApplicationCandidate{App: "comfyui", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}, Models: []ModelCandidate{}}
	result := Discovery{Applications: []ApplicationCandidate{owned, service, comfy}}
	result.Request.Catalog.Profiles = []control.WorkloadProfile{ownedProfile(configured)}
	if err := addLibraryModels(context.Background(), "", &result); err != nil {
		t.Fatal(err)
	}
	if got, want := modelIDs(result.Applications[0].Models), []string{other, configured}; !reflect.DeepEqual(got, want) {
		t.Fatalf("owned models = %v, want %v", got, want)
	}
	if result.Applications[0].Models[0].Label != "kept" {
		t.Fatal("a listed model was replaced")
	}
	if len(result.Applications[1].Models) != 0 || len(result.Applications[2].Models) != 0 {
		t.Fatal("library models were offered to an existing service or to ComfyUI")
	}
}

func TestDiscoveryWithoutConfiguredModelsScansNothing(t *testing.T) {
	result := Discovery{Applications: []ApplicationCandidate{{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}, Models: []ModelCandidate{}}}}
	if err := addLibraryModels(context.Background(), "", &result); err != nil || len(result.Applications[0].Models) != 0 {
		t.Fatalf("models = %v, err = %v", result.Applications[0].Models, err)
	}
}

func TestChosenModelFolderOffersTheFoldersBesideIt(t *testing.T) {
	root := t.TempDir()
	chosen := libraryModel(t, root, "B-chosen")
	other := libraryModel(t, root, "A-other")
	got, err := Probe(context.Background(), ProbeRequest{App: "vllm", Reference: chosen, ReferenceKind: "model-directory"})
	if err != nil {
		t.Fatal(err)
	}
	if ids, want := modelIDs(got.Models), []string{chosen, other}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("models = %v, want %v", ids, want)
	}
	if got.Models[0].Source != "directory" || got.Models[1].Source != "library" {
		t.Fatalf("sources = %+v", got.Models)
	}
}

func TestDiscoveryNamesTheModelLibraries(t *testing.T) {
	root := t.TempDir()
	result := Discovery{}
	result.Request.Catalog.Profiles = []control.WorkloadProfile{ownedProfile(libraryModel(t, root, "Configured"))}
	if err := addLibraryModels(context.Background(), "", &result); err != nil || !reflect.DeepEqual(result.ModelLibraries, []string{root}) {
		t.Fatalf("libraries = %v, err = %v", result.ModelLibraries, err)
	}
}

func TestSetModelLibraryListsAndStoresTheFolder(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	model := libraryModel(t, root, "Model-A")
	got, err := SetModelLibrary(context.Background(), home, ModelLibraryRequest{Version: 1, Folder: root, Executable: "/missing/bin/vllm"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.Folder != root || !reflect.DeepEqual(modelIDs(got.Models), []string{model}) {
		t.Fatalf("library = %+v", got)
	}
	if stored := readModelLibrary(home); stored != root {
		t.Fatalf("stored folder = %q, want %q", stored, root)
	}
	// Discovery lists the stored folder with no configured model.
	result := Discovery{Applications: []ApplicationCandidate{{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}, Models: []ModelCandidate{}}}}
	offerLibraryModels(context.Background(), home, &result)
	if !reflect.DeepEqual(result.ModelLibraries, []string{root}) || !reflect.DeepEqual(modelIDs(result.Applications[0].Models), []string{model}) {
		t.Fatalf("libraries = %v, models = %v", result.ModelLibraries, result.Applications[0].Models)
	}
}

func TestSetModelLibraryAcceptsAFolderWithoutModels(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	got, err := SetModelLibrary(context.Background(), home, ModelLibraryRequest{Version: 1, Folder: root})
	if err != nil || len(got.Models) != 0 || got.Models == nil {
		t.Fatalf("library = %+v, err = %v", got, err)
	}
}

func TestSetModelLibraryRefusesUnusableRequests(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for name, request := range map[string]ModelLibraryRequest{
		"version":  {Version: 2, Folder: root},
		"relative": {Version: 1, Folder: "models"},
		"unclean":  {Version: 1, Folder: root + "/"},
		"root":     {Version: 1, Folder: "/"},
		"newline":  {Version: 1, Folder: root + "\n"},
		"long":     {Version: 1, Folder: "/" + strings.Repeat("a", 4096)},
		"missing":  {Version: 1, Folder: filepath.Join(root, "missing")},
		"link":     {Version: 1, Folder: link},
		"file":     {Version: 1, Folder: file},
	} {
		home := t.TempDir()
		if _, err := SetModelLibrary(context.Background(), home, request); err == nil {
			t.Errorf("%s: request was accepted", name)
		}
		if stored := readModelLibrary(home); stored != "" {
			t.Errorf("%s: stored %q", name, stored)
		}
	}
}

func TestSetModelLibraryStopsOnCancelAndOnAnUntrustedHome(t *testing.T) {
	root := t.TempDir()
	libraryModel(t, root, "Model")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SetModelLibrary(ctx, t.TempDir(), ModelLibraryRequest{Version: 1, Folder: root}); err == nil {
		t.Fatal("a cancelled listing was stored")
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".config"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SetModelLibrary(context.Background(), home, ModelLibraryRequest{Version: 1, Folder: root}); err == nil {
		t.Fatal("the folder was stored below a file")
	}
}

func TestStoredModelLibraryIsIgnoredWhenUnusable(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"invalid": "{",
		"version": `{"version":2,"folder":"` + root + `"}`,
		"missing": `{"version":1,"folder":"` + filepath.Join(root, "gone") + `"}`,
	} {
		home := t.TempDir()
		config := filepath.Join(home, filepath.Dir(modelLibraryFile))
		if err := os.MkdirAll(config, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, modelLibraryFile), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if stored := readModelLibrary(home); stored != "" {
			t.Errorf("%s: stored folder = %q", name, stored)
		}
	}
}

func TestLibraryModelsGetArchitectureAdvice(t *testing.T) {
	root := t.TempDir()
	newer := architectureModel(t, root, "Newer", `{"architectures": ["Qwen9ForCausalLM"]}`)
	got, err := SetModelLibrary(context.Background(), t.TempDir(), ModelLibraryRequest{Version: 1, Folder: root, Executable: fakeVLLM(t, fakeRegistry(""))})
	if err != nil || len(got.Models) != 1 || got.Models[0].ID != newer || got.Models[0].ArchitectureSupport != architectureUnlisted {
		t.Fatalf("library = %+v, err = %v", got, err)
	}
	models := []ModelCandidate{{ID: newer, Locality: "local"}}
	adviseLibraryModels(context.Background(), "relative/vllm", models)
	adviseLibraryModels(context.Background(), "/missing/bin/vllm", models)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	adviseLibraryModels(ctx, fakeVLLM(t, fakeRegistry("")), models)
	if models[0].Architecture != "" {
		t.Fatalf("advice without a registry or after a cancel: %+v", models[0])
	}
}

func TestModelLibraryListsGGUFFoldersForLlamaCpp(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	safetensors := libraryModel(t, root, "Model-A")
	gguf := filepath.Join(root, "Model-GGUF")
	if err := os.Mkdir(gguf, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gguf, "model.Q6_K.gguf"), []byte("GGUF"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A folder that only has a GGUF file in a folder of its own is not a model folder.
	if err := os.MkdirAll(filepath.Join(root, "Nested", "inner.gguf"), 0o700); err != nil {
		t.Fatal(err)
	}
	for executable, want := range map[string]string{"/opt/llama.cpp/llama-server": gguf, "/opt/vllm/bin/vllm": safetensors, "": safetensors} {
		got, err := SetModelLibrary(context.Background(), home, ModelLibraryRequest{Version: 1, Folder: root, Executable: executable})
		if err != nil || !reflect.DeepEqual(modelIDs(got.Models), []string{want}) {
			t.Fatalf("executable %q: models = %v, err = %v", executable, modelIDs(got.Models), err)
		}
	}
	// Discovery offers each application its own model folders.
	result := Discovery{Applications: []ApplicationCandidate{
		{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}},
		{App: control.RuntimeLlamaCpp, Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}},
		{App: control.RuntimeLlamaCpp},
	}}
	offerLibraryModels(context.Background(), home, &result)
	if !reflect.DeepEqual(modelIDs(result.Applications[0].Models), []string{safetensors}) || !reflect.DeepEqual(modelIDs(result.Applications[1].Models), []string{gguf}) || result.Applications[2].Models != nil {
		t.Fatalf("models = %v, %v, %v", result.Applications[0].Models, result.Applications[1].Models, result.Applications[2].Models)
	}
}
