package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/deployment"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
)

const compatTemplate = "{{ compat }}"

// compatModel writes a model that ships its own tokenizer code and a
// tokenizer-compat folder into the model folder of draft id.
func compatModel(t *testing.T, id string) string {
	t.Helper()
	root := filepath.Join(testModelRoot, id)
	for name, content := range map[string]string{
		"config.json":                            `{"architectures":["Qwen4MoeForConditionalGeneration"]}`,
		"model.safetensors":                      "weights",
		"tokenizer.json":                         `{"model":{"vocab":{"own":1}}}`,
		"tokenizer_config.json":                  `{"auto_map":{"AutoTokenizer":["tokenization_qwen4.Qwen4Tokenizer",null]}}`,
		"processor_config.json":                  `{"auto_map":{"AutoProcessor":"processing_qwen4.Qwen4Processor"}}`,
		"tokenization_qwen4.py":                  "import os",
		".quant_summary.txt":                     "quantizer table",
		"tokenizer-compat/merges.txt":            "a b",
		"tokenizer-compat/vocab.json":            `{"a":1}`,
		"tokenizer-compat/tokenizer.json":        `{"model":{"vocab":{"plain":1}}}`,
		"tokenizer-compat/tokenizer_config.json": `{"tokenizer_class":"PreTrainedTokenizerFast"}`,
		"tokenizer-compat/chat_template.jinja":   compatTemplate,
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func compatDraft(t *testing.T, id string, port uint16) (Draft, string) {
	t.Helper()
	root := compatModel(t, id)
	draft := ownedDraft(id, port)
	draft.Binding.Owned.TokenizerCompat = true
	return draft, root
}

const testManager = "/user.slice/user-1000.slice/user@1000.service"

// A launch with the compatible tokenizer pins the template of
// tokenizer-compat, binds that folder at the top level of the view, shows
// no Python file, and uses the Hugging Face tokenizer mode. The launch gate
// accepts only the result of a check with the same choice.
func TestOwnedProfileWithTheCompatibleTokenizer(t *testing.T) {
	home := t.TempDir()
	draft, root := compatDraft(t, "compat", 9141)
	profile, raw, err := OwnedProfile(draft, testManager, home)
	if err != nil {
		t.Fatal(err)
	}
	n := profile.NativeModel
	compat := filepath.Join(root, control.TokenizerCompatDirectory)
	const want = "chat_template.jinja config.json merges.txt model.safetensors tokenizer.json tokenizer_config.json vocab.json"
	if !n.Owned.TokenizerCompat || n.Owned.ModelFiles != want || n.ChatTemplate != filepath.Join(compat, "chat_template.jinja") || n.ChatTemplateSHA256 != modelcheck.PinTemplate(compatTemplate) {
		t.Fatalf("profile = %+v, template %s", n.Owned, n.ChatTemplate)
	}
	if n.Owned.Serving.TokenizerMode != control.TokenizerModeHF || !strings.Contains(string(raw), " --tokenizer-mode hf") {
		t.Fatalf("launch without the Hugging Face tokenizer mode:\n%s", raw)
	}
	unit := string(raw)
	if !strings.Contains(unit, " --view=tokenizer.json=tokenizer-compat/tokenizer.json ") || !strings.Contains(unit, " --model="+root+" ") ||
		!strings.Contains(unit, " --view=config.json ") || strings.Contains(unit, ".py") || strings.Contains(unit, "processor_config.json") || strings.Contains(unit, root+"/tokenizer.json") {
		t.Fatalf("view of the unit:\n%s", unit)
	}
	single := control.Catalog{Profiles: []control.WorkloadProfile{profile}}
	if got := control.LowestCatalogVersion(single); got != control.CatalogVersionModelView {
		t.Fatalf("catalog version = %d", got)
	}
	checker := modelcheck.Checker{Version: modelcheck.CheckerVersion}
	record, err := checker.Run(t.Context(), modelcheck.Request{Model: "compat", Root: root, TokenizerCompat: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := record.AllowLaunch(root, n.ChatTemplateSHA256, n.Owned.ViewFiles(), true); err != nil {
		t.Fatalf("the gate refuses the launch: %v", err)
	}
	if err := record.AllowLaunch(root, n.ChatTemplateSHA256, n.Owned.ViewFiles(), false); !errors.Is(err, modelcheck.ErrLaunchRefused) {
		t.Fatalf("launch without the option = %v", err)
	}
	// The derived request keeps the choice and its bytes.
	request, err := deriveOwnedBackstops(Request{Catalog: control.Catalog{Version: control.CatalogVersionModelView, Profiles: []control.WorkloadProfile{profile}}})
	if err != nil || !reflect.DeepEqual(*request.Catalog.Profiles[0].NativeModel.Owned, *n.Owned) || request.Catalog.Profiles[0].NativeModel.LaunchSHA256 != n.LaunchSHA256 {
		t.Fatalf("derived = %+v, %v", request.Catalog.Profiles[0].NativeModel.Owned, err)
	}
	// An operator choice of the tokenizer mode stays, and the names in
	// both packages are the same.
	if !slices.Equal(control.TokenizerCompatFiles(), modelcheck.CompatFileNames()) || control.TokenizerCompatDirectory != modelcheck.CompatDirectory {
		t.Fatal("control and modelcheck name other files of the compatible tokenizer")
	}
}

// Without the option, the same folder keeps the unit of a launch without
// it: no file of tokenizer-compat is in the view.
func TestOwnedProfileWithoutTheCompatibleTokenizerIgnoresTheFolder(t *testing.T) {
	draft, root := compatDraft(t, "compat-off", 9142)
	draft.Binding.Owned.TokenizerCompat = false
	if err := os.WriteFile(filepath.Join(root, "chat_template.jinja"), []byte("{{ own }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	profile, raw, err := OwnedProfile(draft, testManager, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	n := profile.NativeModel
	if n.Owned.TokenizerCompat || !n.Owned.Serving.IsZero() || n.ChatTemplate != filepath.Join(root, "chat_template.jinja") || strings.Contains(string(raw), control.TokenizerCompatDirectory) || strings.Contains(string(raw), "tokenizer-mode") {
		t.Fatalf("profile = %+v:\n%s", n.Owned, raw)
	}
}

func TestOwnedProfileRefusesTheCompatibleTokenizerWithoutItsFolder(t *testing.T) {
	for name, change := range map[string]func(string) error{
		"no folder":   func(compat string) error { return os.RemoveAll(compat) },
		"no template": func(compat string) error { return os.Remove(filepath.Join(compat, "chat_template.jinja")) },
		"unlisted file": func(compat string) error {
			return os.WriteFile(filepath.Join(compat, "tokenizer.py"), []byte("x"), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			draft, root := compatDraft(t, "compat-bad-"+strings.ReplaceAll(name, " ", "-"), 9143)
			if err := change(filepath.Join(root, control.TokenizerCompatDirectory)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := OwnedProfile(draft, testManager, t.TempDir()); !errors.Is(err, ErrNoCompatTokenizer) {
				t.Fatalf("profile = %v; want ErrNoCompatTokenizer", err)
			}
		})
	}
	// A launch without weights has no view, which the option needs.
	draft, root := compatDraft(t, "compat-no-weights", 9144)
	if err := os.Remove(filepath.Join(root, "model.safetensors")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OwnedProfile(draft, testManager, t.TempDir()); err == nil || !strings.Contains(err.Error(), "tokenizerCompat needs a model view") {
		t.Fatalf("profile without weights = %v", err)
	}
}

func TestCompatTokenizerModeProposal(t *testing.T) {
	owned := control.OwnedLaunch{}
	proposeCompatTokenizerMode(&owned)
	if !owned.Serving.IsZero() {
		t.Fatal("a launch without the option got serving options")
	}
	owned = control.OwnedLaunch{TokenizerCompat: true, Serving: control.ServingOptions{Version: 1, MaxNumSeqs: 8}}
	proposeCompatTokenizerMode(&owned)
	if owned.Serving.TokenizerMode != control.TokenizerModeHF || owned.Serving.MaxNumSeqs != 8 || owned.Serving.Validate() != nil {
		t.Fatalf("serving = %+v", owned.Serving)
	}
}

// The check of a workload with the compatible tokenizer reads the files of
// tokenizer-compat, and the status names the files that it left out.
func TestModelCheckWithTheCompatibleTokenizer(t *testing.T) {
	home := t.TempDir()
	draft, root := compatDraft(t, "run-compat", 9145)
	profile, _, err := OwnedProfile(draft, testManager, home)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "state/state.db")
	s := openStoreAt(t, state)
	if _, err := s.ReplaceCatalog(context.Background(), "", lowestVersion(control.Catalog{Profiles: []control.WorkloadProfile{profile}})); err != nil {
		t.Fatal(err)
	}
	s.Close()
	writeStatusProfile(t, home, Profile{Version: 1, StatePath: state, ActivatedRelease: deployment.Release})
	if err := deployment.Write(state, deployment.Marker{Version: 1, Release: deployment.Release}); err != nil {
		t.Fatal(err)
	}
	entry := runCheck(t, home, "run-compat")
	// The fixture folder also has a top-level chat template, which the
	// template of the compatible tokenizer replaces.
	wantOut := []string{"chat_template.jinja", "processor_config.json", "tokenization_qwen4.py", "tokenizer.json", "tokenizer_config.json"}
	if !entry.StaticChecksPassed || entry.LaunchBlocked || !entry.TokenizerCompat || !slices.Equal(entry.CompatLeftOut, wantOut) || !slices.Equal(entry.LeftOut, []string{".quant_summary.txt"}) {
		t.Fatalf("entry = %+v", entry)
	}
	status := statusByWorkload(t, home, ModelStatusRequest{Version: 1, Recheck: []string{"run-compat"}})["run-compat"]
	if !status.StaticChecksPassed || status.LaunchBlocked || !status.Rechecked || status.Reason != "" || !slices.Equal(status.CompatLeftOut, wantOut) {
		t.Fatalf("status = %+v", status)
	}
	// A result of a check without the option does not apply to the launch.
	plain, err := modelcheck.Checker{Version: modelcheck.CheckerVersion}.Run(context.Background(), modelcheck.Request{Model: "run-compat", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	s = openStoreAt(t, state)
	if err := s.PutModelCheck(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	s.Close()
	status = statusByWorkload(t, home, ModelStatusRequest{Version: 1})["run-compat"]
	if status.Status != modelcheck.StatusNotScanned || status.Reason != modelcheck.ReasonTokenizerChanged || !status.LaunchBlocked || status.StaticChecksPassed {
		t.Fatalf("status of a result without the option = %+v", status)
	}
	// A run whose launch changed its tokenizer choice stores nothing.
	target := writeTargetOf(t, home, "run-compat")
	target.compat = false
	if _, err := writeTarget(context.Background(), home, target, storeNothing(t)); !errors.Is(err, ErrResultNotCurrent) {
		t.Fatalf("write for another tokenizer choice = %v", err)
	}
}

// Discovery and the probe mark only a local model folder that has a
// usable tokenizer-compat folder.
func TestCandidatesNameTheCompatibleTokenizer(t *testing.T) {
	root := t.TempDir()
	with := libraryModel(t, root, "With")
	without := libraryModel(t, root, "Without")
	broken := libraryModel(t, root, "Broken")
	for path, content := range map[string]string{
		filepath.Join(with, "tokenizer-compat/chat_template.jinja"):   "x",
		filepath.Join(with, "tokenizer-compat/tokenizer.json"):        "{}",
		filepath.Join(broken, "tokenizer-compat/chat_template.jinja"): "x",
		filepath.Join(broken, "tokenizer-compat/tokenizer.py"):        "x",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	offered := func(models []ModelCandidate) map[string]bool {
		found := map[string]bool{}
		for _, model := range models {
			found[model.ID] = model.TokenizerCompat
		}
		return found
	}
	want := map[string]bool{with: true, without: false, broken: false}
	got, err := Probe(context.Background(), ProbeRequest{App: "vllm", Reference: with, ReferenceKind: "model-directory"})
	if err != nil || !reflect.DeepEqual(offered(got.Models), want) {
		t.Fatalf("probe = %+v, %v", got.Models, err)
	}
	local := func(id string) ModelCandidate { return ModelCandidate{ID: id, Locality: "local"} }
	owned := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Owned: &DraftOwnedLaunch{}}, Models: []ModelCandidate{local(with), local(without), local(broken), {ID: with, Locality: "remote"}, {ID: "served-name", Locality: "local"}}}
	service := ApplicationCandidate{App: "vllm", Binding: &DraftBinding{Unit: "vllm.service"}, Models: []ModelCandidate{local(with)}}
	result := Discovery{Applications: []ApplicationCandidate{owned, service}}
	addTokenizerCompat(context.Background(), &result)
	models := result.Applications[0].Models
	if !models[0].TokenizerCompat || models[1].TokenizerCompat || models[2].TokenizerCompat || models[3].TokenizerCompat || models[4].TokenizerCompat || result.Applications[1].Models[0].TokenizerCompat {
		t.Fatalf("discovery = %+v", result.Applications)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stopped := []ModelCandidate{local(with)}
	markTokenizerCompat(ctx, stopped)
	if stopped[0].TokenizerCompat {
		t.Fatal("a canceled listing read a folder")
	}
}

func TestModelLibraryNamesTheCompatibleTokenizer(t *testing.T) {
	root := t.TempDir()
	plain, compat := filepath.Join(root, "Plain"), filepath.Join(root, "Qwen4")
	for _, dir := range []string{plain, filepath.Join(compat, modelcheck.CompatDirectory)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(plain, "config.json"), filepath.Join(compat, "config.json"), filepath.Join(compat, modelcheck.CompatDirectory, "chat_template.jinja")} {
		if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := SetModelLibrary(context.Background(), t.TempDir(), ModelLibraryRequest{Version: 1, Folder: root})
	if err != nil || len(got.Models) != 2 {
		t.Fatalf("library = %+v, err = %v", got, err)
	}
	for _, model := range got.Models {
		if model.TokenizerCompat != (model.ID == compat) {
			t.Errorf("%s: tokenizerCompat = %v", model.ID, model.TokenizerCompat)
		}
	}
}
