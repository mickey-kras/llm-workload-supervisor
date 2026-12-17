package setup

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

// A hybrid model gets a concurrent sequence limit in the reviewed profile.
// A dense model gets none, a set limit stays, and a launch without serving
// options keeps its earlier bytes.
func TestOwnedProfileLimitsSequencesOfAStateModel(t *testing.T) {
	const manager = "/user.slice/user-1000.slice/user@1000.service"
	defaults := control.ServingOptions{Version: control.ServingOptionsVersion}
	hybrid := ownedDraft("hybrid-model", 8000)
	config := `{"text_config":{"layer_types":["full_attention","linear_attention"]}}`
	if err := os.WriteFile(filepath.Join(hybrid.Binding.Owned.ModelPath, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	earlier, _, err := OwnedProfile(hybrid, manager, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hybrid.Binding.Owned.Serving = defaults
	if !earlier.NativeModel.Owned.Serving.IsZero() {
		t.Fatalf("a launch without serving options got some: %+v", earlier.NativeModel.Owned.Serving)
	}
	profile, raw, err := OwnedProfile(hybrid, manager, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := profile.NativeModel.Owned.Serving; got != (control.ServingOptions{Version: control.ServingOptionsVersion, MaxNumSeqs: control.StateModelMaxNumSeqs}) {
		t.Fatalf("serving = %+v", got)
	}
	if !slices.Contains(profile.NativeModel.Owned.Serving.Args(), "--max-num-seqs") || !strings.Contains(string(raw), "--max-num-seqs 64") {
		t.Fatalf("the unit does not limit the sequences:\n%s", raw)
	}

	set := hybrid
	owned := *hybrid.Binding.Owned
	owned.Serving = control.ServingOptions{Version: control.ServingOptionsVersion, MaxNumSeqs: 16, GPUMemoryPercent: 85}
	set.Binding = &DraftBinding{Instance: hybrid.Binding.Instance, Owned: &owned}
	kept, _, err := OwnedProfile(set, manager, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := kept.NativeModel.Owned.Serving; got.MaxNumSeqs != 16 || got.GPUMemoryPercent != 85 {
		t.Fatalf("the set limit changed: %+v", got)
	}

	denseDraft := ownedDraft("dense-model", 8001)
	denseDraft.Binding.Owned.Serving = defaults
	dense, _, err := OwnedProfile(denseDraft, manager, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if dense.NativeModel.Owned.Serving != defaults {
		t.Fatalf("a dense model got a limit: %+v", dense.NativeModel.Owned.Serving)
	}
}
