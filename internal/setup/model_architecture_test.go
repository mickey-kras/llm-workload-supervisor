package setup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRegistry is a registry in the layout of vLLM, with enough listed
// names to be trusted.
func fakeRegistry(extra string) string {
	var text strings.Builder
	text.WriteString("_TEXT_GENERATION_MODELS = {\n    # [Decoder-only]\n")
	for i := 0; i < minListedArchitectures; i++ {
		fmt.Fprintf(&text, "    \"Filler%dForCausalLM\": (\"filler\", \"Filler\"),\n", i)
	}
	text.WriteString("    \"LlamaForCausalLM\": (\"llama\", \"LlamaForCausalLM\"),\n")
	text.WriteString("    \"Qwen4MoeForConditionalGeneration\": (\n        \"qwen4\",\n        \"Qwen4\",\n    ),\n}\n\n")
	text.WriteString("_VLLM_MODELS = {\n    **_TEXT_GENERATION_MODELS,\n}\n\n")
	text.WriteString("_PREVIOUSLY_SUPPORTED_MODELS = {\n    \"MambaForCausalLM\": \"0.34.0\",\n}\n\n")
	text.WriteString("_OOT_SUPPORTED_MODELS = {\n    \"BartModel\": \"https://example.invalid/bart-plugin\",\n}\n")
	text.WriteString(extra)
	return text.String()
}

// fakeVLLM makes a virtual environment with a vllm executable and a
// registry, and returns the executable.
func fakeVLLM(t *testing.T, registry string) string {
	t.Helper()
	environment := t.TempDir()
	models := filepath.Join(environment, "lib", "python3.12", "site-packages", "vllm", "model_executor", "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(models, "registry.py"), []byte(registry), 0o644); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(environment, "bin", "vllm")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return executable
}

// architectureModel makes a model folder whose config.json holds config.
func architectureModel(t *testing.T, root, name, config string) string {
	t.Helper()
	path := libraryModel(t, root, name)
	if err := os.WriteFile(filepath.Join(path, "config.json"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRegistryListsTablesAndRemovedArchitectures(t *testing.T) {
	registry := parseVLLMRegistry([]byte(fakeRegistry("")))
	if registry == nil {
		t.Fatal("registry was not read")
	}
	if !registry.listed["LlamaForCausalLM"] || !registry.listed["Qwen4MoeForConditionalGeneration"] {
		t.Fatalf("listed = %v", registry.listed)
	}
	if registry.listed["BartModel"] || registry.listed["MambaForCausalLM"] {
		t.Fatal("a plugin or removed architecture is listed")
	}
	if registry.removed["MambaForCausalLM"] != "0.34.0" {
		t.Fatalf("removed = %v", registry.removed)
	}
	if parseVLLMRegistry([]byte("_TEXT_GENERATION_MODELS = {\n    \"LlamaForCausalLM\": (\"llama\", \"L\"),\n}\n")) != nil {
		t.Fatal("a registry with few names is trusted")
	}
	if parseVLLMRegistry([]byte(strings.Repeat("x", 70000))) != nil {
		t.Fatal("a line longer than the scanner limit is trusted")
	}
}

func TestSupportNamesTheFirstAnswer(t *testing.T) {
	registry := parseVLLMRegistry([]byte(fakeRegistry("")))
	for _, test := range []struct {
		architectures []string
		support       string
		removedIn     string
	}{
		{[]string{"LlamaForCausalLM"}, architectureListed, ""},
		{[]string{"MambaForCausalLM", "LlamaForCausalLM"}, architectureListed, ""},
		{[]string{"MambaForCausalLM"}, architectureRemoved, "0.34.0"},
		{[]string{"BartModel"}, architectureUnlisted, ""},
		{[]string{"Qwen9ForCausalLM"}, architectureUnlisted, ""},
	} {
		support, removedIn := registry.support(test.architectures)
		if support != test.support || removedIn != test.removedIn {
			t.Errorf("support(%v) = %q, %q", test.architectures, support, removedIn)
		}
	}
}

func TestModelArchitecturesReadOnlyAPlainConfig(t *testing.T) {
	root := t.TempDir()
	good := architectureModel(t, root, "Good", `{"architectures": ["LlamaForCausalLM"]}`)
	if got := modelArchitectures(good); len(got) != 1 || got[0] != "LlamaForCausalLM" {
		t.Fatalf("architectures = %v", got)
	}
	for name, config := range map[string]string{
		"None":    `{}`,
		"Invalid": `{"architectures": "LlamaForCausalLM"}`,
		"Odd":     `{"architectures": ["Llama For CausalLM"]}`,
		"Many":    `{"architectures": ["A","B","C","D","E","F","G","H","I"]}`,
		"Broken":  `{`,
	} {
		if got := modelArchitectures(architectureModel(t, root, name, config)); got != nil {
			t.Errorf("%s: architectures = %v", name, got)
		}
	}
	large := architectureModel(t, root, "Large", `{"architectures": ["LlamaForCausalLM"], "pad": "`+strings.Repeat("x", maxArchitectureFile)+`"}`)
	if modelArchitectures(large) != nil {
		t.Error("a large config.json was read")
	}
	linked := filepath.Join(root, "Linked")
	if err := os.Mkdir(linked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(good, "config.json"), filepath.Join(linked, "config.json")); err != nil {
		t.Fatal(err)
	}
	if modelArchitectures(linked) != nil {
		t.Error("a linked config.json was followed")
	}
	if modelArchitectures("relative/Good") != nil || modelArchitectures(filepath.Join(root, "Missing")) != nil {
		t.Error("a relative or missing folder has architectures")
	}
}

func TestRegistryNeedsExactlyOnePlainFile(t *testing.T) {
	if readVLLMArchitectures("vllm") != nil {
		t.Fatal("a relative executable has a registry")
	}
	if readVLLMArchitectures(filepath.Join(t.TempDir(), "bin", "vllm")) != nil {
		t.Fatal("an executable without a registry has one")
	}
	executable := fakeVLLM(t, fakeRegistry(""))
	if readVLLMArchitectures(executable) == nil {
		t.Fatal("the registry was not read")
	}
	second := filepath.Join(filepath.Dir(filepath.Dir(executable)), "lib", "python3.13", "site-packages", "vllm", "model_executor", "models")
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second, "registry.py"), []byte(fakeRegistry("")), 0o644); err != nil {
		t.Fatal(err)
	}
	if readVLLMArchitectures(executable) != nil {
		t.Fatal("two registries gave an answer")
	}
}

func TestDiscoveryAdvisesOnTheArchitecturesOfLocalModels(t *testing.T) {
	root := t.TempDir()
	listed := architectureModel(t, root, "Listed", `{"architectures": ["LlamaForCausalLM"]}`)
	newer := architectureModel(t, root, "Newer", `{"architectures": ["Qwen9ForCausalLM"]}`)
	removed := architectureModel(t, root, "Removed", `{"architectures": ["MambaForCausalLM"]}`)
	unknown := architectureModel(t, root, "Unknown", `{}`)
	models := func() []ModelCandidate {
		return []ModelCandidate{
			{ID: listed, Locality: "local"}, {ID: newer, Locality: "local"}, {ID: removed, Locality: "local"},
			{ID: unknown, Locality: "local"}, {ID: "org/remote", Locality: "unknown"},
		}
	}
	executable := fakeVLLM(t, fakeRegistry(""))
	owned := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{Executable: executable}}, Models: models()}
	same := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{Executable: executable}}, Models: models()[:1]}
	unread := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{Executable: filepath.Join(root, "bin", "vllm")}}, Models: models()}
	service := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Unit: "vllm.service"}, Models: models()}
	result := Discovery{Applications: []ApplicationCandidate{owned, same, unread, service}}
	addModelArchitectures(context.Background(), &result)

	got := result.Applications[0].Models
	want := []ModelCandidate{
		{ID: listed, Locality: "local", Architecture: "LlamaForCausalLM", ArchitectureSupport: architectureListed},
		{ID: newer, Locality: "local", Architecture: "Qwen9ForCausalLM", ArchitectureSupport: architectureUnlisted},
		{ID: removed, Locality: "local", Architecture: "MambaForCausalLM", ArchitectureSupport: architectureRemoved, ArchitectureRemovedIn: "0.34.0"},
		{ID: unknown, Locality: "local"},
		{ID: "org/remote", Locality: "unknown"},
	}
	for i := range want {
		if got[i].Architecture != want[i].Architecture || got[i].ArchitectureSupport != want[i].ArchitectureSupport || got[i].ArchitectureRemovedIn != want[i].ArchitectureRemovedIn {
			t.Errorf("model %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if result.Applications[1].Models[0].ArchitectureSupport != architectureListed {
		t.Error("a second launch of the same vLLM got no advice")
	}
	for _, app := range result.Applications[2:] {
		for _, model := range app.Models {
			if model.ArchitectureSupport != "" {
				t.Errorf("%+v got advice without a readable registry", model)
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := Discovery{Applications: []ApplicationCandidate{{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{Executable: executable}}, Models: models()}}}
	addModelArchitectures(ctx, &cancelled)
	if cancelled.Applications[0].Models[0].ArchitectureSupport != "" {
		t.Error("a cancelled discovery read a model")
	}
}
