package setup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

func TestSetupDerivesTheReasoningParserFromTheModel(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		serving      control.ServingOptions
		want         string
	}{
		{"glimmer", `{"architectures":["MuseGlimmerForConditionalGeneration"]}`, control.ServingOptions{Version: 1}, "muse_glimmer"},
		{"qwen4", `{"architectures":["Qwen4MoeForConditionalGeneration"]}`, control.ServingOptions{Version: 1}, "qwen4"},
		{"qwen3.8", `{"architectures":["Qwen3_5ForConditionalGeneration"]}`, control.ServingOptions{Version: 1}, "qwen3"},
		{"changed model", `{"architectures":["LlamaForCausalLM"]}`, control.ServingOptions{Version: 1, ReasoningParser: "qwen4"}, ""},
		{"no config", "", control.ServingOptions{Version: 1}, ""},
		{"untested selection", `{"architectures":["Qwen4MoeForConditionalGeneration"]}`, control.ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes", ReasoningParser: "deepseek_r1"}, "deepseek_r1"},
		{"untested without reasoning", `{"architectures":["Qwen4MoeForConditionalGeneration"]}`, control.ServingOptions{Version: 1, UntestedParsers: true, ToolCallParser: "hermes"}, ""},
		{"no serving options", `{"architectures":["Qwen4MoeForConditionalGeneration"]}`, control.ServingOptions{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			owned := control.OwnedLaunch{ModelPath: dir, Serving: tc.serving}
			setReasoningParser(&owned)
			if owned.Serving.ReasoningParser != tc.want || owned.Serving.IsZero() != tc.serving.IsZero() {
				t.Fatalf("serving = %+v, want parser %q", owned.Serving, tc.want)
			}
		})
	}
}
