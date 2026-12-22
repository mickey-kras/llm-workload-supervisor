package setup

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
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
	if got, want := libraryRoots(profiles), []string{"/models/serve", "/models/candidates"}; !reflect.DeepEqual(got, want) {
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
	models, err := libraryModels(context.Background(), []string{root, filepath.Join(root, "missing")})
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
	models, err := libraryModels(context.Background(), []string{filepath.Join(base, "serve"), filepath.Join(base, "candidates")})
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
	if _, err := libraryModels(ctx, []string{root}); err == nil {
		t.Fatal("a cancelled listing succeeded")
	}
	result := Discovery{}
	result.Request.Catalog.Profiles = []control.WorkloadProfile{ownedProfile(filepath.Join(root, "Model"))}
	offerLibraryModels(ctx, &result)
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
	if err := addLibraryModels(context.Background(), &result); err != nil {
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
	if err := addLibraryModels(context.Background(), &result); err != nil || len(result.Applications[0].Models) != 0 {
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
	if err := addLibraryModels(context.Background(), &result); err != nil || !reflect.DeepEqual(result.ModelLibraries, []string{root}) {
		t.Fatalf("libraries = %v, err = %v", result.ModelLibraries, err)
	}
}
