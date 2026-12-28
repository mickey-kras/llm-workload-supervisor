package control

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// sleepProfile returns an owned vLLM profile with the artifact sandbox and
// sleep mode.
func sleepProfile() WorkloadProfile {
	p := ownedVLLMProfile()
	p.NativeModel.Owned.ArtifactSandbox = true
	p.NativeModel.ChatTemplate = p.NativeModel.Owned.ModelPath + "/chat_template.jinja"
	p.NativeModel.ChatTemplateSHA256 = p.NativeModel.LaunchSHA256
	p.NativeModel.EnvironmentFile = "/home/u/.config/llm-workload-supervisor/vllm/vision.env"
	p.NativeModel.Owned.Serving = ServingOptions{Version: ServingOptionsVersion, SleepMode: true}
	return p
}

func TestSleepModeRequiresVersion10(t *testing.T) {
	p := sleepProfile()
	c := Catalog{Version: CatalogVersionLlama, Profiles: []WorkloadProfile{p}}
	if err := c.Validate(); !errors.Is(err, ErrSleepRequiresV10) {
		t.Fatalf("catalog version 9 with sleep mode = %v", err)
	}
	if version := LowestCatalogVersion(c); version != CatalogVersionSleep {
		t.Fatalf("lowest catalog version = %d", version)
	}
	c.Version = CatalogVersionSleep
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if !SupportedCatalogVersion(CatalogVersionSleep) || SupportedCatalogVersion(CatalogVersionSleep+1) {
		t.Fatal("the supported versions end at a different version")
	}
	encoded, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"sleepMode":true`) {
		t.Fatalf("encoded catalog = %s", encoded)
	}
	for name, decode := range map[string]func([]byte) (Catalog, error){"current": DecodeCatalogBytes, "stored": DecodeStoredCatalog} {
		decoded, err := decode(encoded)
		if err != nil || !decoded.Profiles[0].HasSleepMode() {
			t.Fatalf("%s decode = %+v, %v", name, decoded, err)
		}
	}
	// A profile after a llama-server launch still sets the version.
	llama := llamaProfile()
	llama.NativeModel.LaunchFile = "/home/u/.config/systemd/user/" + llama.Unit
	both := Catalog{Profiles: []WorkloadProfile{llama, p}}
	if version := LowestCatalogVersion(both); version != CatalogVersionSleep {
		t.Fatalf("lowest version with a llama-server launch first = %d", version)
	}
	if version := LowestCatalogVersion(Catalog{Profiles: []WorkloadProfile{llama}}); version != CatalogVersionLlama {
		t.Fatalf("lowest version of a llama-server launch = %d", version)
	}
	// A launch without sleep mode keeps its version and its bytes.
	p.NativeModel.Owned.Serving.SleepMode = false
	awake := Catalog{Profiles: []WorkloadProfile{p}}
	if p.HasSleepMode() || LowestCatalogVersion(awake) != CatalogVersionArtifactSandbox {
		t.Fatalf("lowest version without sleep mode = %d", LowestCatalogVersion(awake))
	}
	if encoded, err := json.Marshal(awake); err != nil || strings.Contains(string(encoded), "sleepMode") {
		t.Fatalf("encoded catalog without sleep mode = %s, %v", encoded, err)
	}
}

func TestSleepModeNeedsTheArtifactSandbox(t *testing.T) {
	p := sleepProfile()
	p.NativeModel.Owned.ArtifactSandbox = false
	c := Catalog{Version: CatalogVersionSleep, Profiles: []WorkloadProfile{p}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "sleep mode needs the artifact sandbox") {
		t.Fatalf("sleep mode without the sandbox = %v", err)
	}
}

func TestSleepModeIsTheLastServingArgument(t *testing.T) {
	s := ServingOptions{Version: ServingOptionsVersion, ToolCallParser: "qwen4", ReasoningParser: "qwen4"}
	awake := s.Args()
	s.SleepMode = true
	if got := s.Args(); !slices.Equal(got, append(slices.Clone(awake), "--enable-sleep-mode")) {
		t.Fatalf("arguments with sleep mode = %q", got)
	}
	if (ServingOptions{SleepMode: true}).IsZero() {
		t.Fatal("serving options with sleep mode alone read as absent")
	}
}

func TestAUnitWithSleepModeIsInNoConflictPair(t *testing.T) {
	owned := func(unit string, sleep bool) WorkloadProfile {
		return WorkloadProfile{ID: Workload(unit), Unit: unit, NativeModel: &NativeModel{Owned: &OwnedLaunch{Serving: ServingOptions{SleepMode: sleep}}}}
	}
	a, b, s := owned("a.service", false), owned("b.service", false), owned("s.service", true)
	c := Catalog{Profiles: []WorkloadProfile{a, b, s}}
	if got := c.OwnedConflictUnits(a); got != "b.service" {
		t.Fatalf("conflicts of a = %q", got)
	}
	if got := c.OwnedConflictUnits(s); got != "" {
		t.Fatalf("conflicts of the sleeper = %q", got)
	}
}
