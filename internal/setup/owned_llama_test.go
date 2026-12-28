package setup

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
	"github.com/mickey-kras/llm-workload-supervisor/internal/vllmkey"
)

const testManagerCgroup = "/user.slice/user-1000.slice/user@1000.service"

// ggufBytes is a GGUF file of version 3 with no tensor and the given text
// metadata, in key order of the arguments.
func ggufBytes(pairs ...string) []byte {
	var b bytes.Buffer
	text := func(s string) {
		_ = binary.Write(&b, binary.LittleEndian, uint64(len(s)))
		b.WriteString(s)
	}
	b.WriteString("GGUF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(3))
	_ = binary.Write(&b, binary.LittleEndian, uint64(0))
	_ = binary.Write(&b, binary.LittleEndian, uint64(len(pairs)/2))
	for i := 0; i+1 < len(pairs); i += 2 {
		text(pairs[i])
		_ = binary.Write(&b, binary.LittleEndian, uint32(8))
		text(pairs[i+1])
	}
	return b.Bytes()
}

// llamaDraft is a llama.cpp draft whose model folder holds model.gguf with
// the chat template in its metadata.
func llamaDraft(t *testing.T, id string, port uint16) Draft {
	t.Helper()
	model := filepath.Join(t.TempDir(), id)
	if err := os.Mkdir(model, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := ggufBytes("general.architecture", "qwen3", "tokenizer.chat_template", "{{ messages }}")
	if err := os.WriteFile(filepath.Join(model, "model.gguf"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return Draft{ID: id, Label: "GGUF " + id, App: control.RuntimeLlamaCpp, Binding: &DraftBinding{
		Instance: "owned",
		Owned:    &DraftOwnedLaunch{Executable: "/opt/llama.cpp/llama-server", ModelPath: model, Port: port},
	}}
}

func TestLlamaOwnedProfileSynthesis(t *testing.T) {
	home := t.TempDir()
	d := llamaDraft(t, "qwen-gguf", 9200)
	profile, raw, err := OwnedProfile(d, testManagerCgroup, home)
	if err != nil {
		t.Fatal(err)
	}
	n := profile.NativeModel
	if n.Runtime != control.RuntimeLlamaCpp || n.Model != "qwen-gguf" || n.Owned.Alias != "qwen-gguf" || n.Owned.MaxModelLen != defaultLlamaContext ||
		n.Owned.Llama.File != "model.gguf" || n.ChatTemplate != "" || n.ChatTemplateSHA256 != modelcheck.PinTemplate("{{ messages }}") ||
		n.EnvironmentFile != OwnedEnvironmentFile(home, "qwen-gguf") || n.Owned.ArtifactSandbox || n.LaunchSHA256 != digest(raw) {
		t.Fatalf("profile = %+v, owned %+v", n, n.Owned)
	}
	if !strings.Contains(string(raw), " --model "+d.Binding.Owned.ModelPath+"/model.gguf --alias qwen-gguf ") || strings.Contains(string(raw), "--chat-template-file") {
		t.Fatalf("unit:\n%s", raw)
	}
	if got := (control.Catalog{Profiles: []control.WorkloadProfile{profile}}); control.LowestCatalogVersion(got) != control.CatalogVersionLlama {
		t.Fatal("a llama.cpp profile did not need catalog version 9")
	}

	// A template file in the folder takes the place of the metadata.
	template := filepath.Join(d.Binding.Owned.ModelPath, control.LlamaTemplateName)
	if err := os.WriteFile(template, []byte("{{ other }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.Binding.Owned.Alias, d.Binding.Owned.MaxModelLen = "coder", 8192
	d.Binding.Owned.Llama = &control.LlamaOptions{GPULayers: "all", Parallel: 2, File: "ignored.gguf"}
	profile, raw, err = OwnedProfile(d, testManagerCgroup, home)
	if err != nil {
		t.Fatal(err)
	}
	n = profile.NativeModel
	if n.ChatTemplate != template || n.ChatTemplateSHA256 != modelcheck.PinTemplate("{{ other }}") || n.Model != "coder" || n.Owned.Llama.File != "model.gguf" {
		t.Fatalf("profile with a template file = %+v, options %+v", n, n.Owned.Llama)
	}
	if !strings.Contains(string(raw), " --ctx-size 16384 --parallel 2 --n-gpu-layers all --chat-template-file "+template+" ") {
		t.Fatalf("unit:\n%s", raw)
	}
}

func TestLlamaOwnedProfileNeedsAGGUFFolder(t *testing.T) {
	cases := map[string]func(t *testing.T, model string){
		"no GGUF file": func(t *testing.T, model string) {
			if err := os.Remove(filepath.Join(model, "model.gguf")); err != nil {
				t.Fatal(err)
			}
		},
		"two GGUF files": func(t *testing.T, model string) {
			if err := os.WriteFile(filepath.Join(model, "other.gguf"), ggufBytes(), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"safetensors file": func(t *testing.T, model string) {
			if err := os.WriteFile(filepath.Join(model, "model.safetensors"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"no chat template": func(t *testing.T, model string) {
			if err := os.WriteFile(filepath.Join(model, "model.gguf"), ggufBytes("general.architecture", "qwen3"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"file that is no GGUF": func(t *testing.T, model string) {
			if err := os.WriteFile(filepath.Join(model, "model.gguf"), []byte("not a model"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"missing folder": func(t *testing.T, model string) {
			if err := os.RemoveAll(model); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			d := llamaDraft(t, "qwen-gguf", 9200)
			change(t, d.Binding.Owned.ModelPath)
			_, _, err := OwnedProfile(d, testManagerCgroup, t.TempDir())
			if !errors.Is(err, modelcheck.ErrNoGGUFLaunch) || strings.Contains(err.Error(), d.Binding.Owned.ModelPath) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestLlamaDraftRules(t *testing.T) {
	valid := llamaDraft(t, "qwen-gguf", 9200)
	if err := validateDrafts(draftsVersionLlama, []Draft{valid}); err != nil {
		t.Fatal(err)
	}
	if err := validateDrafts(draftsVersionServing, []Draft{valid}); err == nil {
		t.Fatal("drafts version 3 accepted a llama.cpp draft")
	}
	refused := map[string]func(*Draft){
		"no executable":   func(d *Draft) { d.Binding.Owned.Executable = "" },
		"vLLM executable": func(d *Draft) { d.Binding.Owned.Executable = "/opt/vllm/bin/vllm" },
		"serving options": func(d *Draft) {
			d.Binding.Owned.Serving = control.ServingOptions{Version: control.ServingOptionsVersion, MaxNumSeqs: 4}
		},
		"kept cache":           func(d *Draft) { d.Binding.Owned.KeepCache = true },
		"compatible tokenizer": func(d *Draft) { d.Binding.Owned.TokenizerCompat = true },
		"invalid GPU layers":   func(d *Draft) { d.Binding.Owned.Llama = &control.LlamaOptions{GPULayers: "auto"} },
		"too many slots":       func(d *Draft) { d.Binding.Owned.Llama = &control.LlamaOptions{Parallel: control.MaxLlamaParallel + 1} },
	}
	for name, change := range refused {
		t.Run(name, func(t *testing.T) {
			d := llamaDraft(t, "qwen-gguf", 9200)
			change(&d)
			if err := validateDrafts(draftsVersionLlama, []Draft{d}); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	vllm := ownedDraft("vision", 9100)
	vllm.Binding.Owned.Llama = &control.LlamaOptions{}
	if err := validateDrafts(1, []Draft{vllm}); err == nil {
		t.Fatal("a vLLM draft accepted llama-server options")
	}
}

func TestLlamaKeyFileSetsItsVariable(t *testing.T) {
	home := t.TempDir()
	profile, _, err := OwnedProfile(llamaDraft(t, "qwen-gguf", 9200), testManagerCgroup, home)
	if err != nil {
		t.Fatal(err)
	}
	plan := unitPlan{keys: map[string]string{}, createdKeys: map[string]bool{}, keyNames: map[string]string{}}
	if err := pinOwnedFiles(profile, home, plan); err != nil {
		t.Fatal(err)
	}
	if err := ensureOwnedKey(plan, profile.Unit); err != nil {
		t.Fatal(err)
	}
	path := profile.NativeModel.EnvironmentFile
	if _, err := vllmkey.ReadNamed(path, vllmkey.LlamaName); err != nil || !plan.createdKeys[profile.Unit] {
		t.Fatalf("key file: %v, created %v", err, plan.createdKeys)
	}
	if _, err := vllmkey.Read(path); err == nil {
		t.Fatal("the key file of a llama.cpp launch sets the vLLM variable")
	}
	if ownedKeyMissing(profile) {
		t.Fatal("the created key file counts as missing")
	}
	// A key file of the same workload for vLLM is not replaced.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !ownedKeyMissing(profile) {
		t.Fatal("a missing key file of a llama.cpp launch does not block")
	}
	if err := vllmkey.Ensure(path); err != nil {
		t.Fatal(err)
	}
	if err := ensureOwnedKey(plan, profile.Unit); err == nil {
		t.Fatal("a key file for vLLM passed for a llama.cpp launch")
	}
}

func TestLlamaBackstopsAddNoSandbox(t *testing.T) {
	home := t.TempDir()
	profile, _, err := OwnedProfile(llamaDraft(t, "qwen-gguf", 9200), testManagerCgroup, home)
	if err != nil {
		t.Fatal(err)
	}
	request, err := deriveOwnedBackstops(Request{Catalog: control.Catalog{Version: control.CatalogVersionLlama, Profiles: []control.WorkloadProfile{profile}}})
	if err != nil {
		t.Fatal(err)
	}
	got := request.Catalog.Profiles[0].NativeModel
	if got.Owned.ArtifactSandbox || got.Owned.SandboxLauncher || got.Owned.ModelFiles != "" || got.LaunchSHA256 != profile.NativeModel.LaunchSHA256 || request.Catalog.Version != control.CatalogVersionLlama {
		t.Fatalf("backstops changed the launch: %+v, version %d", got.Owned, request.Catalog.Version)
	}
	if err := request.Catalog.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLlamaModelStatusUsesTheGGUFResult(t *testing.T) {
	d := llamaDraft(t, "qwen-gguf", 9200)
	profile, _, err := OwnedProfile(d, testManagerCgroup, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	entry, launch := baseEntry(profile)
	if launch.ggufFile != "model.gguf" || launch.sidecar || !entry.CheckAvailable || !entry.LaunchBlocked {
		t.Fatalf("launch = %+v, entry = %+v", launch, entry)
	}
	checker := modelcheck.Checker{Version: modelcheck.CheckerVersion}
	record, err := checker.Run(t.Context(), modelcheck.Request{Model: "qwen-gguf", Root: launch.root, Format: modelcheck.FormatGGUF})
	if err != nil {
		t.Fatal(err)
	}
	if status, reason := launch.storedStatus(record, "qwen-gguf"); reason != "" || status != record.Status || !launch.allows(record) {
		t.Fatalf("GGUF result: %s %s, allowed %v, checks %+v", status, reason, launch.allows(record), record.Checks)
	}
	// A vLLM launch of the same folder does not use the GGUF result.
	vllm := checkedLaunch{root: launch.root, pin: launch.pin}
	if _, reason := vllm.storedStatus(record, "qwen-gguf"); reason != modelcheck.ReasonOtherFormat || vllm.allows(record) {
		t.Fatalf("a vLLM launch used a GGUF result: %s", reason)
	}
	// A rewritten GGUF file blocks the launch.
	raw := ggufBytes("general.architecture", "qwen3", "tokenizer.chat_template", "{{ changed }}")
	if err := os.WriteFile(filepath.Join(launch.root, "model.gguf"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if launch.allows(record) {
		t.Fatal("a rewritten GGUF file kept its launch")
	}
}
